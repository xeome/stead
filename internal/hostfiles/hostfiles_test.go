package hostfiles

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The digests in testdata, which is bootc status output saved from a real host.
const (
	bootedDigest = "sha256:6db06b249966c9ff1c6589a4cce052722513a41e10e492e74e6022918a5a024f"
	stagedDigest = "sha256:3406f0f1d309e7cceb22faee99f3bcc70de37bd9f8cca43ec8dc115c5bb23a62"
	// status.booted.cachedUpdate in staged-after-c.json: an older download that bootc never clears.
	staleDigest = "sha256:eabb646db86af481a7b8ac37dbb33cb139c536c95f578df1257ba912b551ac3e"
)

const (
	updater     = "usr/libexec/stead/update"
	redRecord   = "usr/lib/greenboot/red.d/50-stead-bad-digest.sh"
	redCounter  = "usr/lib/greenboot/red.d/40-stead-boot-counter.sh"
	redAlert    = "usr/lib/greenboot/red.d/60-stead-alert.sh"
	leftover    = "usr/libexec/stead/clear-boot-counter"
	settled     = "usr/libexec/stead/settled"
	secrets     = "usr/libexec/stead/secrets"
	badList     = "var/lib/stead/bad-digests"
	systemUnits = "usr/lib/systemd/system/"
)

type host struct {
	t    *testing.T
	root string
	tmp  string
	env  []string
}

func newHost(t *testing.T, s Settings) *host {
	t.Helper()
	h := &host{t: t, root: t.TempDir(), tmp: t.TempDir()}
	if _, _, err := Write(h.root, s); err != nil {
		t.Fatal(err)
	}
	h.env = []string{
		"PATH=" + filepath.Join(h.tmp, "bin") + ":" + os.Getenv("PATH"),
		"HOME=" + h.tmp,
		"STEAD_ROOT=" + h.root,
		"OUT=" + h.tmp,
	}
	writeFile(t, filepath.Join(h.tmp, "bin/podman"), podmanStub, 0o755)
	return h
}

const podmanStub = `#!/bin/sh
d=$OUT/podman-secrets
mkdir -p "$d"
echo "$*" >>"$OUT/podman.log"
[ "$1" = secret ] || exit 64
case $2 in
ls)
	[ "$3 $4" = "--format {{.Name}}" ] || exit 64
	ls "$d"
	;;
rm)
	shift 2
	for n; do
		[ -e "$d/$n" ] || { echo "no such secret: $n" >&2; exit 1; }
		rm "$d/$n"
	done
	;;
create)
	[ $# -eq 4 ] && [ "$4" = - ] || exit 64
	[ -e "$d/$3" ] && { echo "secret name in use: $3" >&2; exit 125; }
	cat >"$d/$3"
	;;
*) exit 64 ;;
esac
`

func (h *host) putPodmanSecret(name, value string) {
	h.t.Helper()
	writeFile(h.t, filepath.Join(h.tmp, "podman-secrets", name), value, 0o600)
}

func (h *host) podmanSecrets() map[string]string {
	h.t.Helper()
	out := map[string]string{}
	dir := filepath.Join(h.tmp, "podman-secrets")
	es, err := os.ReadDir(dir)
	if err != nil {
		h.t.Fatal(err)
	}
	for _, e := range es {
		out[e.Name()] = readFile(h.t, filepath.Join(dir, e.Name()))
	}
	return out
}

func (h *host) podmanCalls() []string {
	h.t.Helper()
	b, err := os.ReadFile(filepath.Join(h.tmp, "podman.log"))
	if err != nil {
		h.t.Fatal(err)
	}
	return strings.Split(string(b), "\n")[:strings.Count(string(b), "\n")]
}

func (h *host) command(rel string, env ...string) *exec.Cmd {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	h.t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, filepath.Join(h.root, rel))
	cmd.Env = append(slices.Clone(h.env), env...)
	cmd.WaitDelay = 5 * time.Second
	return cmd
}

func (h *host) run(rel string, env ...string) int {
	h.t.Helper()
	out, err := h.command(rel, env...).CombinedOutput()
	if len(out) > 0 {
		h.t.Logf("%s: %s", rel, out)
	}
	return exitCode(h.t, err)
}

func exitCode(t *testing.T, err error) int {
	t.Helper()
	var ee *exec.ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &ee):
		return ee.ExitCode()
	}
	t.Fatal(err)
	return -1
}

func (h *host) fakeBootc(before, after string) {
	h.t.Helper()
	writeFile(h.t, filepath.Join(h.tmp, "bin/rpm-ostree"), "#!/bin/sh\necho \"$*\" >>\"$OUT/rpm-ostree.log\"\n", 0o755)
	os.Remove(filepath.Join(h.tmp, "rpm-ostree.log"))
	writeFile(h.t, filepath.Join(h.tmp, "bin/bootc"), `#!/bin/sh
echo "$*" >>"$OUT/bootc.log"
case "$*" in
"status --format=json")
	if grep -qx "upgrade --download-only" "$OUT/bootc.log"; then
		cat "$BOOTC_AFTER"
	else
		cat "$BOOTC_BEFORE"
	fi
	;;
"upgrade --download-only" | "upgrade --from-downloaded --apply") ;;
*)
	echo "fake bootc: unexpected: $*" >&2
	exit 64
	;;
esac
`, 0o755)
	os.Remove(filepath.Join(h.tmp, "bootc.log"))
	for i, p := range []string{before, after} {
		abs, err := filepath.Abs(p)
		if err != nil {
			h.t.Fatal(err)
		}
		h.env = append(h.env, []string{"BOOTC_BEFORE=", "BOOTC_AFTER="}[i]+abs)
	}
}

func (h *host) bootcCalls() []string {
	h.t.Helper()
	return strings.Split(strings.TrimSuffix(readFile(h.t, filepath.Join(h.tmp, "bootc.log")), "\n"), "\n")
}

func (h *host) rpmOstreeCalls() []string {
	h.t.Helper()
	b, err := os.ReadFile(filepath.Join(h.tmp, "rpm-ostree.log"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		h.t.Fatal(err)
	}
	return strings.Split(string(b), "\n")[:strings.Count(string(b), "\n")]
}

func afterApply(t *testing.T) string {
	t.Helper()
	var st map[string]any
	if err := json.Unmarshal([]byte(readFile(t, "testdata/staged-after-c.json")), &st); err != nil {
		t.Fatal(err)
	}
	status := st["status"].(map[string]any)
	status["booted"], status["staged"] = status["staged"], nil
	b, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "status.json")
	writeFile(t, p, string(b), 0o644)
	return p
}

func writeFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func perm(t *testing.T, path string) os.FileMode {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func TestUpdater(t *testing.T) {
	const (
		download = "upgrade --download-only"
		status   = "status --format=json"
		apply    = "upgrade --from-downloaded --apply"
		discard  = "cleanup -p"
	)
	tests := []struct {
		name          string
		after         string
		listed        []string
		want          []string
		wantRpmOstree []string
	}{
		{"Newer image is applied", "staged-after-c.json", []string{staleDigest}, []string{download, status, apply}, nil},
		{"Listed digest is not applied", "staged-after-c.json", []string{stagedDigest}, []string{download, status}, []string{discard}},
		{"Digest listed twice is not applied", "staged-after-c.json", []string{stagedDigest, stagedDigest}, []string{download, status}, []string{discard}},
		{"No newer image", "staged-null.json", nil, []string{download, status}, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := newHost(t, Settings{})
			if tc.listed != nil {
				writeFile(t, filepath.Join(h.root, badList), strings.Join(tc.listed, "\n")+"\n", 0o644)
			}
			h.fakeBootc("testdata/staged-null.json", "testdata/"+tc.after)
			if code := h.run(updater); code != 0 {
				t.Errorf("updater exits %d, want 0", code)
			}
			if got := h.bootcCalls(); !slices.Equal(got, tc.want) {
				t.Errorf("bootc calls %q, want %q", got, tc.want)
			}
			if got := h.rpmOstreeCalls(); !slices.Equal(got, tc.wantRpmOstree) {
				t.Errorf("rpm-ostree calls %q, want %q", got, tc.wantRpmOstree)
			}
		})
	}

	t.Run("Rolled-back image is skipped", func(t *testing.T) {
		h := newHost(t, Settings{})
		writeFile(t, filepath.Join(h.root, badList), "", 0o644) // tmpfiles.d/stead.conf creates it at boot
		red := afterApply(t)
		h.fakeBootc(red, red)
		h.bootTools("ext2/ext3", nextDeployment+stagedDigest+"\n", false)
		if code := h.run(redRecord); code != 0 {
			t.Fatalf("red.d record exits %d, want 0", code)
		}
		h.fakeBootc("testdata/staged-null.json", "testdata/staged-after-c.json")
		if code := h.run(updater); code != 0 {
			t.Errorf("updater exits %d, want 0", code)
		}
		if got, want := h.bootcCalls(), []string{download, status}; !slices.Equal(got, want) {
			t.Errorf("bootc calls %q, want %q", got, want)
		}
		if got, want := h.rpmOstreeCalls(), []string{discard}; !slices.Equal(got, want) {
			t.Errorf("rpm-ostree calls %q, want %q", got, want)
		}
	})
}

func TestRedBootRecord(t *testing.T) {
	t.Run("Red boot is recorded", func(t *testing.T) {
		h := newHost(t, Settings{})
		list := filepath.Join(h.root, badList)
		writeFile(t, list, staleDigest+"\n", 0o644)
		h.fakeBootc("testdata/staged-null.json", "testdata/staged-null.json")
		h.bootTools("ext2/ext3", nextDeployment+bootedDigest+"\n", false)
		if code := h.run(redRecord); code != 0 {
			t.Fatalf("red.d record exits %d, want 0", code)
		}
		if got, want := readFile(t, list), staleDigest+"\n"+bootedDigest+"\n"; got != want {
			t.Errorf("bad-digests holds %q, want %q", got, want)
		}
	})
}

// greenboot's name for the digest of an update that it is trying.
const nextDeployment = "greenboot_next_deployment_id="

func TestSettled(t *testing.T) {
	const status = "status --format=json"
	noDigest := filepath.Join(t.TempDir(), "status.json")
	writeFile(t, noDigest, `{"status":{"booted":{"image":{"imageDigest":null}},"staged":null}}`, 0o644)
	for _, tc := range []struct {
		name, grubenv, status string
		also                  []string
		fails                 string
		settled               bool
		wantBootc             []string
	}{
		{name: "Boot without an update is settled", grubenv: "env_block=512+1\nboot_success=1\n", settled: true},
		{name: "another digest", grubenv: "boot_success=0\n" + nextDeployment + stagedDigest + "\n", settled: true, wantBootc: []string{status}},
		{name: "Boot of an update is not settled", grubenv: "boot_success=0\n" + nextDeployment + bootedDigest + "\nboot_counter=3\n", wantBootc: []string{status}},
		{name: "Unknown greenboot variable is not settled", grubenv: "greenboot_some_future_name=1\n", also: []string{
			"greenboot_some_future_name=1\n" + nextDeployment + stagedDigest + "\n",
			nextDeployment + "sha256:6db06b24\n",
		}},
		{name: "grub2-editenv fails", grubenv: "boot_success=1\n", fails: "grub2-editenv"},
		{name: "bootc fails", grubenv: nextDeployment + stagedDigest + "\n", fails: "bootc", wantBootc: []string{status}},
		{name: "status without a digest", grubenv: nextDeployment + stagedDigest + "\n", status: noDigest, wantBootc: []string{status}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, grubenv := range append([]string{tc.grubenv}, tc.also...) {
				h := newHost(t, Settings{})
				st := cmp.Or(tc.status, "testdata/staged-null.json")
				h.fakeBootc(st, st)
				h.bootTools("ext2/ext3", grubenv, false)
				if tc.fails != "" {
					p := filepath.Join(h.tmp, "bin", tc.fails)
					if err := os.Rename(p, p+".real"); err != nil {
						t.Fatal(err)
					}
					writeFile(t, p, "#!/bin/sh\n\"$0.real\" \"$@\"\nexit 1\n", 0o755)
				}
				if code := h.run(settled); (code == 0) != tc.settled {
					t.Errorf("with %q settled exits %d, want 0: %v", grubenv, code, tc.settled)
				}
				if all, _ := h.bootCalls(); !slices.Equal(all, []string{"grub2-editenv /boot/grub2/grubenv list"}) {
					t.Errorf("with %q calls %q, want one list of /boot/grub2/grubenv", grubenv, all)
				}
				var got []string
				if exists(filepath.Join(h.tmp, "bootc.log")) {
					got = h.bootcCalls()
				}
				if !slices.Equal(got, tc.wantBootc) {
					t.Errorf("with %q bootc calls %q, want %q", grubenv, got, tc.wantBootc)
				}
			}
		})
	}
}

func TestBadDigest(t *testing.T) {
	record := func(t *testing.T, grubenv string, breakIt func(h *host)) string {
		t.Helper()
		h := newHost(t, Settings{})
		list := filepath.Join(h.root, badList)
		writeFile(t, list, staleDigest+"\n", 0o644)
		h.fakeBootc("testdata/staged-null.json", "testdata/staged-null.json")
		h.bootTools("ext2/ext3", grubenv, false)
		if breakIt != nil {
			breakIt(h)
		}
		if code := h.run(redRecord); code != 0 {
			t.Errorf("red.d record exits %d, want 0", code)
		}
		return readFile(t, list)
	}
	const added = staleDigest + "\n" + bootedDigest + "\n"
	t.Run("red boot of an update", func(t *testing.T) {
		if got := record(t, nextDeployment+bootedDigest+"\n", nil); got != added {
			t.Errorf("bad-digests holds %q, want %q", got, added)
		}
	})
	t.Run("Red boot without an update is not recorded", func(t *testing.T) {
		if got, want := record(t, "boot_success=1\n", nil), staleDigest+"\n"; got != want {
			t.Errorf("bad-digests holds %q, want %q", got, want)
		}
	})
	t.Run("settled that fails", func(t *testing.T) {
		for name, breakIt := range map[string]func(h *host){
			"missing": func(h *host) { os.Remove(filepath.Join(h.root, settled)) },
			"exits 3": func(h *host) { writeFile(t, filepath.Join(h.root, settled), "#!/bin/sh\nexit 3\n", 0o755) },
		} {
			if got := record(t, "boot_success=1\n", breakIt); got != added {
				t.Errorf("%s: bad-digests holds %q, want %q", name, got, added)
			}
		}
	})
}

func (h *host) bootTools(fstype, grubenv string, mountFails bool) {
	h.t.Helper()
	h.env = append(h.env, "FSTYPE="+fstype, "GRUBENV="+grubenv)
	if mountFails {
		h.env = append(h.env, "MOUNT_FAILS=1")
	}
	writeFile(h.t, filepath.Join(h.tmp, "bin/stat"), `#!/bin/sh
[ "$*" = "-f -c %T /boot" ] || exit 64
echo "$FSTYPE"
`, 0o755)
	writeFile(h.t, filepath.Join(h.tmp, "bin/mount"), `#!/bin/sh
echo "mount $*" >>"$OUT/boot.log"
[ "$*" = "-o remount,rw /boot" ] || exit 64
[ -e "$OUT/mounted" ] && [ -z "$MOUNT_FAILS" ] || exit 32
touch "$OUT/writable"
`, 0o755)
	writeFile(h.t, filepath.Join(h.tmp, "bin/grub2-editenv"), `#!/bin/sh
echo "grub2-editenv $*" >>"$OUT/boot.log"
case "$*" in
"/boot/grub2/grubenv list") touch "$OUT/mounted" && printf '%s' "$GRUBENV" ;;
"/boot/grub2/grubenv set "* | "/boot/grub2/grubenv unset "*) [ -e "$OUT/writable" ] ;;
*) exit 64 ;;
esac
`, 0o755)
}

func (h *host) bootCalls() (all, writes []string) {
	h.t.Helper()
	b, err := os.ReadFile(filepath.Join(h.tmp, "boot.log"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		h.t.Fatal(err)
	}
	for c := range strings.Lines(string(b)) {
		c = strings.TrimSuffix(c, "\n")
		all = append(all, c)
		if strings.Contains(c, "set ") {
			writes = append(writes, c)
		}
	}
	return all, writes
}

func TestBootCounter(t *testing.T) {
	for _, tc := range []struct {
		name, fstype, grubenv string
		want                  []string
	}{
		{"Red boot on a btrfs /boot counts down", "btrfs", "env_block=512+1\nboot_counter=3\n", []string{"grub2-editenv /boot/grub2/grubenv set boot_counter=2"}},
		{"btrfs at 1", "btrfs", "boot_counter=1\n", []string{"grub2-editenv /boot/grub2/grubenv set boot_counter=0"}},
		{"ext4", "ext2/ext3", "boot_counter=3\n", nil},
		{"btrfs at 0", "btrfs", "boot_counter=0\n", nil},
		{"btrfs at -1", "btrfs", "boot_counter=-1\n", nil},
		{"btrfs without a counter", "btrfs", "env_block=512+1\n", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHost(t, Settings{})
			h.bootTools(tc.fstype, tc.grubenv, false)
			if code := h.run(redCounter); code != 0 {
				t.Errorf("red.d counter exits %d, want 0", code)
			}
			if _, writes := h.bootCalls(); !slices.Equal(writes, tc.want) {
				t.Errorf("writes %q, want %q", writes, tc.want)
			}
		})
	}
	t.Run("btrfs that stays read-only", func(t *testing.T) {
		h := newHost(t, Settings{})
		h.bootTools("btrfs", "boot_counter=3\n", true)
		if code := h.run(redCounter); code == 0 {
			t.Error("red.d counter exits 0, want a failure")
		}
		if _, writes := h.bootCalls(); writes != nil {
			t.Errorf("writes %q, want none", writes)
		}
	})
}

func TestLeftoverCounter(t *testing.T) {
	unset := []string{"grub2-editenv /boot/grub2/grubenv unset boot_counter"}
	for _, tc := range []struct {
		name, result, grubenv string
		want                  []string
	}{
		{"Counter is removed after greenboot gave up", "exit-code", "boot_success=0\nboot_counter=0\n", unset},
		{"at -1", "signal", "boot_success=0\nboot_counter=-1\n", unset},
		{"at 1", "exit-code", "boot_success=0\nboot_counter=1\n", nil},
		{"without a counter", "exit-code", "boot_success=0\n", nil},
		{"Counter stays after a failed rollback", "exit-code", "boot_counter=0\ngreenboot_next_deployment_id=sha256:6429bcd6\n", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHost(t, Settings{})
			h.bootTools("ext2/ext3", tc.grubenv, false)
			if code := h.run(leftover, "SERVICE_RESULT="+tc.result); code != 0 {
				t.Errorf("clear-boot-counter exits %d, want 0", code)
			}
			if _, writes := h.bootCalls(); !slices.Equal(writes, tc.want) {
				t.Errorf("writes %q, want %q", writes, tc.want)
			}
		})
	}
	t.Run("after a check that passed", func(t *testing.T) {
		h := newHost(t, Settings{})
		h.bootTools("ext2/ext3", "boot_counter=0\n", false)
		if code := h.run(leftover, "SERVICE_RESULT=success"); code != 0 {
			t.Errorf("clear-boot-counter exits %d, want 0", code)
		}
		if all, _ := h.bootCalls(); all != nil {
			t.Errorf("calls %q, want none", all)
		}
	})
	t.Run("drop-in", func(t *testing.T) {
		got := dropInLines(t, "greenboot-healthcheck.service.d/50-stead-boot-counter.conf")
		if want := []string{"[Service]ExecStopPost=/" + leftover}; !slices.Equal(got, want) {
			t.Errorf("drop-in holds %q, want %q", got, want)
		}
	})
}

func TestAlert(t *testing.T) {
	const journalctl = `#!/bin/sh
n=20 unit=
while [ $# -gt 0 ]; do
	case $1 in
	-n) n=$2 && shift ;;
	-u) unit=$2 && shift ;;
	esac
	shift
done
[ "$unit" = greenboot-healthcheck.service ] || exit 0
seq 1 20 | sed 's/^/health check line /' | tail -n "$n"
`
	const good = `#!/bin/sh
echo 20-good >>"$OUT/order"
printf '%s\n' "$@" >"$OUT/args"
cat >"$OUT/detail"
`
	var last15 strings.Builder
	for i := 6; i <= 20; i++ {
		fmt.Fprintf(&last15, "health check line %d\n", i)
	}
	hostname, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name string
		bad  string
		env  []string
	}{
		{"One alert script fails", "exit 1", nil},
		{"One alert script hangs", "exec sleep 60", []string{"STEAD_ALERT_TIMEOUT=1"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := newHost(t, Settings{})
			writeFile(t, filepath.Join(h.tmp, "bin/journalctl"), journalctl, 0o755)
			alertD := filepath.Join(h.root, "usr/lib/stead/alert.d")
			writeFile(t, filepath.Join(alertD, "10-bad"), "#!/bin/sh\necho 10-bad >>\"$OUT/order\"\n"+tc.bad+"\n", 0o755)
			writeFile(t, filepath.Join(alertD, "20-good"), good, 0o755)

			start := time.Now()
			if code := h.run(redAlert, tc.env...); code != 0 {
				t.Errorf("red.d alert exits %d, want 0", code)
			}
			if d := time.Since(start); d > 20*time.Second {
				t.Errorf("red.d alert took %v", d)
			}
			if got, want := readFile(t, filepath.Join(h.tmp, "order")), "10-bad\n20-good\n"; got != want {
				t.Errorf("scripts ran as %q, want %q", got, want)
			}
			args := strings.Split(strings.TrimSuffix(readFile(t, filepath.Join(h.tmp, "args")), "\n"), "\n")
			if len(args) != 2 || args[0] != "red" || !strings.HasPrefix(args[1], hostname+": ") {
				t.Errorf("20-good got arguments %q, want red and a title that starts with %q", args, hostname+": ")
			}
			if got := readFile(t, filepath.Join(h.tmp, "detail")); got != last15.String() {
				t.Errorf("20-good got detail %q, want %q", got, last15.String())
			}
		})
	}

	t.Run("No alert script", func(t *testing.T) {
		h := newHost(t, Settings{})
		writeFile(t, filepath.Join(h.tmp, "bin/journalctl"), journalctl, 0o755)
		if code := h.run(redAlert); code != 0 {
			t.Errorf("red.d alert exits %d, want 0", code)
		}
	})
}

func TestUpdaterFailureAlerts(t *testing.T) {
	const journalctl = `#!/bin/sh
n=60 unit=
while [ $# -gt 0 ]; do
	case $1 in
	-n) n=$2 && shift ;;
	-u) unit=$2 && shift ;;
	esac
	shift
done
[ "$unit" = stead-update.service ] || exit 0
seq 1 60 | sed 's/^/updater line /' | tail -n "$n"
`
	const good = `#!/bin/sh
printf '%s\n' "$@" >"$OUT/args"
cat >"$OUT/detail"
`
	t.Run("Updater failure alerts", func(t *testing.T) {
		h := newHost(t, Settings{})

		section, onFailure := "", ""
		for _, line := range strings.Split(readFile(t, filepath.Join(h.root, systemUnits+"stead-update.service")), "\n") {
			if strings.HasPrefix(line, "[") {
				section = line
			}
			if v, ok := strings.CutPrefix(line, "OnFailure="); ok {
				onFailure += section + v
			}
		}
		if want := "[Unit]stead-alert@%n.service"; onFailure != want {
			t.Errorf("stead-update.service has OnFailure %q, want %q", onFailure, want)
		}

		var execStart []string
		for _, line := range strings.Split(readFile(t, filepath.Join(h.root, systemUnits+"stead-alert@.service")), "\n") {
			if strings.HasPrefix(line, "ExecStart=") {
				execStart = append(execStart, line)
			}
		}
		if want := []string{"ExecStart=/usr/libexec/stead/unit-failed %i"}; !slices.Equal(execStart, want) {
			t.Errorf("stead-alert@.service has %q, want %q", execStart, want)
		}

		writeFile(t, filepath.Join(h.tmp, "bin/journalctl"), journalctl, 0o755)
		writeFile(t, filepath.Join(h.root, "usr/lib/stead/alert.d/20-good"), good, 0o755)
		cmd := h.command("usr/libexec/stead/unit-failed")
		cmd.Args = append(cmd.Args, "stead-update.service")
		out, err := cmd.CombinedOutput()
		if code := exitCode(t, err); code != 0 {
			t.Errorf("unit-failed exits %d, want 0: %s", code, out)
		}
		if got, want := readFile(t, filepath.Join(h.tmp, "args")), "warning\nstead-update.service\n"; got != want {
			t.Errorf("20-good got arguments %q, want %q", got, want)
		}
		var last50 strings.Builder
		for i := 11; i <= 60; i++ {
			fmt.Fprintf(&last50, "updater line %d\n", i)
		}
		if got := readFile(t, filepath.Join(h.tmp, "detail")); got != last50.String() {
			t.Errorf("20-good got detail %q, want %q", got, last50.String())
		}
	})
}

const hostKey = "etc/ssh/ssh_host_ed25519_key"

func (h *host) sshHostKey() string {
	h.t.Helper()
	key := filepath.Join(h.root, hostKey)
	if err := os.MkdirAll(filepath.Dir(key), 0o755); err != nil {
		h.t.Fatal(err)
	}
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "", "-f", key).CombinedOutput(); err != nil {
		h.t.Fatalf("ssh-keygen: %v: %s", err, out)
	}
	return strings.TrimSpace(readFile(h.t, key+".pub"))
}

func (h *host) addSecret(name, recipient, plain string) {
	h.t.Helper()
	src := filepath.Join(h.t.TempDir(), name+".env")
	writeFile(h.t, src, plain, 0o600)
	cmd := exec.Command("sops", "--encrypt", "--age", recipient, "--input-type", "dotenv", "--output-type", "dotenv", src)
	cmd.Env = h.env
	out, err := cmd.Output()
	if err != nil {
		h.t.Fatalf("sops: %v", err)
	}
	writeFile(h.t, filepath.Join(h.root, "usr/share/stead/secrets", name+".env.sops"), string(out), 0o644)
}

func TestSecrets(t *testing.T) {
	for _, tool := range []string{"sops", "ssh-keygen"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Fatalf("these tests need %s: %v", tool, err)
		}
	}
	t.Run("App secrets are decrypted", func(t *testing.T) {
		h := newHost(t, Settings{})
		h.addSecret("app", h.sshHostKey(), "TOKEN=s3cret\n")
		if code := h.run(secrets); code != 0 {
			t.Fatalf("secrets exits %d, want 0", code)
		}
		out := filepath.Join(h.root, "run/stead/secrets")
		if got, want := readFile(t, filepath.Join(out, "app.env")), "TOKEN=s3cret\n"; got != want {
			t.Errorf("app.env holds %q, want %q", got, want)
		}
		if m := perm(t, filepath.Join(out, "app.env")); m != 0o600 {
			t.Errorf("app.env has mode %o, want 600", m)
		}
		if m := perm(t, out); m != 0o700 {
			t.Errorf("%s has mode %o, want 700", out, m)
		}
		if exists(filepath.Join(h.root, "run/ostree/auth.json")) {
			t.Error("auth.json exists with no registry.env")
		}
	})

	t.Run("Podman secrets follow the image", func(t *testing.T) {
		h := newHost(t, Settings{SecretFiles: []string{"app URL"}})
		h.putPodmanSecret("stead-old_K", "old")
		h.putPodmanSecret("stead-app_URL", "stale")
		h.putPodmanSecret("other", "theirs")
		h.addSecret("app", h.sshHostKey(), "URL=new\n")
		if code := h.run(secrets); code != 0 {
			t.Fatalf("secrets exits %d, want 0", code)
		}
		if got, want := h.podmanSecrets(), map[string]string{"other": "theirs", "stead-app_URL": "new"}; !maps.Equal(got, want) {
			t.Errorf("podman secrets %q, want %q", got, want)
		}
	})

	t.Run("Secret value byte for byte", func(t *testing.T) {
		h := newHost(t, Settings{SecretFiles: []string{"app URL", "app URL_2"}})
		h.addSecret("app", h.sshHostKey(), "URL=https://z/api?api_key=a=b \nURL_2=x\n")
		if code := h.run(secrets); code != 0 {
			t.Fatalf("secrets exits %d, want 0", code)
		}
		if got, want := h.podmanSecrets(), map[string]string{"stead-app_URL": "https://z/api?api_key=a=b ", "stead-app_URL_2": "x"}; !maps.Equal(got, want) {
			t.Errorf("podman secrets %q, want %q", got, want)
		}
	})

	t.Run("Store without stead secrets", func(t *testing.T) {
		h := newHost(t, Settings{SecretFiles: []string{"app URL"}})
		h.putPodmanSecret("other", "theirs")
		h.addSecret("app", h.sshHostKey(), "URL=new\n")
		if code := h.run(secrets); code != 0 {
			t.Fatalf("secrets exits %d, want 0", code)
		}
		if got, want := h.podmanSecrets(), map[string]string{"other": "theirs", "stead-app_URL": "new"}; !maps.Equal(got, want) {
			t.Errorf("podman secrets %q, want %q", got, want)
		}
		for _, c := range h.podmanCalls() {
			if strings.HasPrefix(c, "secret rm") {
				t.Errorf("podman ran %q with no stead secret in the store", c)
			}
		}
	})

	t.Run("Host without secret files", func(t *testing.T) {
		h := newHost(t, Settings{})
		if code := h.run(secrets); code != 0 {
			t.Fatalf("secrets exits %d, want 0", code)
		}
		if got := h.podmanSecrets(); len(got) != 0 {
			t.Errorf("podman secrets %q, want none", got)
		}
	})

	for _, tc := range []struct{ name, pair string }{
		{"KEY missing at boot", "app URL"},
		{"Secret file missing at boot", "gone URL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHost(t, Settings{SecretFiles: []string{tc.pair}})
			h.addSecret("app", h.sshHostKey(), "TOKEN=x\nURL_2=y\n")
			if code := h.run(secrets); code == 0 {
				t.Error("secrets exits 0, want a failure")
			}
			if got := h.podmanSecrets(); len(got) != 0 {
				t.Errorf("podman secrets %q, want none", got)
			}
		})
	}

	t.Run("Host key is missing", func(t *testing.T) {
		h := newHost(t, Settings{})
		h.addSecret("app", h.sshHostKey(), "TOKEN=s3cret\n")
		if err := os.Remove(filepath.Join(h.root, hostKey)); err != nil {
			t.Fatal(err)
		}
		cmd := h.command(secrets)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		select {
		case err := <-done:
			if exitCode(t, err) == 0 {
				t.Error("secrets exits 0, want a failure")
			}
		case <-time.After(2 * time.Second):
			t.Error("secrets still runs after 2 s, want a failure at once")
			_ = cmd.Process.Kill()
			<-done //nolint:errcheck // reaps the killed process; its exit status is moot
		}
		if exists(filepath.Join(h.root, "run/stead/secrets/app.env")) {
			t.Error("app.env exists with no host key")
		}
	})

	t.Run("Podman fault keeps the registry login", func(t *testing.T) {
		h := newHost(t, Settings{Registry: "registry.example.com", SecretFiles: []string{"app URL"}})
		writeFile(t, filepath.Join(h.tmp, "bin/podman"), "#!/bin/sh\nexit 125\n", 0o755)
		key := h.sshHostKey()
		h.addSecret("registry", key, "REGISTRY_USER=bot\nREGISTRY_TOKEN=t\n")
		h.addSecret("app", key, "URL=new\n")
		if code := h.run(secrets); code == 0 {
			t.Error("secrets exits 0, want a failure")
		}
		if !exists(filepath.Join(h.root, "run/ostree/auth.json")) {
			t.Error("auth.json is missing after a podman fault")
		}
	})

	t.Run("Registry with a port", func(t *testing.T) {
		h := newHost(t, Settings{Registry: "registry.example.com:5000"})
		pwned := filepath.Join(h.tmp, "pwned")
		token := "a b$(touch " + pwned + ")"
		h.addSecret("registry", h.sshHostKey(), "REGISTRY_USER=bot\nREGISTRY_TOKEN="+token+"\n")
		if code := h.run(secrets); code != 0 {
			t.Fatalf("secrets exits %d, want 0", code)
		}
		authFile := filepath.Join(h.root, "run/ostree/auth.json")
		var got struct {
			Auths map[string]struct{ Auth string }
		}
		if err := json.Unmarshal([]byte(readFile(t, authFile)), &got); err != nil {
			t.Fatal(err)
		}
		want := base64.StdEncoding.EncodeToString([]byte("bot:" + token))
		if len(got.Auths) != 1 || got.Auths["registry.example.com:5000"].Auth != want {
			t.Errorf("auth.json holds %+v, want only registry.example.com:5000 with %s", got.Auths, want)
		}
		if m := perm(t, authFile); m != 0o600 {
			t.Errorf("auth.json has mode %o, want 600", m)
		}
		if exists(pwned) {
			t.Error("the token ran as shell")
		}
	})
}

func TestWrite(t *testing.T) {
	t.Run("Build under umask 077", func(t *testing.T) {
		old := syscall.Umask(0o077)
		t.Cleanup(func() { syscall.Umask(old) })
		dir := filepath.Join(t.TempDir(), "context")
		_, _, err := Write(dir, Settings{Update: "Sun 04:00", Registry: "registry.example.com"})
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]os.FileMode{
			"etc/subgid": 0o644,
			"etc/subuid": 0o644,
			"usr/lib/greenboot/red.d/40-stead-boot-counter.sh":                         0o755,
			"usr/lib/greenboot/red.d/50-stead-bad-digest.sh":                           0o755,
			"usr/lib/greenboot/red.d/60-stead-alert.sh":                                0o755,
			"usr/lib/stead/registry":                                                   0o644,
			"usr/lib/stead/secret-files":                                               0o644,
			"usr/lib/systemd/journald.conf.d/50-stead.conf":                            0o644,
			systemUnits + "greenboot-healthcheck.service.d/50-stead-boot-counter.conf": 0o644,
			systemUnits + "greenboot-set-rollback-trigger.service.d/50-shutdown.conf":  0o644,
			systemUnits + "podman.service.d/50-bootc-store.conf":                       0o644,
			systemUnits + "stead-alert@.service":                                       0o644,
			systemUnits + "stead-secrets.service":                                      0o644,
			systemUnits + "stead-update.service":                                       0o644,
			systemUnits + "stead-update.timer":                                         0o644,
			"usr/lib/tmpfiles.d/stead.conf":                                            0o644,
			"usr/libexec/stead/alert":                                                  0o755,
			"usr/libexec/stead/clear-boot-counter":                                     0o755,
			"usr/libexec/stead/secrets":                                                0o755,
			"usr/libexec/stead/settled":                                                0o755,
			"usr/libexec/stead/unit-failed":                                            0o755,
			"usr/libexec/stead/update":                                                 0o755,
		}
		got := map[string]os.FileMode{}
		err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(dir, p)
			switch m := perm(t, p); {
			case !d.IsDir():
				got[rel] = m
			case m != 0o755:
				t.Errorf("folder %s has mode %o, want 755", rel, m)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if !maps.Equal(got, want) {
			t.Errorf("files and modes:\n got %v\nwant %v", got, want)
		}
	})

	t.Run("Secrets unit runs at every boot", func(t *testing.T) {
		dir := t.TempDir()
		if _, _, err := Write(dir, Settings{Registry: "registry.example.com"}); err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(readFile(t, filepath.Join(dir, systemUnits+"stead-secrets.service")), "\n") {
			if strings.HasPrefix(line, "Condition") {
				t.Errorf("stead-secrets.service has %q", line)
			}
		}
	})

	timer := systemUnits + "stead-update.timer"
	dropIns := systemUnits + "stead-update.service.d"
	stock := []Unit{{"bootc-fetch-apply-updates.timer", false, "stead-update replaces it"}}

	t.Run("Image without an update time", func(t *testing.T) {
		dir := t.TempDir()
		units, _, err := Write(dir, Settings{Registry: "registry.example.com"})
		if err != nil {
			t.Fatal(err)
		}
		want := []Unit{
			{"stead-update.timer", false, "no update time in image.yml"},
			{"stead-secrets.service", true, "runs at every boot"},
		}
		if !slices.Equal(units, want) {
			t.Errorf("units %+v, want %+v", units, want)
		}
		for _, rel := range []string{timer, dropIns} {
			if exists(filepath.Join(dir, rel)) {
				t.Errorf("%s exists", rel)
			}
		}
	})

	t.Run("Image with an update time", func(t *testing.T) {
		dir := t.TempDir()
		units, _, err := Write(dir, Settings{Update: "Sun 04:00", Registry: "registry.example.com"})
		if err != nil {
			t.Fatal(err)
		}
		if len(units) == 0 || units[0].Name != "stead-update.timer" || !units[0].On {
			t.Errorf("units %+v, want stead-update.timer on", units)
		}
		for _, line := range []string{"OnCalendar=Sun 04:00", "Persistent=true", "WantedBy=timers.target"} {
			if !slices.Contains(strings.Split(readFile(t, filepath.Join(dir, timer)), "\n"), line) {
				t.Errorf("%s has no line %q", timer, line)
			}
		}
		if exists(filepath.Join(dir, dropIns)) {
			t.Errorf("%s exists", dropIns)
		}
	})

	t.Run("Stock update timer is disabled", func(t *testing.T) {
		for _, update := range []string{"", "Sun 04:00"} {
			_, disable, err := Write(t.TempDir(), Settings{Update: update, Registry: "registry.example.com"})
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(disable, stock) {
				t.Errorf("with update time %q the units to disable are %+v, want %+v", update, disable, stock)
			}
		}
	})
}

func dropInLines(t *testing.T, name string) []string {
	t.Helper()
	dir := t.TempDir()
	if _, _, err := Write(dir, Settings{}); err != nil {
		t.Fatal(err)
	}
	var got []string
	section := ""
	for _, line := range strings.Split(readFile(t, filepath.Join(dir, systemUnits+name)), "\n") {
		switch {
		case line == "" || strings.HasPrefix(line, "#"):
		case strings.HasPrefix(line, "["):
			section = line
		default:
			got = append(got, section+line)
		}
	}
	return got
}

func TestShutdownDropIn(t *testing.T) {
	got := dropInLines(t, "greenboot-set-rollback-trigger.service.d/50-shutdown.conf")
	if want := []string{"[Unit]Conflicts=final.target", "[Unit]Before=final.target"}; !slices.Equal(got, want) {
		t.Errorf("drop-in holds %q, want %q", got, want)
	}
}

func TestSubordinateIDs(t *testing.T) {
	t.Run("Apps get subordinate IDs", func(t *testing.T) {
		dir := t.TempDir()
		if _, _, err := Write(dir, Settings{}); err != nil {
			t.Fatal(err)
		}
		for _, rel := range []string{"etc/subuid", "etc/subgid"} {
			if got, want := readFile(t, filepath.Join(dir, rel)), "containers:2147483647:2147483648\n"; got != want {
				t.Errorf("%s holds %q, want %q", rel, got, want)
			}
		}
	})
}

func TestHostKeyLabel(t *testing.T) {
	t.Run("Host key is relabelled at boot", func(t *testing.T) {
		dir := t.TempDir()
		if _, _, err := Write(dir, Settings{}); err != nil {
			t.Fatal(err)
		}
		want := []string{"z", "/etc/ssh/ssh_host_ed25519_key", "0600", "root", "root", "-"}
		for _, line := range strings.Split(readFile(t, filepath.Join(dir, "usr/lib/tmpfiles.d/stead.conf")), "\n") {
			if slices.Equal(strings.Fields(line), want) {
				return
			}
		}
		t.Errorf("tmpfiles.d/stead.conf has no line %q", strings.Join(want, " "))
	})
}

func TestBadDigestList(t *testing.T) {
	t.Run("Bad-digest list is created at boot", func(t *testing.T) {
		dir := t.TempDir()
		if _, _, err := Write(dir, Settings{}); err != nil {
			t.Fatal(err)
		}
		want := []string{"f", "/" + badList, "0644", "root", "root", "-"}
		for _, line := range strings.Split(readFile(t, filepath.Join(dir, "usr/lib/tmpfiles.d/stead.conf")), "\n") {
			if slices.Equal(strings.Fields(line), want) {
				return
			}
		}
		t.Errorf("tmpfiles.d/stead.conf has no line %q", strings.Join(want, " "))
	})
}
