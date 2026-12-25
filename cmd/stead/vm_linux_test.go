package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"
)

// Each fake writes to its own stdout, which must not reach stead's.
const (
	fakeVMPodman = `#!/bin/bash
[ "$1" = port ] || echo "podman noise"
name=${*: -1}
case $1 in
image)
	[ ! -e "$OUT/busy" ] || { echo $$ >"$OUT/podman.pid"; exec sleep 600; }
	[ -e "$OUT/images/$(tr /: __ <<<"$3")" ]
	;;
run)
	while [ "$1" != --name ]; do shift; done
	touch "$OUT/container.$2"
	;;
port) echo "$REGISTRY" ;;
push) echo "${*: -2}" >>"$OUT/pushes" ;;
rm)
	rm -f "$OUT/container.$name"
	# The sleep ends, so that a run without the limit ends too.
	[ ! -e "$OUT/rmhangs" ] || { echo $$ >"$OUT/rm.pid"; exec sleep 20; }
	[ ! -e "$OUT/rmfails" ]
	;;
login)
	# Like a registry that does not accept the login.
	touch "$OUT/login"
	exit 125
	;;
esac
`
	// $OUT/hook.<host> can end a call, before the call has its normal effect.
	fakeVMSSH = `#!/bin/bash
for a; do [ "$a" != -G ] || exec "$REAL_SSH" "$@"; done
echo "ssh noise"
printf '%s\n' "$@" >>"$OUT/ssh.args"
host=${*: -2:1} cmd=${*: -1}
printf '%s\0' "$cmd" >>"$OUT/steps.$host"
kill -0 "$(cat "$OUT/qemu.$host.pid")" || exit 255
[ ! -e "$OUT/hook.$host" ] || . "$OUT/hook.$host"
case $cmd in
*ostree-booted*) [ -e "$OUT/rebooted.$host" ] ;;
*reboot) touch "$OUT/rebooted.$host"; exit 255 ;;
*"bootc install"*) ;;
*/etc/ostree/auth.json*)
	umask 022
	# The login comes after the mode is read, so a chmod after the write is too late.
	{
		for _ in {1..50}; do [ ! -e "$OUT/ostree/auth.json" ] || break; sleep 0.1; done
		stat -c %a "$OUT/ostree/auth.json" >"$OUT/auth.mode"
		cat
	} | bash -c "${cmd//\/etc\/ostree/$OUT/ostree}"
	;;
esac
`
	// A failure of web2-test can end web1-test's QEMU before it writes the files that the tests read.
	fakeVMQemu = `#!/bin/bash
echo "qemu noise"
all=$(printf '%s\n' "$@")
while [ $# -gt 0 ]; do
	case $1 in
	-name) host=${2#stead-vm-} ;;
	-serial) console=${2#file:} ;;
	-drive) case $2 in *seed.img*) seed=${2#*file=} ;; esac ;;
	esac
	shift
done
printf '%s\n' "$all" >"$OUT/qemu.$host.args"
cp "${seed%%,*}" "$OUT/seed.$host.img"
echo "the console of $host" >"$console"
[ "$host" != web2-test ] || until [ -e "$OUT/qemu.web1-test.pid" ]; do sleep 0.02; done
[ ! -e "$OUT/qemufail.$host" ] || { echo "qemu: bad option" >&2; exit 1; }
echo $$ >"$OUT/qemu.$host.tmp" && mv "$OUT/qemu.$host.tmp" "$OUT/qemu.$host.pid"
exec sleep 600
`
	fakeVMQemuImg = `#!/bin/bash
echo "qemu-img noise"
printf 'disk\n' >"${*: -2:1}"
`
)

const web2Test = "registry.example.com/stead/web:web2-test"

type vmEnv struct {
	t        *testing.T
	k        *sopsKit
	dir, out string
	fakes    string
	reg      string
	env      []string
}

func buildVM(t *testing.T, minute, registryWait string) (bin, kvm string) {
	t.Helper()
	dir := t.TempDir()
	bin, kvm = filepath.Join(dir, "stead"), filepath.Join(dir, "kvm")
	write(kvm, "")(t, "/")
	if out, err := exec.Command("go", "build", "-ldflags", "-X main.version="+strings.TrimSuffix(version, "-dev")+"-dev -X main.kvm="+kvm+" -X main.minute="+minute+" -X main.registryWait="+registryWait+" -X main.removeWait=3s", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return bin, kvm
}

func vmSetup(t *testing.T) *vmEnv {
	t.Helper()
	v := &vmEnv{t: t, k: newKit(t), dir: t.TempDir(), out: t.TempDir(), fakes: t.TempDir()}
	editor, web, db := v.k.editorKey("editor"), v.k.hostKey("web1-test"), v.k.hostKey("db1-test")
	v.k.hostKey("other")
	tmp := t.TempDir()
	write("cfg.yaml", "creation_rules:\n  - age: "+strconv.Quote(db+","+editor)+"\n")(t, tmp)
	write("plain.env", "REGISTRY_USER=robot$ci\nREGISTRY_TOKEN=t0ken'$x\n")(t, tmp)
	secret := v.k.must(tmp, v.k.env(), "sops", "--config", "cfg.yaml", "encrypt", "--input-type", "dotenv", "--output-type", "dotenv", "plain.env")
	for p, s := range map[string]string{
		"stead.yml":                                "version: 0.1.0\neditor_keys: [" + editor + "]\n",
		"images/web/image.yml":                     "address: registry.example.com/stead/web\nfedora: 44\npublic: true\n",
		"images/db/image.yml":                      "address: registry.example.com/stead/db\nfedora: 44\n",
		"hosts/web1/host.yml":                      "image: web\nhostname: web1.example.com\n",
		"hosts/web1-test/host.yml":                 "image: web\nhostname: web1-test.example.com\ntest_host: true\nssh_host_key: " + web + "\n",
		"hosts/web2-test/host.yml":                 "image: web\nhostname: web2-test.example.com\ntest_host: true\n",
		"hosts/db1-test/host.yml":                  "image: db\nhostname: db1-test.example.com\ntest_host: true\nssh_host_key: " + db + "\n",
		"hosts/db1-test/secrets/registry.env.sops": secret,
	} {
		write(p, s)(t, v.dir)
	}
	for _, tag := range []string{web1, web1Test, web2Test, "registry.example.com/stead/db:db1-test"} {
		write("images/"+strings.NewReplacer("/", "_", ":", "_").Replace(tag), "")(t, v.out)
	}
	cache := t.TempDir()
	for name, s := range map[string]string{"podman": fakeVMPodman, "ssh": fakeVMSSH, "qemu-system-x86_64": fakeVMQemu, "qemu-img": fakeVMQemuImg} {
		write(name, s)(t, v.fakes)
		chmodX(t, filepath.Join(v.fakes, name))
	}
	write("stead-vm/"+fedoraDisk, "disk\n")(t, cache)
	ssh, err := exec.LookPath("ssh")
	if err != nil {
		t.Fatal(err)
	}
	reg := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(reg.Close)
	v.reg = strings.TrimPrefix(reg.URL, "http://")
	v.env = append(v.k.env(), "PATH="+v.fakes+":"+os.Getenv("PATH"), "OUT="+v.out, "REAL_SSH="+ssh,
		"REGISTRY="+v.reg, "XDG_CACHE_HOME="+cache)
	// A run that a test fails to stop must not outlive it.
	t.Cleanup(func() {
		for _, p := range v.pids("*") {
			if v.alive(p) {
				_ = syscall.Kill(p, syscall.SIGKILL)
			}
		}
	})
	return v
}

func (v *vmEnv) key(name string) string { return filepath.Join(v.k.keys, name) }

func (v *vmEnv) read(name string) string {
	v.t.Helper()
	return readFile(v.t, filepath.Join(v.out, name))
}

func (v *vmEnv) hook(host, script string) { write("hook."+host, script)(v.t, v.out) }

func (v *vmEnv) run(bin string, args ...string) (stdout, stderr string, code int) {
	v.t.Helper()
	return runIn(v.t, bin, v.dir, v.env, v.args(args)...)
}

func (v *vmEnv) args(args []string) []string {
	return append([]string{"vm", "run", "--host-key", "web1-test=" + v.key("web1-test")}, args...)
}

func (v *vmEnv) pids(name string) []int {
	v.t.Helper()
	var out []int
	files, _ := filepath.Glob(filepath.Join(v.out, name+".pid"))
	for _, f := range files {
		n, err := strconv.Atoi(strings.TrimSpace(readFile(v.t, f)))
		if err != nil {
			v.t.Fatal(err)
		}
		out = append(out, n)
	}
	return out
}

// Another process can have the pid by now. A zombie has no environment, and
// counts as ended because PID 1 of a CI container may reap nothing.
func (v *vmEnv) alive(pid int) bool {
	b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/environ", pid))
	return bytes.Contains(b, []byte("OUT="+v.out+"\x00"))
}

func (v *vmEnv) runDir(host string) string {
	v.t.Helper()
	m := regexp.MustCompile(`(?m)^file:(.*)/[^/]*$`).FindStringSubmatch(v.read("qemu." + host + ".args"))
	if m == nil {
		v.t.Fatalf("QEMU of %s got no console file", host)
	}
	return m[1]
}

func (v *vmEnv) nothingLeft(hosts ...string) {
	v.t.Helper()
	for _, h := range hosts {
		if d := v.runDir(h); !strings.HasPrefix(d, "/var/tmp/") {
			v.t.Errorf("the run of %s was in %s, want a folder in /var/tmp", h, d)
		} else if _, err := os.Stat(d); err == nil {
			v.t.Errorf("%s is left", d)
			_ = os.RemoveAll(d)
		}
	}
	for _, p := range v.pids("*") {
		if v.alive(p) {
			v.t.Errorf("process %d is left", p)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(v.out, "container.*")); left != nil {
		v.t.Errorf("containers left: %q", left)
	}
}

func (v *vmEnv) startVM(bin, mark string, args ...string) (*exec.Cmd, *os.File) {
	v.t.Helper()
	cmd := exec.Command(bin, v.args(args)...)
	cmd.Dir, cmd.Env = v.dir, append(os.Environ(), v.env...)
	pr, pw, err := os.Pipe()
	if err != nil {
		v.t.Fatal(err)
	}
	cmd.Stderr = pw
	if err := cmd.Start(); err != nil {
		v.t.Fatal(err)
	}
	pw.Close()
	v.t.Cleanup(func() { _ = cmd.Process.Kill(); pr.Close() })
	v.await(mark, func() bool { _, err := os.Stat(filepath.Join(v.out, mark)); return err == nil })
	return cmd, pr
}

func (v *vmEnv) fails(cmd *exec.Cmd, within time.Duration) {
	v.t.Helper()
	kill := time.AfterFunc(within, func() { _ = cmd.Process.Kill() })
	_ = cmd.Wait()
	if !kill.Stop() || cmd.ProcessState.ExitCode() != 1 {
		v.t.Errorf("%s, want exit 1 within %s", cmd.ProcessState, within)
	}
	dirs, _ := filepath.Glob(fmt.Sprintf("/var/tmp/stead-vm-%d-*", cmd.Process.Pid))
	for _, d := range dirs {
		v.t.Errorf("%s is left", d)
		_ = os.RemoveAll(d)
	}
}

func (v *vmEnv) silent() (address string) {
	v.t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		v.t.Fatal(err)
	}
	v.t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			defer c.Close()
			_ = os.WriteFile(filepath.Join(v.out, "asked"), nil, 0o644)
		}
	}()
	return l.Addr().String()
}

func (v *vmEnv) await(what string, ok func() bool) {
	v.t.Helper()
	for end := time.Now().Add(30 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			v.t.Fatalf("no %s within 30 s", what)
		}
	}
}

const stubborn = `trap "" TERM; echo $$ >"$OUT/command.tmp"; mv "$OUT/command.tmp" "$OUT/command.pid"; while :; do sleep 0.1; done`

func TestVMRun(t *testing.T) {
	bin, kvm := buildVM(t, "1m", "30s")

	t.Run("Command's exit code", func(t *testing.T) {
		v := vmSetup(t)
		if _, stderr, code := v.run(bin, "web1-test", "web2-test", "--", "sh", "-c", "exit 7"); code != 7 || strings.Contains(stderr, "the console of") {
			t.Errorf("exit %d; want exit 7 and no console\n%s", code, stderr)
		}
		v.nothingLeft("web1-test", "web2-test")
	})

	t.Run("Command ended by a signal", func(t *testing.T) {
		v := vmSetup(t)
		stdout, stderr, code := v.run(bin, "web1-test", "--", "sh", "-c", "echo out; kill -TERM $$")
		if code != 143 || stdout != "out\n" || !strings.Contains(stderr, "ssh noise") {
			t.Errorf("exit %d, stdout %q; want exit 143, stdout out and the output of the install steps on stderr\n%s", code, stdout, stderr)
		}
		v.nothingLeft("web1-test")
	})

	t.Run("Environment of the command", func(t *testing.T) {
		v := vmSetup(t)
		script := `ssh -G -F "$STEAD_VM_SSH_CONFIG" web1-test >"$OUT/G"; cp "$(sed -n 's/^userknownhostsfile //p' "$OUT/G")" "$OUT/known"
echo "$STEAD_VM_REGISTRY"; read -r line; echo "$line"; grep SigIgn /proc/self/status`
		cmd := exec.Command(bin, v.args([]string{"web1-test", "--", "sh", "-c", script})...)
		cmd.Dir, cmd.Env, cmd.Stdin = v.dir, append(os.Environ(), v.env...), strings.NewReader("typed\n")
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("%v\n%s", err, stderr.String())
		}
		got := map[string]string{}
		for _, l := range strings.Split(v.read("G"), "\n") {
			k, val, _ := strings.Cut(l, " ")
			got[k] = val
		}
		if got["user"] != "root" || got["hostname"] != "127.0.0.1" || got["stricthostkeychecking"] != "true" ||
			!strings.Contains(v.read("qemu.web1-test.args"), "hostfwd=tcp:127.0.0.1:"+got["port"]+"-:22") {
			t.Errorf("ssh -G: user %s, hostname %s, port %s, strict host key checking %s; want root on the VM's port on 127.0.0.1 with strict checking\n%s",
				got["user"], got["hostname"], got["port"], got["stricthostkeychecking"], v.read("qemu.web1-test.args"))
		}
		// ssh looks the key up under the alias, not under the address.
		found := v.k.must(v.out, v.k.env(), "ssh-keygen", "-F", got["hostkeyalias"], "-f", "known")
		if want := short(v.k.read(v.key("web1-test.pub"))); !strings.Contains(found, want) {
			t.Errorf("the known hosts file holds %q for web1-test, want %s", found, want)
		}
		lines := strings.Split(string(out), "\n")
		if len(lines) != 4 || lines[0] != v.reg || lines[1] != "typed" {
			t.Fatalf("the command printed %q; want the registry's address, its stdin and its signals", lines)
		}
		ignored, err := strconv.ParseUint(strings.TrimSpace(strings.TrimPrefix(lines[2], "SigIgn:")), 16, 64)
		if err != nil || ignored&(1<<(syscall.SIGPIPE-1)) != 0 {
			t.Errorf("%s, %v; the command must not ignore SIGPIPE", lines[2], err)
		}
	})

	t.Run("Install steps", func(t *testing.T) {
		v := vmSetup(t)
		_, stderr, code := v.run(bin, "web1-test", "--qemu-args", "web1-test=-device  virtio-rng-pci", "web2-test", "--", "true")
		if code != 0 {
			t.Fatalf("exit %d\n%s", code, stderr)
		}
		steps := v.steps("web1-test")
		want := []string{" bootc install to-existing-root ", "ssh_host_ed25519_key.pub", "registries.conf.d", "reboot"}
		if len(steps) != len(want) {
			t.Fatalf("steps %q, want %d", steps, len(want))
		}
		for i, w := range want {
			if !strings.Contains(steps[i], w) {
				t.Errorf("step %d is %q, want one with %q", i+1, steps[i], w)
			}
		}
		pushed := strings.Split(strings.TrimSpace(v.read("pushes")), "\n")
		slices.Sort(pushed)
		if len(pushed) != 2 || !regexp.MustCompile(`^\S*`+regexp.QuoteMeta(web1Test)+` (docker://)?`+regexp.QuoteMeta(v.reg)+`/stead/web:web1-test$`).MatchString(pushed[0]) {
			t.Errorf("pushes %q, want both images at their own path in the local registry", pushed)
		}
		if args := v.read("qemu.web1-test.args"); !strings.HasSuffix(args, "\n-device\nvirtio-rng-pci\n") {
			t.Errorf("QEMU of web1-test got\n%s\nwant the --qemu-args last", args)
		}
		// QEMU pauses the VM on a full disk by default, and nobody would see it.
		if args := v.read("qemu.web1-test.args"); !regexp.MustCompile(`(?m)^if=virtio,format=qcow2,(.*,)?werror=report(,|$)`).MatchString(args) {
			t.Errorf("QEMU of web1-test got\n%s\nwant werror=report on its disk", args)
		}
		if args := v.read("qemu.web2-test.args"); strings.Contains(args, "virtio-rng-pci") {
			t.Errorf("QEMU of web2-test got the --qemu-args of web1-test\n%s", args)
		}
	})

	t.Run("Seed", func(t *testing.T) {
		v := vmSetup(t)
		// A pipe can be read only once.
		cmd := exec.Command("bash", "-c", `"$0" vm run --host-key web1-test=<(cat "$1") web1-test web2-test -- true`, bin, v.key("web1-test"))
		cmd.Dir, cmd.Env = v.dir, append(os.Environ(), v.env...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		seed := v.seed("web1-test")
		if seed.DisableRoot == nil || *seed.DisableRoot || len(seed.Keys) != 1 || !strings.HasPrefix(seed.Keys[0], "ssh-ed25519 ") {
			t.Errorf("disable_root %v, ssh_authorized_keys %q; want false and one key", seed.DisableRoot, seed.Keys)
		}
		if seed.HostKeys["ed25519_private"] != v.k.read(v.key("web1-test")) || short(seed.HostKeys["ed25519_public"]) != short(v.k.read(v.key("web1-test.pub"))) {
			t.Errorf("ssh_keys %q, want the key that --host-key gives", seed.HostKeys)
		}
		if k := v.seed("web2-test").HostKeys["ed25519_private"]; !strings.Contains(k, "PRIVATE KEY") || k == seed.HostKeys["ed25519_private"] {
			t.Errorf("web2-test, with no ssh_host_key, got the host key %q; want one of its own", k)
		}
		_, port, _ := strings.Cut(v.reg, ":")
		want := "[[registry]]\nprefix = \"registry.example.com/stead/web\"\nlocation = \"10.0.2.2:" + port + "/stead/web\"\ninsecure = true\n"
		if len(seed.Files) != 1 || !strings.HasPrefix(seed.Files[0].Path, "/etc/containers/registries.conf.d/") || seed.Files[0].Content != want {
			t.Errorf("write_files %q, want one drop-in with\n%s", seed.Files, want)
		} else if s := v.steps("web1-test"); !strings.Contains(s[len(s)-2], seed.Files[0].Path+" /ostree/deploy/default/deploy/*.0/etc/containers/registries.conf.d/") {
			t.Errorf("step %q does not copy the drop-in into the new system", s[len(s)-2])
		}
	})

	t.Run("Registry login", func(t *testing.T) {
		v := vmSetup(t)
		stdout, stderr, code := v.run(bin, "--host-key", "db1-test="+v.key("db1-test"), "db1-test", "web1-test", "--", "true")
		if _, err := os.Stat(filepath.Join(v.out, "login")); err == nil {
			t.Error("stead ran podman login")
		}
		if code != 0 || stdout != "" {
			t.Fatalf("exit %d, stdout %q\n%s", code, stdout, stderr)
		}
		auth := base64.StdEncoding.EncodeToString([]byte("robot$ci:t0ken'$x"))
		if got, want := strings.TrimSuffix(v.read("ostree/auth.json"), "\n"), `{"auths":{"registry.example.com":{"auth":"`+auth+`"}}}`; got != want {
			t.Errorf("the login file holds %q, want %q", got, want)
		}
		i, err := os.Stat(filepath.Join(v.out, "ostree/auth.json"))
		if err != nil {
			t.Fatal(err)
		}
		if before := strings.TrimSpace(v.read("auth.mode")); i.Mode() != 0o600 || before != "600" {
			t.Errorf("the login file has mode %s, and %s before the login was in it; want 0600 both times", i.Mode(), before)
		}
		for _, secret := range []string{"robot$ci", "t0ken", auth, base64.StdEncoding.EncodeToString([]byte("t0ken'$x"))} {
			if strings.Contains(v.read("ssh.args"), secret) {
				t.Errorf("%q is in an argument of ssh", secret)
			}
		}
	})

	t.Run("Registry login that is a placeholder", func(t *testing.T) {
		v := vmSetup(t)
		_, stderr, code := runIn(t, bin, v.dir, v.env, "vm", "run", "--host-key", "db1-test="+v.key("db1-test"), "db1-test", "--", "true")
		if _, err := os.Stat(filepath.Join(v.out, "login")); err == nil || code != 0 {
			t.Errorf("exit %d, podman login ran: %t; want exit 0 and no podman login\n%s", code, err == nil, stderr)
		}
	})

	t.Run("VM that dies under the command", func(t *testing.T) {
		v := vmSetup(t)
		_, stderr, code := v.run(bin, "web2-test", "web1-test", "--", "sh", "-c", `kill -9 "$(cat "$OUT/qemu.web2-test.pid")"; sleep 0.5; exit 7`)
		if code != 7 || strings.Contains(stderr, "the console of") {
			t.Errorf("exit %d; want exit 7 and no console\n%s", code, stderr)
		}
	})

	refusals := []struct {
		name string
		args []string
		key  string
		do   func(v *vmEnv)
		want []string
	}{
		{"VM of a host that is not a test host", []string{"web1", "web1-test", "--", "true"}, "", nil,
			[]string{"stead: web1: no VM: hosts/web1/host.yml does not set test_host: true, and a VM runs the host's real apps with its real secrets"}},
		{"VM of a host with no image", []string{"web1-test", "--", "true"}, "", func(v *vmEnv) { remove("images/registry.example.com_stead_web_web1-test")(v.t, v.out) },
			[]string{"stead: web1-test: no VM: no image registry.example.com/stead/web:web1-test: stead build makes it"}},
		{"Host key that does not match", []string{"web1-test", "--", "true"}, "other.key", func(v *vmEnv) {
			write("other.key", v.k.read(v.key("other")))(v.t, v.dir)
		}, []string{"stead: web1-test: no VM: other.key is not the private half of ssh_host_key in hosts/web1-test/host.yml"}},
		{"two hosts, each for its own reason", []string{"nope", "db1-test", "web1-test", "--", "true"}, "", nil,
			[]string{"stead: nope: no VM: hosts/nope does not exist",
				"stead: db1-test: no VM: hosts/db1-test/host.yml sets ssh_host_key, and --host-key db1-test=<file> does not give its private half"}},
		{"command not found", []string{"web1-test", "--", "no-such-command"}, "", nil,
			[]string{`stead: exec: "no-such-command": executable file not found in $PATH`}},
		{"no KVM", []string{"web1-test", "--", "true"}, "", func(v *vmEnv) {
			if err := os.Rename(kvm, kvm+".off"); err != nil {
				v.t.Fatal(err)
			}
			v.t.Cleanup(func() { _ = os.Rename(kvm+".off", kvm) })
		}, []string{"stead: open " + kvm + ": no such file or directory"}},
	}
	for _, tt := range refusals {
		t.Run(tt.name, func(t *testing.T) {
			v := vmSetup(t)
			if tt.do != nil {
				tt.do(v)
			}
			key := cmp.Or(tt.key, v.key("web1-test"))
			stdout, stderr, code := runIn(t, bin, v.dir, v.env, append([]string{"vm", "run", "--host-key", "web1-test=" + key}, tt.args...)...)
			lines := slices.DeleteFunc(strings.Split(strings.TrimSpace(stderr), "\n"), func(l string) bool { return strings.HasPrefix(l, "stead: dev build") })
			if code != 1 || stdout != "" || !slices.Equal(lines, tt.want) {
				t.Errorf("exit %d, stdout %q, stderr:\n%s\nwant exit 1 and:\n%s", code, stdout, strings.Join(lines, "\n"), strings.Join(tt.want, "\n"))
			}
			if made, _ := filepath.Glob(filepath.Join(v.out, "[cpqs]*")); made != nil {
				t.Errorf("stead started something: %q", made)
			}
		})
	}

	t.Run("Host named twice", func(t *testing.T) {
		v := vmSetup(t)
		usage, _, _ := runIn(t, bin, v.dir, v.env, "help", "vm")
		if !strings.HasPrefix(usage, "usage: stead vm run ") {
			t.Fatalf("stead help vm: %q", usage)
		}
		for _, args := range [][]string{
			{"vm", "run", "web1-test", "web1-test", "--", "true"},
			{"vm"},
			{"vm", "up", "web1-test", "--", "true"},
			{"vm", "run", "web1-test"},
			{"vm", "run", "web1-test", "--"},
			{"vm", "run", "--", "true"},
			{"vm", "run", "--host-key", "web1-test", "web1-test", "--", "true"},
			{"vm", "run", "--host-key", "web1-test=a", "--host-key", "web1-test=b", "web1-test", "--", "true"},
			{"vm", "run", "--host-key", "db1-test=a", "web1-test", "--", "true"},
			{"vm", "run", "--qemu-args", "db1-test=-S", "web1-test", "--", "true"},
		} {
			if stdout, stderr, code := runIn(t, bin, v.dir, v.env, args...); code != 2 || stdout != "" || !strings.HasSuffix(stderr, usage) {
				t.Errorf("stead %q: exit %d, stdout %q, stderr %q; want exit 2 and the usage", args, code, stdout, stderr)
			}
		}
	})

	failures := []struct {
		name string
		fail func(v *vmEnv)
		says string
	}{
		{"VM that fails to install", func(v *vmEnv) { v.hook("web2-test", `case $cmd in *"bootc install"*) exit 125 ;; esac`) }, "exit status 125"},
		// 255 is also what ssh exits with when the connection drops.
		{"install step that loses its connection", func(v *vmEnv) { v.hook("web2-test", `case $cmd in *"bootc install"*) exit 255 ;; esac`) }, "exit status 255"},
		{"reboot step that fails", func(v *vmEnv) { v.hook("web2-test", `case $cmd in *reboot) exit 1 ;; esac`) }, "exit status 1"},
		{"QEMU that does not start", func(v *vmEnv) { write("qemufail.web2-test", "")(v.t, v.out) }, "qemu: bad option"},
		{"QEMU that ends during the install", func(v *vmEnv) {
			v.hook("web2-test", `case $cmd in *"bootc install"*) kill -9 "$(cat "$OUT/qemu.$host.pid")"; exec sleep 600 ;; esac`)
		}, "signal: killed"},
		{"QEMU whose end drops the connection first", func(v *vmEnv) {
			v.hook("web2-test", `case $cmd in *"bootc install"*) { sleep 0.3; kill -9 "$(cat "$OUT/qemu.$host.pid")"; } >/dev/null 2>&1 & exit 255 ;; esac`)
		}, "signal: killed"},
		{"VM that ends while another one installs", func(v *vmEnv) {
			v.hook("web1-test", `case $cmd in *"bootc install"*)
	for i in {1..300}; do ! grep -q "web2-test: the new system is up" "$OUT/stderr" || break; sleep 0.1; done
	kill -9 "$(cat "$OUT/qemu.web2-test.pid")"
	exec sleep 10 ;;
esac`)
		}, "signal: killed"},
	}
	for _, tt := range failures {
		t.Run(tt.name, func(t *testing.T) {
			v := vmSetup(t)
			// stead must stop the other host's install, and not wait for it.
			v.hook("web1-test", `case $cmd in *"bootc install"*) exec sleep 20 ;; esac`)
			tt.fail(v)
			stdout, _, code := runIn(t, "bash", v.dir, v.env, append([]string{"-c", `exec "$0" "$@" 2>"$OUT/stderr"`, bin},
				v.args([]string{"web1-test", "web2-test", "--", "sh", "-c", "echo ran"})...)...)
			stderr := v.read("stderr")
			if code != 1 || stdout != "" || !strings.Contains(stderr, tt.says) || strings.Count(stderr, "the console of web2-test") != 1 || strings.Contains(stderr, "the console of web1-test") {
				t.Errorf("exit %d, stdout %q; want exit 1, no command, %q and the console of web2-test only, once\n%s", code, stdout, tt.says, stderr)
			}
			if tt.name == "VM that fails to install" && len(v.steps("web2-test")) != 1 {
				t.Errorf("steps %q; want none after the one that failed", v.steps("web2-test"))
			}
			if tt.name == "VM that ends while another one installs" && len(v.steps("web1-test")) != 1 {
				t.Errorf("steps of web1-test %q; want its install stopped in the first", v.steps("web1-test"))
			}
			v.nothingLeft("web1-test", "web2-test")
		})
	}

	t.Run("reader of stderr that pauses", func(t *testing.T) {
		v := vmSetup(t)
		pr, pw, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		size, _, errno := syscall.Syscall(syscall.SYS_FCNTL, pw.Fd(), syscall.F_GETPIPE_SZ, 0)
		pr.Close()
		pw.Close()
		if errno != 0 {
			t.Fatal(errno)
		}
		// With stead's prefix, more than the pipe of stderr holds, but little enough
		// that the rest fits in the pipe from ssh and ssh can end. The kernel gives a
		// user who holds many pipes smaller ones, so no fixed number does both.
		lines := int(size) / 100
		v.hook("web1-test", `case $cmd in *"bootc install"*) for i in {1..`+strconv.Itoa(lines)+`}; do printf 'L%099d\n' $i; done; touch "$OUT/noise" ;; esac`)
		cmd, stderr := v.startVM(bin, "noise", "web1-test", "--", "true")
		time.Sleep(8 * time.Second) // more than the 5 s that a cancelled command gets
		b, err := io.ReadAll(stderr)
		if err != nil {
			t.Fatal(err)
		}
		_ = cmd.Wait()
		if n := strings.Count(string(b), "web1-test: L0"); cmd.ProcessState.ExitCode() != 0 || n != lines {
			t.Errorf("%s, %d lines of the install step; want exit 0 and %d lines\n%s", cmd.ProcessState, n, lines, b[max(0, len(b)-600):])
		}
		v.nothingLeft("web1-test")
	})

	t.Run("Cancelled run", func(t *testing.T) {
		v := vmSetup(t)
		cmd, stderr := v.startVM(bin, "command.pid", "web1-test", "web2-test", "--", "sh", "-c", stubborn)
		stderr.Close()
		if err := cmd.Process.Signal(syscall.SIGHUP); err != nil {
			t.Fatal(err)
		}
		if _ = cmd.Wait(); cmd.ProcessState.ExitCode() != 1 {
			t.Errorf("%s, want exit 1", cmd.ProcessState)
		}
		v.nothingLeft("web1-test", "web2-test")
	})

	t.Run("cancelled while the stock system boots", func(t *testing.T) {
		v := vmSetup(t)
		v.hook("web1-test", "exit 255")
		cmd, stderr := v.startVM(bin, "qemu.web1-test.pid", "web1-test", "--", "touch", filepath.Join(v.out, "ran"))
		if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
		if _ = cmd.Wait(); cmd.ProcessState.ExitCode() != 1 {
			t.Errorf("%s, want exit 1", cmd.ProcessState)
		}
		if _, err := os.Stat(filepath.Join(v.out, "ran")); err == nil {
			t.Error("the command ran")
		}
		if b, err := io.ReadAll(stderr); err != nil || strings.Contains(string(b), "the console of") {
			t.Errorf("stderr %q, %v; want no console, because no VM failed", b, err)
		}
		v.nothingLeft("web1-test")
	})

	t.Run("cancelled while nothing reads its stderr", func(t *testing.T) {
		v := vmSetup(t)
		v.hook("web1-test", `case $cmd in *"bootc install"*) touch "$OUT/noise"; yes "install output" ;; esac`)
		cmd, _ := v.startVM(bin, "noise", "web1-test", "--", "true")
		time.Sleep(time.Second) // stderr fills up
		if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
		v.fails(cmd, 25*time.Second)
		v.nothingLeft("web1-test")
	})

	t.Run("cancelled with a full stderr from the start", func(t *testing.T) {
		v := vmSetup(t)
		pr, pw, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer pr.Close()
		defer pw.Close()
		_ = pw.SetWriteDeadline(time.Now().Add(100 * time.Millisecond))
		if _, err := pw.Write(make([]byte, 1<<21)); !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("the pipe is not full: %v", err)
		}
		cmd := exec.Command(bin, v.args([]string{"web1-test", "--", "true"})...)
		cmd.Dir, cmd.Env, cmd.Stderr = v.dir, append(os.Environ(), v.env...), pw
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Second) // stead reaches its first line
		if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
		v.fails(cmd, 10*time.Second)
		v.nothingLeft()
	})

	for _, tt := range []struct {
		name string
		do   func(v *vmEnv) (mark, keyFile string)
		says string
	}{
		{"cancelled while it waits for a key from a pipe", func(v *vmEnv) (string, string) {
			fifo := filepath.Join(v.out, "fifo")
			if err := syscall.Mkfifo(fifo, 0o600); err != nil {
				v.t.Fatal(err)
			}
			go func() {
				for {
					// This fails with ENXIO until stead has the pipe open.
					w, err := os.OpenFile(fifo, os.O_WRONLY|syscall.O_NONBLOCK, 0)
					if err == nil {
						// Closed any earlier, it would end the read.
						v.t.Cleanup(func() { w.Close() })
						_ = os.WriteFile(filepath.Join(v.out, "opened"), nil, 0o644)
						return
					}
					if !errors.Is(err, syscall.ENXIO) {
						return
					}
					time.Sleep(20 * time.Millisecond)
				}
			}()
			return "opened", fifo
		}, ""},
		{"cancelled while podman waits for its storage", func(v *vmEnv) (string, string) {
			write("busy", "")(v.t, v.out)
			return "podman.pid", v.key("db1-test")
		}, ""},
		{"cancelled while sops waits", func(v *vmEnv) (string, string) {
			write("sops", "#!/bin/bash\necho $$ >\"$OUT/sops.pid\"\nexec sleep 600\n")(v.t, v.fakes)
			chmodX(v.t, filepath.Join(v.fakes, "sops"))
			return "sops.pid", v.key("db1-test")
		}, ""},
		{"cancelled while the local registry does not answer", func(v *vmEnv) (string, string) {
			v.env = append(v.env, "REGISTRY="+v.silent())
			write("rmfails", "")(v.t, v.out)
			return "asked", v.key("db1-test")
		}, "stead: podman rm stead-vm-"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			v := vmSetup(t)
			mark, keyFile := tt.do(v)
			cmd, stderr := v.startVM(bin, mark, "--host-key", "db1-test="+keyFile, "db1-test", "web1-test", "--", "true")
			if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
				t.Fatal(err)
			}
			v.fails(cmd, 10*time.Second)
			v.nothingLeft()
			if v.pids("qemu.*") != nil {
				t.Error("a VM started")
			}
			if tt.says != "" && !t.Failed() {
				if b, err := io.ReadAll(stderr); err != nil || !strings.Contains(string(b), tt.says) {
					t.Errorf("stderr %q, %v; want %q", b, err, tt.says)
				}
			}
		})
	}

	for _, tt := range []struct {
		name, command string
		code          int
	}{
		{"podman rm that hangs", "exit 7", 7},
		{"podman rm that hangs after a cancel", "kill -TERM $PPID; exec sleep 600", 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			v := vmSetup(t)
			write("rmhangs", "")(t, v.out)
			_, stderr, code := v.run(bin, "web1-test", "--", "sh", "-c", tt.command)
			if code != tt.code || !strings.Contains(stderr, "stead: podman rm stead-vm-") {
				t.Errorf("exit %d; want exit %d and the name of the container that is left\n%s", code, tt.code, stderr)
			}
			v.nothingLeft("web1-test")
		})
	}

	t.Run("reboot over a slow connection", func(t *testing.T) {
		v := vmSetup(t)
		_, port, _ := net.SplitHostPort(v.silent())
		// When the real ssh gives up on the handshake, no reboot was sent.
		v.hook("web1-test", `case $cmd in *reboot) timeout 7 "$REAL_SSH" -p `+port+` "$@"; [ $? = 124 ] || exit 255 ;; esac`)
		cmd, _ := v.startVM(bin, "rebooted.web1-test", "web1-test", "--", "true")
		if err := cmd.Wait(); err != nil {
			t.Error(err)
		}
		v.nothingLeft("web1-test")
	})

	t.Run("Killed run", func(t *testing.T) {
		v := vmSetup(t)
		cmd, _ := v.startVM(bin, "command.pid", "web1-test", "web2-test", "--", "sh", "-c", stubborn)
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		dir := v.runDir("web1-test")
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
		vms := v.pids("qemu.*")
		v.await("end of both VMs", func() bool { return !slices.ContainsFunc(vms, v.alive) })
		secret := strings.Split(v.k.read(v.key("web1-test")), "\n")[2]
		files := 0
		err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			files++
			if strings.Contains(readFile(t, p), secret) {
				t.Errorf("%s holds the host key", p)
			}
			return nil
		})
		if err != nil || files == 0 {
			t.Errorf("%d files in %s, %v; want the files of the killed run", files, dir, err)
		}
		if i, err := os.Stat(dir); err != nil || i.Mode().Perm() != 0o700 {
			t.Errorf("%s: %v, %v; want mode 0700", dir, i, err)
		}
	})
}

func TestVMLimits(t *testing.T) {
	bin, _ := buildVM(t, "400ms", "3s")
	for _, tt := range []struct{ name, hook, says string }{
		{"stock system that does not answer", `exit 255`, "5 minutes"},
		{"install step that does not end", `case $cmd in *"bootc install"*) exec sleep 600 ;; esac`, "30 minutes"},
		// The sleep ends, so that a run without the limit ends too, with the command's output.
		{"copy of the drop-in that does not end", `case $cmd in "install -m 644 "*) exec sleep 25 ;; esac`, "into the new system: it did not end within 30 minutes"},
		{"new system that does not answer", `case $cmd in *reboot) exit 255 ;; esac`, "10 minutes"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			v := vmSetup(t)
			v.hook("web1-test", tt.hook)
			stdout, stderr, code := v.run(bin, "web1-test", "--", "echo", "ran")
			if code != 1 || stdout != "" || !strings.Contains(stderr, tt.says) {
				t.Errorf("exit %d, stdout %q; want exit 1, no command and %q\n%s", code, stdout, tt.says, stderr)
			}
			v.nothingLeft("web1-test")
		})
	}
	t.Run("local registry that does not answer", func(t *testing.T) {
		t.Parallel()
		v := vmSetup(t)
		v.env = append(v.env, "REGISTRY="+v.silent())
		cmd, stderr := v.startVM(bin, "asked", "web1-test", "--", "true")
		v.fails(cmd, 10*time.Second)
		v.nothingLeft()
		if b, err := io.ReadAll(stderr); err != nil || !strings.Contains(string(b), "the local registry does not answer") {
			t.Errorf("stderr %q, %v", b, err)
		}
	})
}

func TestFedoraDisk(t *testing.T) {
	body := "disk"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, body) }))
	defer srv.Close()
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte("disk")))
	for _, tt := range []struct {
		body string
		ok   bool
	}{{"disk", true}, {"another disk", false}} {
		body = tt.body
		dir := filepath.Join(t.TempDir(), "stead-vm")
		err := fetchDisk(context.Background(), srv.URL, sum, filepath.Join(dir, "d.qcow2"))
		var names []string
		files, _ := os.ReadDir(dir)
		for _, f := range files {
			names = append(names, f.Name())
		}
		if tt.ok && (err != nil || !slices.Equal(names, []string{"d.qcow2"})) || !tt.ok && (err == nil || names != nil) {
			t.Errorf("a download of %q: %v, files %q", tt.body, err, names)
		}
	}
}

type cloudConfig struct {
	DisableRoot *bool                            `yaml:"disable_root"`
	Keys        []string                         `yaml:"ssh_authorized_keys"`
	HostKeys    map[string]string                `yaml:"ssh_keys"`
	Files       []struct{ Path, Content string } `yaml:"write_files"`
}

func (v *vmEnv) seed(host string) cloudConfig {
	v.t.Helper()
	img := filepath.Join(v.out, "seed."+host+".img")
	if l := v.k.must(v.out, v.k.env(), "mlabel", "-s", "-i", img, "::"); !strings.Contains(l, "CIDATA") {
		v.t.Errorf("the seed's label: %q, want CIDATA", l)
	}
	if m := v.k.must(v.out, v.k.env(), "mcopy", "-i", img, "::meta-data", "-"); !strings.Contains(m, "local-hostname: "+host+"\n") {
		v.t.Errorf("meta-data %q", m)
	}
	data := v.k.must(v.out, v.k.env(), "mcopy", "-i", img, "::user-data", "-")
	var c cloudConfig
	if err := yaml.Unmarshal([]byte(data), &c); err != nil || !strings.HasPrefix(data, "#cloud-config\n") {
		v.t.Fatalf("user-data: %v\n%s", err, data)
	}
	return c
}

func (v *vmEnv) steps(host string) []string {
	v.t.Helper()
	all := strings.Split(strings.TrimSuffix(v.read("steps."+host), "\x00"), "\x00")
	return slices.DeleteFunc(all, func(s string) bool { return s == "true" || strings.Contains(s, "ostree-booted") })
}
