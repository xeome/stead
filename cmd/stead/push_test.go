package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const db1 = "registry.example.com/stead/db:db1"

// the digest the fake podman push writes for a tag.
func digestOf(tag string) string {
	sum := sha256.Sum256([]byte(tag + "\n"))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func pushSetup(t *testing.T, sub string, muts ...mutation) built {
	t.Helper()
	root := t.TempDir()
	b := built{dir: filepath.Join(root, sub), out: t.TempDir()}
	if err := os.CopyFS(b.dir, os.DirFS("../../testdata/repos/valid")); err != nil {
		t.Fatal(err)
	}
	for _, m := range muts {
		m(t, b.dir)
	}
	git(t, root, "init", "-q", "-b", "main")
	git(t, root, "add", "-A")
	git(t, root, "commit", "-q", "-m", "init")
	origin := filepath.Join(t.TempDir(), "origin.git")
	git(t, root, "clone", "-q", "--bare", root, origin)
	git(t, root, "remote", "add", "origin", origin)
	return b
}

func tagged(t *testing.T, b built, tag, revision, modified string) {
	t.Helper()
	var labels []string
	if modified != "" {
		labels = append(labels, `"stead.cli.modified":"`+modified+`"`)
	}
	if revision != "" {
		labels = append(labels, `"org.opencontainers.image.revision":"`+revision+`"`)
	}
	write(filepath.Join(b.out, "images", strings.NewReplacer("/", "_", ":", "_").Replace(tag)),
		`[{"Id":"id-`+tag+`","Labels":{`+strings.Join(labels, ",")+`}}]`)(t, "/")
}

func (b built) pushes() [][]string {
	var out [][]string
	for _, c := range b.podman {
		if c[0] == "push" {
			out = append(out, c)
		}
	}
	return out
}

func (b built) named(host string) bool {
	return slices.ContainsFunc(b.stderr, func(l string) bool { return strings.HasPrefix(l, "stead: "+host+": not pushed: ") })
}

func commitNext(t *testing.T, dir string, args ...string) string {
	t.Helper()
	git(t, dir, append([]string{"commit", "-q", "-m", "next"}, args...)...)
	return git(t, dir, "rev-parse", "HEAD")
}

func commitFile(t *testing.T, dir, path string) string {
	t.Helper()
	write(path, "changed\n")(t, dir)
	git(t, dir, "add", "--", path)
	return commitNext(t, dir)
}

func TestPush(t *testing.T) {
	t.Run("Image built from the tip is pushed", func(t *testing.T) {
		b := pushSetup(t, "", replace("stead.yml", "release_branch: main\n", ""))
		tagged(t, b, web1, git(t, b.dir, "rev-parse", "HEAD"), "false")
		r := runStead(t, devBin, b, []string{"push", "web", "web1"}, nil)
		if want := []string{"web1 " + digestOf(web1), ""}; r.code != 0 || !slices.Equal(r.stdout, want) {
			t.Fatalf("exit %d, stdout %q; want exit 0 and %q\n%s", r.code, r.stdout, want, strings.Join(r.stderr, "\n"))
		}
		p := r.pushes()
		if len(p) != 1 || len(p[0]) != 5 || p[0][1] != "--digestfile" || p[0][3] != "id-"+web1 || p[0][4] != web1 {
			t.Errorf("podman pushes %q, want one push --digestfile <file> id-%s %s", p, web1, web1)
		}
	})

	t.Run("Image built before the tip moved is refused", func(t *testing.T) {
		b := pushSetup(t, "")
		old := git(t, b.dir, "rev-parse", "HEAD")
		other := t.TempDir()
		git(t, other, "clone", "-q", git(t, b.dir, "remote", "get-url", "origin"), ".")
		commitFile(t, other, "notes.txt")
		git(t, other, "push", "-q", "origin", "main")
		tagged(t, b, web1, old, "false")
		r := runStead(t, devBin, b, []string{"push", "web", "web1"}, nil)
		if r.code != 1 || r.pushes() != nil || !slices.Contains(r.stderr, "stead: web1: not pushed: the stead folder differs from the tip of main") {
			t.Errorf("exit %d, podman pushes %q, stderr %q; want exit 1, no push and web1 refused because the stead folder differs from the tip of main", r.code, r.pushes(), r.stderr)
		}
	})

	t.Run("Image built before a change outside the stead folder is pushed", func(t *testing.T) {
		b := pushSetup(t, "deploy")
		old := git(t, b.dir, "rev-parse", "HEAD")
		other := t.TempDir()
		git(t, other, "clone", "-q", git(t, b.dir, "remote", "get-url", "origin"), ".")
		commitFile(t, other, "README.md")
		git(t, other, "push", "-q", "origin", "main")
		tagged(t, b, web1, old, "false")
		r := runStead(t, devBin, b, []string{"push", "web", "web1"}, nil)
		if want := []string{"web1 " + digestOf(web1), ""}; r.code != 0 || !slices.Equal(r.stdout, want) {
			t.Errorf("exit %d, stdout %q; want exit 0 and %q\n%s", r.code, r.stdout, want, strings.Join(r.stderr, "\n"))
		}
	})

	t.Run("label that starts with a dash", func(t *testing.T) {
		b := pushSetup(t, "")
		tagged(t, b, web1, "--output="+filepath.Join(b.out, "diff"), "false")
		r := runStead(t, devBin, b, []string{"push", "web", "web1"}, nil)
		if r.code != 1 || r.pushes() != nil || !r.named("web1") {
			t.Errorf("exit %d, podman pushes %q, stderr %q; want exit 1, no push and web1 named", r.code, r.pushes(), r.stderr)
		}
	})

	t.Run("label commit not in the repo", func(t *testing.T) {
		b := pushSetup(t, "")
		const gone = "0123456789abcdef0123456789abcdef01234567"
		tagged(t, b, web1, gone, "false")
		r := runStead(t, devBin, b, []string{"push", "web", "web1"}, nil)
		if want := "stead: web1: not pushed: the label commit " + gone + " is not in this repo; fetch it, or build again from the tip"; r.code != 1 || r.pushes() != nil || !slices.Contains(r.stderr, want) {
			t.Errorf("exit %d, podman pushes %q, stderr %q; want exit 1, no push and %q", r.code, r.pushes(), r.stderr, want)
		}
	})

	t.Run("Release branch other than the default", func(t *testing.T) {
		b := pushSetup(t, "", replace("stead.yml", "release_branch: main", "release_branch: rel"))
		main := git(t, b.dir, "rev-parse", "HEAD")
		git(t, b.dir, "checkout", "-q", "-b", "rel")
		rel := commitFile(t, b.dir, "notes.txt")
		git(t, b.dir, "push", "-q", "origin", "rel")
		tagged(t, b, web1, main, "false")
		tagged(t, b, db1, rel, "false")
		r := runStead(t, devBin, b, []string{"push"}, nil)
		if want := []string{"db1 " + digestOf(db1), ""}; r.code != 1 || !slices.Equal(r.stdout, want) || !r.named("web1") {
			t.Errorf("exit %d, stdout %q, stderr %q; want exit 1, stdout %q and web1 named", r.code, r.stdout, r.stderr, want)
		}
	})

	t.Run("Release tip of a release branch", func(t *testing.T) {
		b := pushSetup(t, "", replace("stead.yml", "release_branch: main", "release_branch: rel"))
		git(t, b.dir, "checkout", "-q", "-b", "rel")
		rel := commitFile(t, b.dir, "notes.txt")
		git(t, b.dir, "push", "-q", "origin", "rel")
		git(t, b.dir, "checkout", "-q", "main")
		r := runStead(t, devBin, b, []string{"release-tip"}, nil)
		if want := []string{rel, ""}; r.code != 0 || !slices.Equal(r.stdout, want) {
			t.Errorf("exit %d, stdout %q, stderr %q; want exit 0 and stdout %q", r.code, r.stdout, r.stderr, want)
		}
	})

	t.Run("Release branch from origin's HEAD", func(t *testing.T) {
		b := pushSetup(t, "", replace("stead.yml", "release_branch: main\n", ""))
		main := git(t, b.dir, "rev-parse", "HEAD")
		git(t, b.dir, "checkout", "-q", "-b", "rel")
		rel := commitFile(t, b.dir, "notes.txt")
		git(t, b.dir, "push", "-q", "origin", "rel")
		git(t, git(t, b.dir, "remote", "get-url", "origin"), "symbolic-ref", "HEAD", "refs/heads/rel")
		tagged(t, b, web1, main, "false")
		tagged(t, b, db1, rel, "false")
		r := runStead(t, devBin, b, []string{"push"}, nil)
		if want := []string{"db1 " + digestOf(db1), ""}; r.code != 1 || !slices.Equal(r.stdout, want) || !r.named("web1") {
			t.Errorf("exit %d, stdout %q, stderr %q; want exit 1, stdout %q and web1 named", r.code, r.stdout, r.stderr, want)
		}
	})

	t.Run("Origin names no default branch", func(t *testing.T) {
		b := pushSetup(t, "")
		git(t, git(t, b.dir, "remote", "get-url", "origin"), "symbolic-ref", "HEAD", "refs/heads/none")
		tagged(t, b, web1, git(t, b.dir, "rev-parse", "HEAD"), "false")
		r := runStead(t, devBin, b, []string{"push", "web", "web1"}, nil)
		said := slices.ContainsFunc(r.stderr, func(l string) bool { return strings.Contains(l, "origin's HEAD names no branch") })
		if r.code != 1 || r.pushes() != nil || !said {
			t.Errorf("exit %d, podman pushes %q, stderr %q; want exit 1, no push and a line saying origin's HEAD names no branch", r.code, r.pushes(), r.stderr)
		}
	})

	t.Run("Branch that names itself the release branch", func(t *testing.T) {
		b := pushSetup(t, "")
		git(t, b.dir, "checkout", "-q", "-b", "topic")
		replace("stead.yml", "release_branch: main", "release_branch: topic")(t, b.dir)
		tagged(t, b, web1, commitNext(t, b.dir, "-a"), "false")
		git(t, b.dir, "push", "-q", "origin", "topic")
		r := runStead(t, devBin, b, []string{"push", "web", "web1"}, nil)
		if r.code != 1 || r.pushes() != nil || !r.named("web1") {
			t.Errorf("exit %d, podman pushes %q, stderr %q; want exit 1, no push and web1 named", r.code, r.pushes(), r.stderr)
		}
	})

	t.Run("Tag named like the release branch", func(t *testing.T) {
		b := pushSetup(t, "", replace("stead.yml", "release_branch: main", "release_branch: rel"))
		main := git(t, b.dir, "rev-parse", "HEAD")
		git(t, b.dir, "checkout", "-q", "-b", "rel")
		rel := commitFile(t, b.dir, "notes.txt")
		git(t, b.dir, "push", "-q", "origin", "rel")
		git(t, b.dir, "push", "-q", "origin", main+":refs/tags/rel")
		tagged(t, b, db1, rel, "false")
		r := runStead(t, devBin, b, []string{"push", "db"}, nil)
		if want := []string{"db1 " + digestOf(db1), ""}; r.code != 0 || !slices.Equal(r.stdout, want) {
			t.Errorf("exit %d, stdout %q, stderr %q; want exit 0 and %q", r.code, r.stdout, r.stderr, want)
		}
	})

	t.Run("Tag named like the default branch", func(t *testing.T) {
		b := pushSetup(t, "")
		main := git(t, b.dir, "rev-parse", "HEAD")
		git(t, b.dir, "checkout", "-q", "-b", "topic")
		replace("stead.yml", "release_branch: main", "release_branch: topic")(t, b.dir)
		topic := commitNext(t, b.dir, "-a")
		git(t, b.dir, "push", "-q", "origin", "topic", "topic:refs/tags/main")
		tagged(t, b, web1, topic, "false")
		tagged(t, b, db1, main, "false")
		r := runStead(t, devBin, b, []string{"push"}, nil)
		if want := []string{"db1 " + digestOf(db1), ""}; r.code != 1 || !slices.Equal(r.stdout, want) || !r.named("web1") {
			t.Errorf("exit %d, stdout %q, stderr %q; want exit 1, stdout %q and web1 named", r.code, r.stdout, r.stderr, want)
		}
	})

	t.Run("Test host pushes from a branch commit", func(t *testing.T) {
		b := pushSetup(t, "")
		git(t, b.dir, "checkout", "-q", "-b", "topic")
		tagged(t, b, web1Test, commitFile(t, b.dir, "notes.txt"), "false")
		r := runStead(t, devBin, b, []string{"push", "web", "web1-test"}, nil)
		if want := []string{"web1-test " + digestOf(web1Test), ""}; r.code != 0 || !slices.Equal(r.stdout, want) {
			t.Errorf("exit %d, stdout %q; want exit 0 and %q\n%s", r.code, r.stdout, want, strings.Join(r.stderr, "\n"))
		}
	})

	t.Run("test_host set only on a branch", func(t *testing.T) {
		b := pushSetup(t, "")
		git(t, b.dir, "checkout", "-q", "-b", "topic")
		replace("hosts/web1/host.yml", "image: web\n", "image: web\ntest_host: true\n")(t, b.dir)
		tagged(t, b, web1, commitNext(t, b.dir, "-a"), "false")
		r := runStead(t, devBin, b, []string{"push", "web", "web1"}, nil)
		if r.code != 1 || r.pushes() != nil || !r.named("web1") {
			t.Errorf("exit %d, podman pushes %q, stderr %q; want exit 1, no push and web1 named", r.code, r.pushes(), r.stderr)
		}
	})

	t.Run("stead repo in a folder of the git repo", func(t *testing.T) {
		b := pushSetup(t, "deploy")
		git(t, b.dir, "checkout", "-q", "-b", "topic")
		tagged(t, b, web1Test, commitFile(t, b.dir, "notes.txt"), "false")
		r := runStead(t, devBin, b, []string{"push", "web", "web1-test"}, nil)
		if want := []string{"web1-test " + digestOf(web1Test), ""}; r.code != 0 || !slices.Equal(r.stdout, want) {
			t.Errorf("exit %d, stdout %q; want exit 0 and %q\n%s", r.code, r.stdout, want, strings.Join(r.stderr, "\n"))
		}
	})

	t.Run("Test host image with no revision label", func(t *testing.T) {
		b := pushSetup(t, "")
		tagged(t, b, web1Test, "", "false")
		r := runStead(t, devBin, b, []string{"push", "web", "web1-test"}, nil)
		if r.code != 1 || r.pushes() != nil || !r.named("web1-test") {
			t.Errorf("exit %d, podman pushes %q, stderr %q; want exit 1, no push and web1-test named", r.code, r.pushes(), r.stderr)
		}
	})

	t.Run("CLI built from a changed checkout", func(t *testing.T) {
		b := pushSetup(t, "")
		tip := git(t, b.dir, "rev-parse", "HEAD")
		tagged(t, b, web1, tip, "true")
		tagged(t, b, web1Test, tip, "true")
		r := runStead(t, devBin, b, []string{"push", "web"}, nil)
		both := slices.ContainsFunc(r.stderr, func(l string) bool {
			return strings.HasPrefix(l, "stead: web1: not pushed: ") && strings.Contains(l, "uncommitted") && strings.Contains(l, "untracked")
		})
		if want := []string{"web1-test " + digestOf(web1Test), ""}; r.code != 1 || !slices.Equal(r.stdout, want) || !both {
			t.Errorf("exit %d, stdout %q, stderr %q; want exit 1, stdout %q and web1 refused for uncommitted changes or untracked files", r.code, r.stdout, r.stderr, want)
		}
	})

	t.Run("Image without the stead.cli.modified label", func(t *testing.T) {
		b := pushSetup(t, "")
		tagged(t, b, web1, git(t, b.dir, "rev-parse", "HEAD"), "")
		r := runStead(t, devBin, b, []string{"push", "web", "web1"}, nil)
		if r.code != 1 || r.pushes() != nil || !r.named("web1") {
			t.Errorf("exit %d, podman pushes %q, stderr %q; want exit 1, no push and web1 named", r.code, r.pushes(), r.stderr)
		}
	})

	t.Run("Image with no hosts", func(t *testing.T) {
		b := pushSetup(t, "", remove("hosts/db1"))
		r := runStead(t, devBin, b, []string{"push", "db"}, nil)
		said := slices.ContainsFunc(r.stderr, func(l string) bool { return strings.Contains(l, "no hosts") })
		if r.code != 1 || !said {
			t.Errorf("exit %d, stderr %q; want exit 1 and a line saying db has no hosts", r.code, r.stderr)
		}
	})

	t.Run("Host with no image", func(t *testing.T) {
		b := pushSetup(t, "")
		tagged(t, b, web1Test, git(t, b.dir, "rev-parse", "HEAD"), "false")
		r := runStead(t, devBin, b, []string{"push", "web"}, nil)
		if want := []string{"web1-test " + digestOf(web1Test), ""}; r.code != 1 || !slices.Equal(r.stdout, want) || !r.named("web1") {
			t.Errorf("exit %d, stdout %q, stderr %q; want exit 1, stdout %q and web1 named", r.code, r.stdout, r.stderr, want)
		}
	})
}

const installPrivate = `db: stead-update.timer off: no update time in image.yml
db: stead-secrets.service on: runs at every boot
db: greenboot-healthcheck.service on: runs the boot checks
db: bootc-fetch-apply-updates.timer off: stead-update replaces it
db: localhost/stead/db:shared sha256:0000000000000000000000000000000000000000000000000000000000000001
db1: registry.example.com/stead/db:db1 sha256:0000000000000000000000000000000000000000000000000000000000000002
db1 sha256:679dd2598e38ade200b3e7714cc1da4cdccd98a273607dd744917a3a872ef034
Run these steps as root on the machine that becomes db1:
1. Log in to the registry. podman asks for the username and the password. bootc reads the login from this file for the app images:
    podman login --authfile /etc/ostree/auth.json registry.example.com
2. Install registry.example.com/stead/db:db1 over the running system. The install empties /boot and cannot be retried, and the new system has no other login than root's SSH keys. So it stops when /boot is an on-demand mount or a FAT partition, and unless this machine's SSH host key is ssh_host_key and /root/.ssh/authorized_keys holds a key without command=:
    if ! grep -qF 'ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIFwntfzq/fuebz6OYBwyjFlkfQV6xYyz6dd2Zpu4on0F' /etc/ssh/ssh_host_ed25519_key.pub; then
      echo "stopped: this machine's SSH host key is not ssh_host_key in hosts/db1/host.yml; run ssh-keyscan -t ed25519 <address> and put its key there, then run stead build and stead install again"; false
    elif grep -Eq ' /boot (autofs|vfat) ' /proc/self/mounts; then
      echo "stopped: /boot is an on-demand mount or a FAT partition, and the install can empty it and then fail. A FAT /boot cannot take this install. For any other, give /boot a line in /etc/fstab with neither x-systemd.automount nor noauto, reboot this machine, then run this step again"; false
    elif grep -Ev '^[[:space:]]*(#|$)' /root/.ssh/authorized_keys | grep -qv 'command='; then
      podman run --rm --authfile /etc/ostree/auth.json --privileged --network=host --pid=host --security-opt label=type:unconfined_t -v /dev:/dev -v /var/lib/containers:/var/lib/containers -v /:/target registry.example.com/stead/db:db1 bootc install to-existing-root --acknowledge-destructive --bound-images=pull --root-ssh-authorized-keys /target/root/.ssh/authorized_keys --target-imgref registry.example.com/stead/db:db1
    else
      echo "stopped: copy the keys of the user you log in as, then run this step again: install -D -m 600 ~<user>/.ssh/authorized_keys /root/.ssh/authorized_keys"; false
    fi
3. Copy this system's SSH host key into the new system, so that the host keeps the key that ssh_host_key holds:
    o=$(grep -l '[:/]registry\.example\.com/stead/db:db1$' /ostree/deploy/default/deploy/*.origin) && install -m 600 /etc/ssh/ssh_host_ed25519_key /etc/ssh/ssh_host_ed25519_key.pub "${o%.origin}/etc/ssh/"
4. Remove the registry login from the old system, then reboot:
    rm -f /etc/ostree/auth.json && reboot
5. After the reboot, log in as root@db1.example.com.
If bootloader-update.service failed, because the disk has an EFI partition the host does not boot from, mask it:
    systemctl mask bootloader-update.service
`

const installPublic = `open: stead-update.timer off: no update time in image.yml
open: stead-secrets.service on: runs at every boot
open: greenboot-healthcheck.service on: runs the boot checks
open: bootc-fetch-apply-updates.timer off: stead-update replaces it
open: localhost/stead/open:shared sha256:0000000000000000000000000000000000000000000000000000000000000001
open1: registry.example.com/stead/open:open1 sha256:0000000000000000000000000000000000000000000000000000000000000002
open1 sha256:5de67e39772246fb568414bb2bb110c8d750a92e5926d701353893401d5d1f09
Run these steps as root on the machine that becomes open1:
1. Install registry.example.com/stead/open:open1 over the running system. The install empties /boot and cannot be retried, and the new system has no other login than root's SSH keys. So it stops when /boot is an on-demand mount or a FAT partition, and unless /root/.ssh/authorized_keys holds a key without command=:
    if grep -Eq ' /boot (autofs|vfat) ' /proc/self/mounts; then
      echo "stopped: /boot is an on-demand mount or a FAT partition, and the install can empty it and then fail. A FAT /boot cannot take this install. For any other, give /boot a line in /etc/fstab with neither x-systemd.automount nor noauto, reboot this machine, then run this step again"; false
    elif grep -Ev '^[[:space:]]*(#|$)' /root/.ssh/authorized_keys | grep -qv 'command='; then
      podman run --rm --privileged --network=host --pid=host --security-opt label=type:unconfined_t -v /dev:/dev -v /var/lib/containers:/var/lib/containers -v /:/target registry.example.com/stead/open:open1 bootc install to-existing-root --acknowledge-destructive --bound-images=pull --root-ssh-authorized-keys /target/root/.ssh/authorized_keys --target-imgref registry.example.com/stead/open:open1
    else
      echo "stopped: copy the keys of the user you log in as, then run this step again: install -D -m 600 ~<user>/.ssh/authorized_keys /root/.ssh/authorized_keys"; false
    fi
2. Copy this system's SSH host key into the new system, so that the host keeps the key that ssh_host_key holds:
    o=$(grep -l '[:/]registry\.example\.com/stead/open:open1$' /ostree/deploy/default/deploy/*.origin) && install -m 600 /etc/ssh/ssh_host_ed25519_key /etc/ssh/ssh_host_ed25519_key.pub "${o%.origin}/etc/ssh/"
3. Reboot:
    reboot
4. After the reboot, log in as root@open1.example.com.
If bootloader-update.service failed, because the disk has an EFI partition the host does not boot from, mask it:
    systemctl mask bootloader-update.service
`

func runInstallStep(t *testing.T, stdout []string, hostKey, rootKey, mounts string) (string, error) {
	t.Helper()
	_, rest, _ := strings.Cut(strings.Join(stdout, "\n"), ". Install ")
	var step []string
	for _, l := range strings.Split(rest, "\n")[1:] {
		s, ok := strings.CutPrefix(l, "    ")
		if !ok {
			break
		}
		step = append(step, s)
	}
	s := strings.Join(step, "\n")
	// Otherwise the step would read the mounts of the machine that runs the test.
	if !strings.Contains(s, "/proc/self/mounts") {
		t.Errorf("the install step does not read /proc/self/mounts:\n%s", s)
	}
	m := t.TempDir()
	write("ssh_host_ed25519_key.pub", hostKey+" root@db1\n")(t, m)
	write("authorized_keys", rootKey+"\n")(t, m)
	write("mounts", mounts)(t, m)
	write("podman", "#!/bin/sh\necho podman ran\n")(t, m)
	if err := os.Chmod(filepath.Join(m, "podman"), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", "-c", strings.NewReplacer("/etc/ssh/ssh_host_ed25519_key.pub", m+"/ssh_host_ed25519_key.pub",
		" /root/.ssh/authorized_keys", " "+m+"/authorized_keys", "/proc/self/mounts", m+"/mounts").Replace(s))
	cmd.Env = append(os.Environ(), "PATH="+m+":"+os.Getenv("PATH"))
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestInstall(t *testing.T) {
	const db1Key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIFwntfzq/fuebz6OYBwyjFlkfQV6xYyz6dd2Zpu4on0F"
	const otherKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOF85hyu/XRV//HL7LRji1wEWTgC8uDU0xhYe7N7IjEX"
	const ext4Boot = "/dev/vda3 / ext4 rw,relatime 0 0\n" +
		"systemd-1 /proc/sys/fs/binfmt_misc autofs rw,relatime,fd=37 0 0\n" +
		"/dev/vda2 /boot ext4 rw,relatime 0 0\n" +
		"/dev/vda1 /boot/efi vfat rw,relatime 0 0\n"
	const fatBoot = "/dev/vda3 / ext4 rw,relatime 0 0\n/dev/vda1 /boot vfat rw,relatime 0 0\n"
	addOpen1 := func(t *testing.T, dir string) {
		write("images/open/image.yml", "address: registry.example.com/stead/open\nfedora: 44\npublic: true\n")(t, dir)
		write("hosts/open1/host.yml", "image: open\nhostname: open1.example.com\n")(t, dir)
	}
	release := replace("stead.yml", "version: 0.1.0", "version: 9.9.9")
	has := func(lines []string, s string) bool {
		return slices.ContainsFunc(lines, func(l string) bool { return strings.Contains(l, s) })
	}

	t.Run("Install builds only its host", func(t *testing.T) {
		b := pushSetup(t, "", release)
		r := runStead(t, relBin, b, []string{"install", "web1"}, nil)
		if want := []string{webShared, web1}; r.code != 0 || !slices.Equal(r.tags(), want) {
			t.Fatalf("exit %d, podman built %q; want exit 0 and %q\n%s", r.code, r.tags(), want, strings.Join(r.stderr, "\n"))
		}
		if want := []string{"rmi", "--ignore", web1, web1Test}; !slices.Equal(r.podman[0], want) {
			t.Errorf("podman ran %q first, want %q", r.podman[0], want)
		}
		if p := r.pushes(); len(p) != 1 || p[0][4] != web1 || !slices.Contains(r.stdout, "web1 "+digestOf(web1)) {
			t.Errorf("podman pushes %q, stdout %q; want one push of %s and its digest", p, r.stdout, web1)
		}
	})

	t.Run("Install steps for a private registry", func(t *testing.T) {
		b := pushSetup(t, "", release)
		r := runStead(t, relBin, b, []string{"install", "db1"}, nil)
		if r.code != 0 || !slices.Contains(r.stdout, "    podman login --authfile /etc/ostree/auth.json registry.example.com") ||
			!has(r.stdout, "podman run --rm --authfile /etc/ostree/auth.json --privileged --network=host") || !has(r.stdout, "--target-imgref "+db1) {
			t.Errorf("exit %d, stdout:\n%s\nwant exit 0, the podman login step and podman run with --authfile", r.code, strings.Join(r.stdout, "\n"))
		}
	})

	t.Run("Install steps for a public registry", func(t *testing.T) {
		b := pushSetup(t, "", release)
		r := runStead(t, relBin, b, []string{"install", "web1"}, nil)
		if r.code != 0 || has(r.stdout, "podman login") || has(r.stdout, "--authfile") || !has(r.stdout, "podman run --rm --privileged --network=host") {
			t.Errorf("exit %d, stdout:\n%s\nwant exit 0, podman run and no registry login", r.code, strings.Join(r.stdout, "\n"))
		}
	})

	t.Run("whole output", func(t *testing.T) {
		for host, want := range map[string]string{"db1": installPrivate, "open1": installPublic} {
			b := pushSetup(t, "", release, addOpen1)
			r := runStead(t, relBin, b, []string{"install", host}, nil)
			if got := strings.Join(r.stdout, "\n"); r.code != 0 || got != want {
				t.Errorf("exit %d, stdout:\n%s\nwant exit 0 and:\n%s", r.code, got, want)
			}
		}
	})

	t.Run("Install from a commit whose stead folder differs from the tip", func(t *testing.T) {
		b := pushSetup(t, "", release)
		write("README.md", "changed\n")(t, b.dir)
		commitNext(t, b.dir, "-a")
		r := runStead(t, relBin, b, []string{"install", "web1"}, nil)
		if r.code != 1 || r.podman != nil || has(r.stdout, "podman run") {
			t.Errorf("exit %d, podman ran %q, stdout:\n%s\nwant exit 1, no podman command and no steps", r.code, r.podman, strings.Join(r.stdout, "\n"))
		}
	})

	t.Run("Install with no registry login", func(t *testing.T) {
		b := pushSetup(t, "", release)
		r := runStead(t, relBin, b, []string{"install", "web1"}, []string{"NO_LOGIN=registry.example.com/stead/web"})
		want := []string{"stead: web1: not installed: podman has no login that registry.example.com accepts; run podman login registry.example.com", ""}
		if r.code != 1 || r.podman != nil || !slices.Equal(r.stdout, []string{""}) || !slices.Equal(r.stderr, want) {
			t.Errorf("exit %d, podman ran %q, stdout %q, stderr %q; want exit 1, no rmi or build, no stdout and stderr %q", r.code, r.podman, r.stdout, r.stderr, want)
		}
	})

	t.Run("Install with an identity token as the registry login", func(t *testing.T) {
		b := pushSetup(t, "", release)
		r := runStead(t, relBin, b, []string{"install", "web1"}, []string{"ID_TOKEN=registry.example.com/stead/web"})
		if want := []string{webShared, web1}; r.code != 0 || !slices.Equal(r.tags(), want) || has(r.stderr, "Identity token") {
			t.Errorf("exit %d, podman built %q, stderr %q; want exit 0, %q built and podman's login error hidden", r.code, r.tags(), r.stderr, want)
		}
		if p := r.pushes(); len(p) != 1 || p[0][4] != web1 || !has(r.stdout, "--target-imgref "+web1) {
			t.Errorf("podman pushes %q, stdout:\n%s\nwant one push of %s and the install steps", p, strings.Join(r.stdout, "\n"), web1)
		}
	})

	t.Run("Install a test host from a branch commit", func(t *testing.T) {
		b := pushSetup(t, "", release)
		git(t, b.dir, "checkout", "-q", "-b", "topic")
		commitFile(t, b.dir, "notes.txt")
		r := runStead(t, relBin, b, []string{"install", "web1-test"}, nil)
		if r.code != 0 || !has(r.stdout, "--target-imgref "+web1Test) {
			t.Errorf("exit %d, stdout:\n%s\nwant exit 0 and the install steps\n%s", r.code, strings.Join(r.stdout, "\n"), strings.Join(r.stderr, "\n"))
		}
	})

	// podman version and podman login are not in the log, so they fail instead.
	noPrograms := []string{"PODMAN_VERSION=1.0.0", "NO_LOGIN=registry.example.com/stead/db", "SKOPEO_FAIL=1"}

	t.Run("Install an image that is already pushed", func(t *testing.T) {
		b := pushSetup(t, "", release)
		r := runStead(t, relBin, b, []string{"install", "--skip-push", "db1"}, noPrograms)
		_, want, _ := strings.Cut(installPrivate, "db1 "+digestOf(db1)+"\n")
		if got := strings.Join(r.stdout, "\n"); r.code != 0 || r.podman != nil || got != want {
			t.Errorf("exit %d, podman ran %q, stdout:\n%s\nwant exit 0, no podman command and:\n%s\n%s", r.code, r.podman, got, want, strings.Join(r.stderr, "\n"))
		}
	})

	t.Run("Skip the push with uncommitted changes", func(t *testing.T) {
		for _, host := range []string{"web1", "web1-test"} {
			for _, file := range []string{"README.md", "notes.txt"} {
				b := pushSetup(t, "", release)
				write(file, "changed\n")(t, b.dir)
				r := runStead(t, relBin, b, []string{"install", "--skip-push", host}, nil)
				want := []string{"stead: " + host + ": not installed: the stead folder has uncommitted changes or untracked files", ""}
				if r.code != 1 || r.podman != nil || !slices.Equal(r.stdout, []string{""}) || !slices.Equal(r.stderr, want) {
					t.Errorf("%s with %s written: exit %d, podman ran %q, stdout %q, stderr %q; want exit 1, no podman command, no stdout and stderr %q", host, file, r.code, r.podman, r.stdout, r.stderr, want)
				}
			}
		}
	})

	t.Run("skip the push with a change outside the stead folder", func(t *testing.T) {
		b := pushSetup(t, "infra", release)
		write("../notes.txt", "changed\n")(t, b.dir)
		r := runStead(t, relBin, b, []string{"install", "--skip-push", "web1"}, nil)
		if r.code != 0 || r.podman != nil || !has(r.stdout, "--target-imgref "+web1) {
			t.Errorf("exit %d, podman ran %q, stdout %q, stderr %q; want exit 0, no podman command and the install steps", r.code, r.podman, r.stdout, r.stderr)
		}
	})

	t.Run("skip the push when git status fails", func(t *testing.T) {
		b := pushSetup(t, "", release)
		git(t, b.dir, "config", "status.showUntrackedFiles", "nope")
		r := runStead(t, relBin, b, []string{"install", "--skip-push", "web1"}, nil)
		if r.code != 1 || r.podman != nil || !slices.Equal(r.stdout, []string{""}) || !has(r.stderr, "stead: git status: exit status 128") {
			t.Errorf("exit %d, podman ran %q, stdout %q, stderr %q; want exit 1, no podman command, no stdout and the git status error", r.code, r.podman, r.stdout, r.stderr)
		}
	})

	t.Run("skip the push on a branch commit", func(t *testing.T) {
		b := pushSetup(t, "", release)
		git(t, b.dir, "checkout", "-q", "-b", "topic")
		commitFile(t, b.dir, "notes.txt")
		r := runStead(t, relBin, b, []string{"install", "--skip-push", "web1"}, nil)
		want := []string{"stead: web1: not installed: the stead folder differs from the tip of main", ""}
		if r.code != 1 || r.podman != nil || !slices.Equal(r.stdout, []string{""}) || !slices.Equal(r.stderr, want) {
			t.Errorf("web1: exit %d, podman ran %q, stdout %q, stderr %q; want exit 1, no podman command, no stdout and stderr %q", r.code, r.podman, r.stdout, r.stderr, want)
		}
		r = runStead(t, relBin, b, []string{"install", "--skip-push", "web1-test"}, nil)
		if r.code != 0 || r.podman != nil || !has(r.stdout, "--target-imgref "+web1Test) {
			t.Errorf("web1-test: exit %d, podman ran %q, stdout %q, stderr %q; want exit 0, no podman command and the install steps", r.code, r.podman, r.stdout, r.stderr)
		}
	})

	t.Run("skip the push of an unknown host", func(t *testing.T) {
		b := pushSetup(t, "", release)
		r := runStead(t, relBin, b, []string{"install", "--skip-push", "nope"}, nil)
		if want := []string{"stead: no host named nope", ""}; r.code != 1 || r.podman != nil || !slices.Equal(r.stdout, []string{""}) || !slices.Equal(r.stderr, want) {
			t.Errorf("exit %d, podman ran %q, stdout %q, stderr %q; want exit 1, no podman command, no stdout and stderr %q", r.code, r.podman, r.stdout, r.stderr, want)
		}
	})

	t.Run("Install on a machine with another SSH host key", func(t *testing.T) {
		b := pushSetup(t, "", release, replace("hosts/db1/host.yml", db1Key, db1Key+" root@db1"))
		r := runStead(t, relBin, b, []string{"install", "db1"}, nil)
		if out, err := runInstallStep(t, r.stdout, db1Key, otherKey, ext4Boot); r.code != 0 || err != nil || out != "podman ran\n" {
			t.Errorf("exit %d; the step on the machine whose key is ssh_host_key: %v, output %q; want podman run\n%s", r.code, err, out, strings.Join(r.stdout, "\n"))
		}
		want := "stopped: this machine's SSH host key is not ssh_host_key in hosts/db1/host.yml; run ssh-keyscan -t ed25519 <address> and put its key there, then run stead build and stead install again\n"
		// The FAT /boot shows that the key is checked first.
		if out, err := runInstallStep(t, r.stdout, otherKey, otherKey, fatBoot); err == nil || out != want {
			t.Errorf("the step on a machine with another key: %v, output %q; want a failure and %q", err, out, want)
		}
	})

	t.Run("Install on a machine with an on-demand or FAT /boot", func(t *testing.T) {
		const onDemandBoot = "/dev/vda3 / ext4 rw,relatime 0 0\n" +
			"systemd-1 /boot autofs rw,relatime,fd=45 0 0\n" +
			"/dev/vda2 /boot ext4 rw,relatime 0 0\n"
		const want = "stopped: /boot is an on-demand mount or a FAT partition, and the install can empty it and then fail. A FAT /boot cannot take this install. For any other, give /boot a line in /etc/fstab with neither x-systemd.automount nor noauto, reboot this machine, then run this step again\n"
		b := pushSetup(t, "", release, addOpen1)
		for _, host := range []string{"db1", "open1"} {
			r := runStead(t, relBin, b, []string{"install", host}, nil)
			if out, err := runInstallStep(t, r.stdout, db1Key, otherKey, ext4Boot); r.code != 0 || err != nil || out != "podman ran\n" {
				t.Errorf("%s: exit %d; the step with ext4 on /boot: %v, output %q; want podman run", host, r.code, err, out)
			}
			for _, mounts := range []string{onDemandBoot, fatBoot} {
				// Without a key for root, the message shows that /boot is checked before root's keys.
				for _, rootKey := range []string{otherKey, ""} {
					if out, err := runInstallStep(t, r.stdout, db1Key, rootKey, mounts); err == nil || out != want {
						t.Errorf("%s: the step with root key %q and the mounts\n%s: %v, output %q; want a failure and %q", host, rootKey, mounts, err, out, want)
					}
				}
			}
		}
	})
}
