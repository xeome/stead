package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/xeome/stead/internal/repo"
	"github.com/xeome/stead/internal/secrets"
)

// The checksum is from Fedora-Cloud-44-1.7-x86_64-CHECKSUM in the same folder.
const (
	fedoraDisk    = "Fedora-Cloud-Base-Generic-44-1.7.x86_64.qcow2"
	fedoraDiskURL = "https://download.fedoraproject.org/pub/fedora/linux/releases/44/Cloud/x86_64/images/" + fedoraDisk
	fedoraDiskSum = "28680fe5b371a5a82ebf43a31926e086a168e59949d03969c5093e7071f90b7f"
)

const dropIn = "/etc/containers/registries.conf.d/99-stead-vm.conf"

// The tests set these with -ldflags -X.
var (
	kvm          = "/dev/kvm"
	minute       = "1m"
	registryWait = "30s"
	removeWait   = "30s"
)

// In Fedora, Debian and Arch.
var firmware = [][2]string{
	{"/usr/share/edk2/ovmf/OVMF_CODE.fd", "/usr/share/edk2/ovmf/OVMF_VARS.fd"},
	{"/usr/share/OVMF/OVMF_CODE_4M.fd", "/usr/share/OVMF/OVMF_VARS_4M.fd"},
	{"/usr/share/edk2/x64/OVMF_CODE.4m.fd", "/usr/share/edk2/x64/OVMF_VARS.4m.fd"},
}

// main.go's init has run, because go build orders the files by name.
func init() {
	i := slices.IndexFunc(commands, func(c command) bool { return c.name == "install" })
	commands = slices.Insert(commands, i+1, command{"vm",
		"run [--host-key <host>=<file>]... [--qemu-args <host>=<args>]... <host>... -- <command> [args...]",
		"Boot the images of test hosts in local VMs, run command against them, remove the VMs and exit with the command's exit code.", vmCmd})
}

type vm struct {
	host, address string
	qemuArgs      []string
	files         string
	config        string
	hostKey       string
	user, token   string
	port          int
	steps         []installStep
}

func vmCmd(fs *flag.FlagSet, args []string) error {
	_ = fs.Parse(args)
	if fs.Arg(0) != "run" {
		return errUsage
	}
	keys, qemuArgs := map[string]string{}, map[string]string{}
	perHost := func(m map[string]string) func(string) error {
		return func(s string) error {
			host, value, ok := strings.Cut(s, "=")
			if !ok || value == "" {
				return errors.New("want <host>=<value>")
			}
			if _, twice := m[host]; twice {
				return fmt.Errorf("given twice for %s", host)
			}
			m[host] = value
			return nil
		}
	}
	fs.Func("host-key", "", perHost(keys))
	fs.Func("qemu-args", "", perHost(qemuArgs))
	args = fs.Args()[1:]
	var command, hosts []string
	if i := slices.Index(args, "--"); i >= 0 {
		args, command = args[:i], args[i+1:]
	}
	for _ = fs.Parse(args); fs.NArg() > 0; _ = fs.Parse(fs.Args()[1:]) {
		if slices.Contains(hosts, fs.Arg(0)) {
			return errUsage
		}
		hosts = append(hosts, fs.Arg(0))
	}
	for _, m := range []map[string]string{keys, qemuArgs} {
		for h := range m {
			if !slices.Contains(hosts, h) {
				return errUsage
			}
		}
	}
	if len(hosts) == 0 || len(command) == 0 {
		return errUsage
	}

	// A write to a closed stderr would end stead before its cleanup. Ignoring
	// the signal would pass on to the command.
	signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	progress.ctx = ctx
	defer context.AfterFunc(ctx, func() { fmt.Fprintln(progress, "stead: stopping the VMs:", context.Cause(ctx)) })()
	err := vmRun(ctx, hosts, keys, qemuArgs, command)
	if ctx.Err() != nil {
		return errReported
	}
	return err
}

func vmRun(ctx context.Context, hosts []string, keys, qemuArgs map[string]string, command []string) error {
	var r *repo.Repo
	var ok bool
	if err := until(ctx, func() { r, ok = load(".", ".") }); err != nil {
		return err
	}
	if !ok {
		return errReported
	}
	code, vars, faults := vmMachine()
	if _, err := exec.LookPath(command[0]); err != nil {
		faults = append(faults, err)
	}
	if len(faults) > 0 {
		for _, err := range faults {
			fmt.Fprintln(progress, "stead:", err)
		}
		return errReported
	}
	name := fmt.Sprintf("stead-vm-%d", os.Getpid())
	// Not $TMPDIR, because /tmp is often RAM.
	dir, err := os.MkdirTemp("/var/tmp", name+"-")
	if err != nil {
		return err
	}
	defer func() {
		if err := os.RemoveAll(dir); err != nil {
			fmt.Fprintln(progress, "stead:", err)
		}
	}()
	var vms []*vm
	for _, h := range hosts {
		v := &vm{host: h, qemuArgs: strings.Fields(qemuArgs[h]), files: filepath.Join(dir, h), config: filepath.Join(dir, "ssh_config")}
		why := v.prepare(ctx, r, keys[h])
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if why != "" {
			fmt.Fprintf(progress, "stead: %s: no VM: %s\n", h, why)
			err = errReported
		}
		vms = append(vms, v)
	}
	if err != nil {
		return err
	}

	cache, err := os.UserCacheDir()
	if err != nil {
		return err
	}
	disk := filepath.Join(cache, "stead-vm", fedoraDisk)
	if err := fetchDisk(ctx, fedoraDiskURL, fedoraDiskSum, disk); err != nil {
		return err
	}
	loginKey, err := sshFiles(dir, vms)
	if err != nil {
		return err
	}
	defer func() {
		d, _ := time.ParseDuration(removeWait)
		ctx, cancel := context.WithTimeout(context.Background(), d)
		defer cancel()
		// A closed stderr would end podman too, so it does not get stead's.
		out, err := own(ctx, "podman", "rm", "-f", "--ignore", "-v", "-t", "0", name).CombinedOutput()
		if err != nil {
			if ctx.Err() != nil {
				err = fmt.Errorf("it did not end within %s", removeWait)
			}
			fmt.Fprintf(progress, "stead: podman rm %s: %v\n%s", name, err, out)
		}
	}()
	registry, err := startRegistry(ctx, name)
	if err != nil {
		return err
	}
	for _, v := range vms {
		_, path := repo.Registry(v.address)
		push := own(ctx, "podman", "push", "--tls-verify=false", v.address+":"+v.host, registry+"/"+path+":"+v.host)
		push.Stderr = os.Stderr
		if err := push.Run(); err != nil {
			return fmt.Errorf("podman push to the local registry: %w", err)
		}
	}

	// The VMs outlive ctx, so that a command that gets SIGTERM can still reach them.
	running, kill := context.WithCancel(context.Background())
	var qemus, boots sync.WaitGroup
	defer func() { kill(); qemus.Wait() }()
	// The first cause to end booting decides: a VM that failed, a signal, or all VMs up.
	booting, end := context.WithCancelCause(ctx)
	fail := func(v *vm, err error) {
		err = fmt.Errorf("stead: %s: the VM failed: %w", v.host, err)
		if end(err); context.Cause(booting) == err {
			fmt.Fprintf(progress, "%v; the end of its console:\n%s", err, v.console())
		}
	}
	for _, v := range vms {
		boots.Go(func() {
			err := v.makeDisks(booting, disk, vars, loginKey, registry)
			if err == nil {
				qemus.Go(func() { fail(v, v.qemu(running, code)) })
				err = v.install(booting)
			}
			if err != nil {
				fail(v, err)
			}
		})
	}
	boots.Wait()
	up := errors.New("all VMs are up")
	if end(up); context.Cause(booting) != up {
		return errReported
	}

	cmd := exec.CommandContext(ctx, command[0], command[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Env = append(os.Environ(), "STEAD_VM_SSH_CONFIG="+vms[0].config, "STEAD_VM_REGISTRY="+registry)
	terminate(cmd)
	err = cmd.Run()
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return err
	}
	if s := exit.Sys().(syscall.WaitStatus); s.Signaled() {
		return exitCode(128 + int(s.Signal()))
	}
	return exitCode(exit.ExitCode())
}

func vmMachine() (code, vars string, faults []error) {
	if runtime.GOARCH != "amd64" {
		faults = append(faults, fmt.Errorf("stead vm run needs linux/amd64, not %s", runtime.GOARCH))
	}
	if f, err := os.OpenFile(kvm, os.O_RDWR, 0); err != nil {
		faults = append(faults, err)
	} else {
		f.Close()
	}
	for _, tool := range []string{"qemu-system-x86_64", "qemu-img", "mformat", "mcopy", "ssh", "ssh-keygen", "podman"} {
		if _, err := exec.LookPath(tool); err != nil {
			faults = append(faults, err)
		}
	}
	for _, f := range firmware {
		_, noCode := os.Stat(f[0])
		_, noVars := os.Stat(f[1])
		if noCode == nil && noVars == nil {
			return f[0], f[1], faults
		}
	}
	return "", "", append(faults, fmt.Errorf("no OVMF firmware: %s does not exist, nor does the file of another distribution", firmware[0][0]))
}

func (v *vm) prepare(ctx context.Context, r *repo.Repo, keyFile string) string {
	h := r.Hosts[v.host]
	if h == nil {
		return "hosts/" + v.host + " does not exist"
	}
	hostYML := "hosts/" + v.host + "/host.yml"
	if b, err := os.ReadFile(hostYML); err != nil || !repo.TestHost(b) {
		return hostYML + " does not set test_host: true, and a VM runs the host's real apps with its real secrets"
	}
	img := r.Images[h.Image]
	v.address, v.steps = img.Address, installSteps(r, v.host)
	tag := v.address + ":" + v.host
	exists := own(ctx, "podman", "image", "exists", tag)
	exists.Stderr = os.Stderr
	var exit *exec.ExitError
	if err := exists.Run(); errors.As(err, &exit) && exit.ExitCode() == 1 {
		return "no image " + tag + ": stead build makes it"
	} else if err != nil {
		return "podman image exists " + tag + ": " + err.Error()
	}

	key := v.files + ".key"
	switch {
	case keyFile != "":
		// The copy is 0600, which ssh-keygen and sops ask for, and keyFile can be a pipe.
		var b []byte
		var err error
		if cut := until(ctx, func() { b, err = os.ReadFile(keyFile) }); cut != nil {
			return cut.Error()
		}
		if err == nil {
			err = os.WriteFile(key, b, 0o600)
		}
		if err != nil {
			return err.Error()
		}
		// -P keeps ssh-keygen from asking for the passphrase.
		out, err := exec.Command("ssh-keygen", "-y", "-P", "", "-f", key).CombinedOutput()
		if err != nil {
			return "ssh-keygen cannot read " + keyFile + ": " + strings.TrimSpace(string(out))
		}
		if f := strings.Fields(string(out)); len(f) < 2 || f[0]+" "+f[1] != h.SSHHostKey {
			return keyFile + " is not the private half of ssh_host_key in " + hostYML
		}
		v.hostKey = h.SSHHostKey
	case h.SSHHostKey != "":
		return hostYML + " sets ssh_host_key, and --host-key " + v.host + "=<file> does not give its private half"
	default:
		pub, err := makeKey(key)
		if err != nil {
			return err.Error()
		}
		v.hostKey = pub
	}
	if img.Public {
		return ""
	}
	secret := filepath.Join(h.Dir, "secrets", "registry.env.sops")
	b, err := secrets.Decrypt(ctx, key, secret)
	if err != nil {
		return secret + ": " + err.Error()
	}
	for _, l := range strings.Split(string(b), "\n") {
		if s, ok := strings.CutPrefix(l, "REGISTRY_USER="); ok {
			v.user = s
		} else if s, ok := strings.CutPrefix(l, "REGISTRY_TOKEN="); ok {
			v.token = s
		}
	}
	if v.user == "" || v.token == "" {
		return secret + " needs REGISTRY_USER and REGISTRY_TOKEN"
	}
	return ""
}

func makeKey(file string) (pub string, err error) {
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "stead-vm", "-f", file).CombinedOutput(); err != nil {
		return "", fmt.Errorf("ssh-keygen: %w: %s", err, out)
	}
	b, err := os.ReadFile(file + ".pub")
	return strings.TrimSpace(string(b)), err
}

func fetchDisk(ctx context.Context, url, sum, dest string) error {
	if _, err := os.Stat(dest); err == nil {
		return nil
	}
	fmt.Fprintln(progress, "stead: downloading", url)
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", url, resp.Status)
	}
	f, err := os.CreateTemp(filepath.Dir(dest), filepath.Base(dest)+".part")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	hash := sha256.New()
	_, err = io.Copy(io.MultiWriter(f, hash), resp.Body)
	if err := errors.Join(err, f.Close()); err != nil {
		return fmt.Errorf("%s: %w", url, err)
	}
	if got := hex.EncodeToString(hash.Sum(nil)); got != sum {
		return fmt.Errorf("%s: its SHA-256 is %s, want %s", url, got, sum)
	}
	return os.Rename(f.Name(), dest)
}

// sshFiles picks each VM's port and writes the ssh config with the files it names. They hold for the stock system and the new one.
func sshFiles(dir string, vms []*vm) (loginKey string, err error) {
	login, known := filepath.Join(dir, "login"), filepath.Join(dir, "known_hosts")
	loginKey, err = makeKey(login)
	if err != nil {
		return "", err
	}
	var config, keys strings.Builder
	for _, v := range vms {
		// The listeners stay open until every VM has its port, so no two get the same.
		// ponytail: another program can take a port before QEMU does. Then QEMU does
		// not start and the run fails. QEMU could pick the port itself if that happens.
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return "", err
		}
		defer l.Close()
		v.port = l.Addr().(*net.TCPAddr).Port
		fmt.Fprintf(&config, "Host %s\n  HostName 127.0.0.1\n  Port %d\n  User root\n  HostKeyAlias %s\n", v.host, v.port, v.host)
		fmt.Fprintf(&config, "  IdentityFile %s\n  IdentitiesOnly yes\n  UserKnownHostsFile %s\n  GlobalKnownHostsFile /dev/null\n", login, known)
		fmt.Fprintf(&config, "  StrictHostKeyChecking yes\n  BatchMode yes\n  LogLevel ERROR\n")
		fmt.Fprintf(&keys, "%s %s\n", v.host, v.hostKey)
	}
	return loginKey, errors.Join(os.WriteFile(vms[0].config, []byte(config.String()), 0o600), os.WriteFile(known, []byte(keys.String()), 0o600))
}

func startRegistry(ctx context.Context, name string) (address string, err error) {
	run := own(ctx, "podman", "run", "-d", "--rm", "--name", name, "-p", "127.0.0.1::5000", "docker.io/library/registry:2")
	run.Stderr = os.Stderr
	if err := run.Run(); err != nil {
		return "", fmt.Errorf("podman run of the local registry: %w", err)
	}
	port := own(ctx, "podman", "port", name, "5000/tcp")
	port.Stderr = os.Stderr
	out, err := port.Output()
	if err != nil {
		return "", fmt.Errorf("podman port %s: %w", name, err)
	}
	address = strings.TrimSpace(string(out))
	d, _ := time.ParseDuration(registryWait)
	ctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+address+"/v2/", nil)
	if err != nil {
		return "", err
	}
	// podman's port forwarder accepts before the registry listens.
	for {
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			resp.Body.Close()
			return address, nil
		}
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("the local registry does not answer: %w", err)
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func (v *vm) makeDisks(ctx context.Context, disk, vars, loginKey, registry string) error {
	key, err := os.ReadFile(v.files + ".key")
	if err != nil {
		return err
	}
	_, port, _ := net.SplitHostPort(registry)
	_, path := repo.Registry(v.address)
	// 10.0.2.2 is this machine's loopback in QEMU's user network. A mirror would
	// fall back to the published image when the pull from it fails.
	user, err := json.Marshal(map[string]any{
		"disable_root":        false,
		"ssh_authorized_keys": []string{loginKey},
		"ssh_keys":            map[string]string{"ed25519_private": string(key), "ed25519_public": v.hostKey},
		"write_files": []map[string]string{{"path": dropIn, "content": fmt.Sprintf(
			"[[registry]]\nprefix = %q\nlocation = \"10.0.2.2:%s/%s\"\ninsecure = true\n", v.address, port, path)}},
	})
	if err != nil {
		return err
	}
	b, err := os.ReadFile(vars)
	if err == nil {
		err = os.WriteFile(v.files+".vars.fd", b, 0o600)
	}
	if err != nil {
		return err
	}
	seed := v.files + ".seed.img"
	for _, c := range []struct {
		stdin string
		args  []string
	}{
		// The install holds the host image twice and every app image.
		{"", []string{"qemu-img", "create", "-q", "-f", "qcow2", "-b", disk, "-F", "qcow2", v.files + ".qcow2", "100G"}},
		{"", []string{"mformat", "-C", "-i", seed, "-f", "2880", "-v", "CIDATA", "::"}},
		// JSON is YAML.
		{"#cloud-config\n" + string(user) + "\n", []string{"mcopy", "-i", seed, "-", "::user-data"}},
		{"instance-id: stead-vm\nlocal-hostname: " + v.host + "\n", []string{"mcopy", "-i", seed, "-", "::meta-data"}},
	} {
		cmd := own(ctx, c.args[0], c.args[1:]...)
		cmd.Stdin = strings.NewReader(c.stdin)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("%s: %w: %s", c.args[0], err, out)
		}
	}
	return nil
}

// qemu runs the VM until it ends, and says how it did.
func (v *vm) qemu(ctx context.Context, code string) error {
	cmd := own(ctx, "qemu-system-x86_64", append([]string{
		"-name", "stead-vm-" + v.host, "-machine", "q35,accel=kvm", "-cpu", "host", "-smp", "2", "-m", "4096",
		"-drive", "if=pflash,format=raw,readonly=on,file=" + code,
		"-drive", "if=pflash,format=raw,file=" + v.files + ".vars.fd",
		// By default QEMU pauses the VM when this machine's disk is full.
		"-drive", "if=virtio,format=qcow2,werror=report,file=" + v.files + ".qcow2",
		"-drive", "if=virtio,format=raw,readonly=on,file=" + v.files + ".seed.img",
		"-netdev", "user,id=n0,hostfwd=tcp:127.0.0.1:" + strconv.Itoa(v.port) + "-:22", "-device", "virtio-net-pci,netdev=n0",
		"-display", "none", "-monitor", "none", "-serial", "file:" + v.files + ".console",
	}, v.qemuArgs...)...)
	cmd.Cancel = func() error { return cmd.Process.Kill() }
	// Its end is a failure anyway, and a program that --qemu-args started can
	// still hold its output.
	cmd.WaitDelay = 5 * time.Second
	out := &hostLines{host: v.host}
	defer out.flush()
	cmd.Stdout, cmd.Stderr = out, out
	// QEMU ends when stead is killed. The kernel sends the signal when the thread
	// that started QEMU ends, so that thread must not end before QEMU does.
	cmd.SysProcAttr.Pdeathsig = syscall.SIGKILL
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("QEMU ended: %w", err)
	}
	return errors.New("QEMU ended: exit status 0")
}

func (v *vm) install(ctx context.Context) error {
	start := time.Now()
	say := func(what string) {
		fmt.Fprintf(progress, "stead: %s: %s after %d s\n", v.host, what, int(time.Since(start).Seconds()))
	}
	stock, cancel := limit(ctx, 5, "the stock system did not answer")
	defer cancel()
	if err := v.answers(stock, "true"); err != nil {
		return err
	}
	// QEMU keeps them open. Without a name they are gone however stead ends.
	for _, f := range []string{".key", ".seed.img", ".qcow2", ".vars.fd"} {
		if err := os.Remove(v.files + f); err != nil {
			return err
		}
	}
	say("the stock system is up")

	last := len(v.steps) - 2 // the reboot; the advice after it has no command
	for i, s := range v.steps[:last] {
		command, stdin := s.command, ""
		if i == 0 && v.user != "" {
			// podman login would test the login, and a test host can hold a placeholder.
			// The secrets script writes the same file on the host at boot.
			registry, _ := repo.Registry(v.address)
			command = "umask 077 && mkdir -p /etc/ostree && cat >/etc/ostree/auth.json"
			stdin = fmt.Sprintf(`{"auths":{"%s":{"auth":"%s"}}}`+"\n", registry, base64.StdEncoding.EncodeToString([]byte(v.user+":"+v.token)))
		}
		if err := v.step(ctx, fmt.Sprintf("step %d of stead install", i+1), command, stdin); err != nil {
			return err
		}
	}
	// Later updates come from the local registry too. The glob matches one deployment, or install fails.
	if err := v.step(ctx, "the copy of "+dropIn+" into the new system", "install -m 644 "+dropIn+" /ostree/deploy/default/deploy/*.0/etc/containers/registries.conf.d/", ""); err != nil {
		return err
	}
	say("the new system is installed")

	up, cancel := limit(ctx, 10, "the new system did not answer")
	defer cancel()
	// No ConnectTimeout: ssh would exit 255 on a slow handshake too, and no reboot was sent.
	err := v.ssh(up, "", v.steps[last].command, "-o", "ServerAliveInterval=5")
	if err != nil && !dropped(err) { // the reboot drops the connection
		return fmt.Errorf("step %d of stead install: %w", last+1, err)
	}
	// The stock system has the same keys, and answers until it is down.
	if err := v.answers(up, "test -e /run/ostree-booted"); err != nil {
		return err
	}
	say("the new system is up")
	return nil
}

func (v *vm) step(ctx context.Context, what, command, stdin string) error {
	ctx, cancel := limit(ctx, 30, "it did not end")
	defer cancel()
	if err := v.ssh(ctx, stdin, command); err != nil {
		if dropped(err) {
			// When QEMU ends, ssh can end before stead sees that. QEMU's end is the cause to report.
			select {
			case <-ctx.Done():
			case <-time.After(time.Second):
			}
		}
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

func dropped(err error) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit) && exit.ExitCode() == 255
}

// For a system that can go away while ssh waits for it.
var polling = []string{"-o", "ConnectTimeout=5", "-o", "ServerAliveInterval=5"}

func (v *vm) ssh(ctx context.Context, stdin, command string, options ...string) error {
	out := &hostLines{host: v.host}
	defer out.flush()
	return v.sshTo(ctx, out, stdin, command, options...)
}

func (v *vm) sshTo(ctx context.Context, out io.Writer, stdin, command string, options ...string) error {
	cmd := own(ctx, "ssh", slices.Concat([]string{"-F", v.config}, options, []string{v.host, command})...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(stdin), out, out
	err := cmd.Run()
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	return err
}

func (v *vm) answers(ctx context.Context, check string) error {
	var why string
	for {
		var out bytes.Buffer
		err := v.sshTo(ctx, &out, "", check, polling...)
		if err == nil {
			return nil
		}
		if s := strings.TrimSpace(out.String()); s != "" {
			why = "; ssh says: " + s
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w%s", context.Cause(ctx), why)
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func (v *vm) console() string {
	b, _ := os.ReadFile(v.files + ".console")
	lines := strings.SplitAfter(strings.TrimRight(string(b), "\n")+"\n", "\n")
	return strings.Join(lines[max(0, len(lines)-31):], "")
}

func limit(ctx context.Context, n int, what string) (context.Context, context.CancelFunc) {
	d, _ := time.ParseDuration(minute)
	return context.WithTimeoutCause(ctx, time.Duration(n)*d, fmt.Errorf("%s within %d minutes", what, n))
}

// A ^C at the terminal goes to stead's process
// group, which it is not in, so that only stead stops it.
func own(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	terminate(cmd)
	return cmd
}

func terminate(cmd *exec.Cmd) {
	cmd.Cancel = func() error {
		// Set earlier, it would also fail a command that ended well while the
		// reader of stead's stderr pauses.
		cmd.WaitDelay = 5 * time.Second
		return cmd.Process.Signal(syscall.SIGTERM)
	}
}

// until runs f, and leaves it behind when ctx ends first: nothing else ends a
// read or a write that waits for the other end of a pipe.
func until(ctx context.Context, f func()) error {
	done := make(chan struct{})
	go func() { f(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}

// progress takes all that stead itself writes to stderr during a run. After a
// cancel it waits a second for a reader, once, so that one who reads still gets
// what the cleanup says. It never fails, because a closed log must not fail a step.
var progress = &stderrWriter{ctx: context.Background()}

type stderrWriter struct {
	ctx    context.Context
	mu     sync.Mutex
	unread bool
}

func (w *stderrWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.unread {
		return len(p), nil
	}
	// The caller reuses p, and a write left behind still reads it.
	line, done := bytes.Clone(p), make(chan struct{})
	if until(w.ctx, func() { _, _ = os.Stderr.Write(line); close(done) }) != nil {
		select {
		case <-done:
		case <-time.After(time.Second):
			w.unread = true
		}
	}
	return len(p), nil
}

type hostLines struct {
	host string
	rest []byte
}

func (w *hostLines) Write(p []byte) (int, error) {
	w.rest = append(w.rest, p...)
	for {
		i := bytes.IndexByte(w.rest, '\n')
		if i < 0 {
			return len(p), nil
		}
		fmt.Fprintf(progress, "%s: %s\n", w.host, w.rest[:i])
		w.rest = w.rest[i+1:]
	}
}

func (w *hostLines) flush() {
	if len(w.rest) > 0 {
		fmt.Fprintf(progress, "%s: %s\n", w.host, w.rest)
	}
}
