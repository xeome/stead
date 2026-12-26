package main

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

const stopHere = `case "${0##*/} $* " in *"${STOP_AT:-no such command}"*)
	was=$(ls -R "$TMPDIR") i=0
	trap 'trap "" INT TERM; eval "$STOP"; sleep 0.5; kill -0 $PPID && [ -n "$was" ] && [ "$(ls -R "$TMPDIR")" = "$was" ] && touch "$OUT/stopped"; exit 143' INT TERM
	eval "$STOP"
	while [ $i -lt 100 ]; do i=$((i + 1)); sleep 0.1; done ;;
esac
`

const fakePodman = `#!/bin/sh
[ "$1" != version ] || { echo "${PODMAN_VERSION:-5.1.0-dev}"; exit 0; }
if [ "$1 $#" = "login 2" ]; then
	eval "${AT_LOGIN:-}"
	[ "$2" != "${ID_TOKEN:-}" ] || { echo "Error: currently logged in, auth file contains an Identity token" >&2; exit 125; }
	echo "Username: "
	[ "$2" = "${NO_LOGIN:-}" ] || exit 0
	echo "Error: EOF" >&2
	exit 125
fi
echo "$*" >>"$OUT/podman.log"
` + stopHere + `case $1 in
image) cat "$OUT/images/$(echo "$3" | tr /: __)" 2>/dev/null || { echo "Error: $3: image not known" >&2; exit 125; }; exit 0 ;;
push) echo "sha256:$(echo "$5" | sha256sum | cut -c1-64)" >"$3"; exit 0 ;;
run) cat "$OUT/run" 2>/dev/null; exit 0 ;;
esac
[ "$1" = build ] || exit 0
[ -z "${AFTER:-}" ] || sh -c "$AFTER"
for a in "$@"; do
	case $a in
	--tag=*) tag=${a#--tag=} ;;
	--iidfile=*) iid=${a#--iidfile=} ;;
	esac
	ctx=$a
done
mkdir -p "$OUT/ctx"
cp -r "$ctx" "$OUT/ctx/$(echo "$tag" | tr /: __)"
case $tag in *"${FAIL:-no such tag}") exit 1 ;; esac
printf 'sha256:%064d\n' "$(ls "$OUT/ctx" | wc -l)" >"$iid"
case $tag in *:shared) exit 0 ;; esac
rev=$(sed -n 's/^LABEL org.opencontainers.image.revision="\(.*\)"$/\1/p' "$ctx/Containerfile")
mod=$(sed -n 's/.*stead.cli.modified="\(.*\)"$/\1/p' "$ctx/Containerfile")
mkdir -p "$OUT/images"
printf '[{"Id":"%s","Labels":{"org.opencontainers.image.revision":"%s","stead.cli.modified":"%s"}}]\n' "$(cat "$iid")" "$rev" "$mod" >"$OUT/images/$(echo "$tag" | tr /: __)"
`

const (
	webShared = "localhost/stead/web:shared"
	web1      = "registry.example.com/stead/web:web1"
	web1Test  = "registry.example.com/stead/web:web1-test"
	firstID   = "sha256:0000000000000000000000000000000000000000000000000000000000000001"
)

var gitEnv = []string{"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
	"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com"}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), gitEnv...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %q: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func committed(t *testing.T, dir string) {
	git(t, dir, "init", "-q")
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", "init")
}

type built struct {
	stdout, stderr []string
	code           int
	podman         [][]string
	dir, out       string
}

func (b built) file(t *testing.T, tag string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(b.context(tag), "Containerfile"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(string(data), "\n")
}

func (b built) context(tag string) string {
	return filepath.Join(b.out, "ctx", strings.NewReplacer("/", "_", ":", "_").Replace(tag))
}

func (b built) tags() []string {
	var out []string
	for _, c := range b.podman {
		for _, a := range c {
			if tag, ok := strings.CutPrefix(a, "--tag="); ok && c[0] == "build" {
				out = append(out, tag)
			}
		}
	}
	return out
}

func tarNames(t *testing.T, p string) []string {
	t.Helper()
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []string
	for r := tar.NewReader(f); ; {
		h, err := r.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, h.Name)
	}
}

func runBuild(t *testing.T, bin string, args, env []string, muts ...mutation) built {
	t.Helper()
	b := built{dir: t.TempDir(), out: t.TempDir()}
	if err := os.CopyFS(b.dir, os.DirFS("../../testdata/repos/valid")); err != nil {
		t.Fatal(err)
	}
	for _, m := range muts {
		m(t, b.dir)
	}
	return runStead(t, bin, b, append([]string{"build"}, args...), env)
}

func steadCmd(t *testing.T, ctx context.Context, bin string, b built, args, env []string) *exec.Cmd {
	t.Helper()
	fakes := t.TempDir()
	write(filepath.Join(fakes, "podman"), fakePodman)(t, "/")
	write(filepath.Join(fakes, "skopeo"), "#!/bin/sh\n"+stopHere+"[ -z \"${SKOPEO_FAIL:-}\" ] || { echo 'manifest unknown' >&2; exit 1; }\necho sha256:"+strings.Repeat("c", 64)+"\n")(t, "/")
	for _, f := range []string{"podman", "skopeo"} {
		if err := os.Chmod(filepath.Join(fakes, f), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = b.dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Env = append(append(append(os.Environ(), gitEnv...), "PATH="+fakes+":"+os.Getenv("PATH"), "OUT="+b.out), env...)
	return cmd
}

func runStead(t *testing.T, bin string, b built, args, env []string) built {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := steadCmd(t, ctx, bin, b, args, env)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	var ee *exec.ExitError
	switch {
	case ctx.Err() != nil:
		t.Fatalf("stead %s hung: no exit within 30 s\n%s", strings.Join(args, " "), errb.String())
	case err == nil:
	case errors.As(err, &ee):
		b.code = ee.ExitCode()
	default:
		t.Fatal(err)
	}
	b.stdout, b.stderr = strings.Split(out.String(), "\n"), strings.Split(errb.String(), "\n")
	if log, err := os.ReadFile(filepath.Join(b.out, "podman.log")); err == nil {
		for _, l := range strings.Split(strings.TrimRight(string(log), "\n"), "\n") {
			b.podman = append(b.podman, strings.Fields(l))
		}
	}
	return b
}

func TestBuild(t *testing.T) {
	t.Run("Failing check stops the build", func(t *testing.T) {
		b := runBuild(t, devBin, nil, nil, remove("hosts/db1/secrets"), write("hosts/db1/host.yml", "image: db\n"))
		if want := []string{"hosts/db1/host.yml:1: hostname: required", ""}; b.code != 1 || !slices.Equal(b.stdout, want) || b.podman != nil {
			t.Errorf("exit %d, stdout %q, podman ran %q; want exit 1, stdout %q and no podman command", b.code, b.stdout, b.podman, want)
		}
	})

	t.Run("Build without an argument", func(t *testing.T) {
		b := runBuild(t, devBin, nil, nil)
		if b.code != 0 {
			t.Fatalf("exit %d\n%s", b.code, strings.Join(b.stderr, "\n"))
		}
		for _, tag := range []string{"localhost/stead/db:shared", webShared} {
			if !slices.Contains(b.tags(), tag) {
				t.Errorf("podman built %q, want %s among them", b.tags(), tag)
			}
		}
	})

	t.Run("one named image", func(t *testing.T) {
		b := runBuild(t, devBin, []string{"db"}, nil)
		if want := []string{"localhost/stead/db:shared", "registry.example.com/stead/db:db1"}; b.code != 0 || !slices.Equal(b.tags(), want) {
			t.Errorf("exit %d, podman built %q, want exit 0 and %q", b.code, b.tags(), want)
		}
	})

	t.Run("a name that is not an image", func(t *testing.T) {
		b := runBuild(t, devBin, []string{"db", "nope"}, nil)
		if b.code != 1 || b.podman != nil || !strings.Contains(strings.Join(b.stderr, "\n"), "nope") {
			t.Errorf("exit %d, podman ran %q, stderr %q; want exit 1, no podman command and nope on stderr", b.code, b.podman, b.stderr)
		}
	})

	t.Run("Host images on the shared image", func(t *testing.T) {
		b := runBuild(t, devBin, []string{"web"}, nil)
		if want := []string{webShared, web1, web1Test}; b.code != 0 || !slices.Equal(b.tags(), want) {
			t.Fatalf("exit %d, podman built %q, want exit 0 and %q\n%s", b.code, b.tags(), want, strings.Join(b.stderr, "\n"))
		}
		for _, c := range b.podman {
			pull := "--pull=never"
			if slices.Contains(c, "--tag="+webShared) {
				pull = "--pull=newer"
			}
			if c[0] == "build" && !slices.Contains(c, pull) {
				t.Errorf("podman %q, want %s", c, pull)
			}
			for _, a := range c {
				if strings.HasPrefix(a, "--platform") || strings.HasPrefix(a, "--arch") {
					t.Errorf("podman %q names a platform", c)
				}
			}
		}
		if got := b.file(t, webShared)[0]; got != "FROM quay.io/fedora/fedora-bootc:44" {
			t.Errorf("the shared image starts with %q, want FROM quay.io/fedora/fedora-bootc:44", got)
		}
		for _, tag := range []string{web1, web1Test} {
			if got := b.file(t, tag)[0]; got != "FROM "+firstID {
				t.Errorf("%s starts with %q, want FROM and the ID of the shared build, %s", tag, got, firstID)
			}
		}
		for _, want := range []string{"web: " + webShared + " " + firstID, "web1: " + web1 + " sha256:" + strings.Repeat("0", 63) + "2"} {
			if !slices.Contains(b.stdout, want) {
				t.Errorf("stdout has no line %q:\n%s", want, strings.Join(b.stdout, "\n"))
			}
		}
	})

	t.Run("Old host tags are deleted first", func(t *testing.T) {
		b := runBuild(t, devBin, []string{"web"}, nil)
		if want := []string{"rmi", "--ignore", web1, web1Test}; len(b.podman) == 0 || !slices.Equal(b.podman[0], want) {
			t.Errorf("podman ran %q, want %q first", b.podman, want)
		}
	})

	t.Run("Failed pin still deletes the host tags", func(t *testing.T) {
		b := runBuild(t, devBin, []string{"web"}, []string{"SKOPEO_FAIL=1"})
		if want := [][]string{{"rmi", "--ignore", web1, web1Test}}; b.code != 1 || len(b.podman) != 1 || !slices.Equal(b.podman[0], want[0]) {
			t.Errorf("exit %d, podman ran %q; want exit 1 and only %q", b.code, b.podman, want)
		}
	})

	t.Run("Image named twice builds once", func(t *testing.T) {
		b := runBuild(t, devBin, []string{"db", "db"}, nil)
		if want := []string{"localhost/stead/db:shared", "registry.example.com/stead/db:db1"}; b.code != 0 || !slices.Equal(b.tags(), want) {
			t.Errorf("exit %d, podman built %q, want exit 0 and %q", b.code, b.tags(), want)
		}
	})

	t.Run("a host whose files fail after the check", func(t *testing.T) {
		const secret = "hosts/web1/rootfs/usr/share/stead/secrets"
		b := runBuild(t, devBin, []string{"web"}, []string{"AFTER=mkdir -p " + secret + " && echo KEY=x >" + secret + "/site.env.sops"})
		if want := []string{webShared, web1Test}; b.code != 1 || !slices.Equal(b.tags(), want) {
			t.Errorf("exit %d, podman built %q, want exit 1 and %q", b.code, b.tags(), want)
		}
		if !slices.ContainsFunc(b.stderr, func(l string) bool { return strings.HasPrefix(l, "stead: host web1: ") }) {
			t.Errorf("stderr has no line for host web1:\n%s", strings.Join(b.stderr, "\n"))
		}
	})

	t.Run("One host fails", func(t *testing.T) {
		b := runBuild(t, devBin, []string{"web"}, []string{"FAIL=:web1"})
		if want := []string{webShared, web1, web1Test}; b.code != 1 || !slices.Equal(b.tags(), want) {
			t.Errorf("exit %d, podman built %q, want exit 1 and %q", b.code, b.tags(), want)
		}
		named := false
		for _, l := range b.stderr {
			named = named || strings.HasPrefix(l, "stead: host web1: ")
		}
		if !named {
			t.Errorf("stderr has no line for host web1:\n%s", strings.Join(b.stderr, "\n"))
		}
		for _, l := range b.stdout {
			if strings.HasPrefix(l, "web1: ") {
				t.Errorf("stdout reports an image for web1: %q", l)
			}
		}
	})

	t.Run("a shared image that fails", func(t *testing.T) {
		b := runBuild(t, devBin, nil, []string{"FAIL=db:shared"})
		if want := []string{"localhost/stead/db:shared", webShared, web1, web1Test}; b.code != 1 || !slices.Equal(b.tags(), want) {
			t.Errorf("exit %d, podman built %q, want exit 1 and %q", b.code, b.tags(), want)
		}
	})

	t.Run("skopeo is not installed", func(t *testing.T) {
		fakes := t.TempDir()
		write(filepath.Join(fakes, "podman"), fakePodman)(t, "/")
		if err := os.Chmod(filepath.Join(fakes, "podman"), 0o755); err != nil {
			t.Fatal(err)
		}
		b := runBuild(t, devBin, nil, []string{"PATH=" + fakes})
		n := 0
		for _, l := range b.stderr {
			if strings.Contains(l, "skopeo") {
				n++
			}
		}
		if b.code != 1 || n != 1 || b.podman != nil {
			t.Errorf("exit %d, %d stderr lines name skopeo, podman ran %q; want exit 1, one line and no podman command\n%s",
				b.code, n, b.podman, strings.Join(b.stderr, "\n"))
		}
	})

	t.Run("podman older than 5.1.0", func(t *testing.T) {
		b := runBuild(t, devBin, nil, []string{"PODMAN_VERSION=5.0.3"})
		want := "stead: podman 5.0.3 is too old; stead needs podman 5.1.0 or newer"
		if b.code != 1 || !slices.Contains(b.stderr, want) || b.podman != nil {
			t.Errorf("exit %d, podman ran %q; want exit 1, the stderr line %q and no other podman command\n%s",
				b.code, b.podman, want, strings.Join(b.stderr, "\n"))
		}
	})

	t.Run("tar fails to unpack the committed source", func(t *testing.T) {
		bin := t.TempDir() // replaces runStead's PATH, so it needs the fake podman too
		for f, s := range map[string]string{"tar": "#!/bin/sh\nexit 2\n", "podman": fakePodman} {
			write(filepath.Join(bin, f), s)(t, "/")
			if err := os.Chmod(filepath.Join(bin, f), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		// Past the 64 KiB pipe buffer, so git archive blocks on a full pipe unless tar's exit breaks it.
		big := write("big", strings.Repeat("x", 1<<20))
		b := runBuild(t, devBin, nil, []string{"PATH=" + bin + ":" + os.Getenv("PATH")}, big, committed)
		if b.code != 1 || !slices.ContainsFunc(b.stderr, func(l string) bool { return strings.HasPrefix(l, "stead: git archive HEAD: ") }) || b.podman != nil {
			t.Errorf("exit %d, podman ran %q; want exit 1, a stderr line \"stead: git archive HEAD: ...\" and no podman command\n%s",
				b.code, b.podman, strings.Join(b.stderr, "\n"))
		}
	})

	t.Run("Build of an image without an update time", func(t *testing.T) {
		b := runBuild(t, devBin, []string{"db"}, nil)
		for _, want := range []string{
			"db: stead-update.timer off: no update time in image.yml",
			"db: stead-secrets.service on: runs at every boot",
			"db: bootc-fetch-apply-updates.timer off: stead-update replaces it",
		} {
			if !slices.Contains(b.stdout, want) {
				t.Errorf("stdout has no line %q:\n%s", want, strings.Join(b.stdout, "\n"))
			}
		}
		if want := "systemctl enable stead-secrets.service greenboot-healthcheck.service"; !slices.Contains(b.file(t, "localhost/stead/db:shared"), want) {
			t.Errorf("the shared build has no line %q", want)
		}
	})

	t.Run("Plugin that no app turns on", func(t *testing.T) {
		b := runBuild(t, devBin, []string{"web"}, nil, bell, plugin("images/web/image.yml", "  bell: {}\n"))
		for _, want := range []string{"web: bell off: no app sets bell", "web: ntfy on: listed in image.yml"} {
			if !slices.Contains(b.stdout, want) {
				t.Errorf("stdout has no line %q:\n%s", want, strings.Join(b.stdout, "\n"))
			}
		}
	})

	const revision = "LABEL org.opencontainers.image.revision="
	labelled := func(lines []string) (found []string) {
		for _, l := range lines {
			if strings.HasPrefix(l, revision) {
				found = append(found, l)
			}
		}
		return found
	}

	t.Run("Clean tree builds from the commit", func(t *testing.T) {
		b := runBuild(t, devBin, []string{"web"}, nil,
			write(".gitignore", "local.conf\n"),
			write("images/web/rootfs/etc/local.conf", "ignored\n"),
			write("images/web/rootfs/etc/issue", "Web.\n"),
			committed)
		if b.code != 0 {
			t.Fatalf("exit %d\n%s", b.code, strings.Join(b.stderr, "\n"))
		}
		want := []string{revision + `"` + git(t, b.dir, "rev-parse", "HEAD") + `"`}
		for _, tag := range []string{webShared, web1} {
			if got := labelled(b.file(t, tag)); !slices.Equal(got, want) {
				t.Errorf("%s has the revision labels %q, want %q", tag, got, want)
			}
		}
		files := tarNames(t, filepath.Join(b.context(webShared), "level-1.tar"))
		if !slices.Contains(files, "etc/issue") || slices.Contains(files, "etc/local.conf") {
			t.Errorf("the image level holds %q, want etc/issue and no etc/local.conf, which git ignores", files)
		}
	})

	t.Run("Untracked file makes the build unlabelled", func(t *testing.T) {
		b := runBuild(t, devBin, []string{"web"}, nil, committed, write("images/web/rootfs/etc/issue", "Web.\n"))
		if b.code != 0 {
			t.Fatalf("exit %d\n%s", b.code, strings.Join(b.stderr, "\n"))
		}
		if got := labelled(append(b.file(t, webShared), b.file(t, web1)...)); got != nil {
			t.Errorf("the builds set the revision labels %q, want none", got)
		}
		if files := tarNames(t, filepath.Join(b.context(webShared), "level-1.tar")); !slices.Contains(files, "etc/issue") {
			t.Errorf("the image level holds %q, want the untracked etc/issue", files)
		}
		said := 0
		for _, l := range b.stderr {
			if strings.Contains(l, "no revision") && strings.Contains(l, "stead push") {
				said++
			}
		}
		if said != 1 {
			t.Errorf("%d stderr lines say that the images have no revision and stead push refuses them, want 1:\n%s", said, strings.Join(b.stderr, "\n"))
		}
	})

	t.Run("CLI built with a commit", func(t *testing.T) {
		b := runBuild(t, relBin, []string{"web"}, nil, replace("stead.yml", "version: 0.1.0", "version: 9.9.9"))
		if b.code != 0 {
			t.Fatalf("exit %d\n%s", b.code, strings.Join(b.stderr, "\n"))
		}
		for _, tag := range []string{webShared, web1} {
			if want := `LABEL stead.cli.revision="abc123" stead.cli.modified="false"`; !slices.Contains(b.file(t, tag), want) {
				t.Errorf("%s has no line %s", tag, want)
			}
		}
	})
}

func stopped(t *testing.T, bin string, b built, args []string, at, stop string) built {
	t.Helper()
	tmp := t.TempDir()
	r := runStead(t, bin, b, args, []string{"TMPDIR=" + tmp, "STOP_AT=" + at, "STOP=" + stop})
	if r.code != 1 {
		t.Errorf("exit %d, want 1\n%s", r.code, strings.Join(r.stderr, "\n"))
	}
	if _, err := os.Stat(filepath.Join(b.out, "stopped")); err != nil {
		t.Errorf("stead did not end %q, or did not wait for its end before it removed a folder", at)
	}
	left, err := os.ReadDir(tmp)
	if err != nil {
		t.Fatal(err)
	}
	if len(left) > 0 {
		t.Errorf("TMPDIR still holds %v", left)
	}
	return r
}

func TestBuildStops(t *testing.T) {
	const dbShared, db1 = "localhost/stead/db:shared", "registry.example.com/stead/db:db1"
	const term = "kill -TERM $PPID"
	setup := func(t *testing.T) built {
		b := built{dir: t.TempDir(), out: t.TempDir()}
		if err := os.CopyFS(b.dir, os.DirFS("../../testdata/repos/valid")); err != nil {
			t.Fatal(err)
		}
		committed(t, b.dir)
		return b
	}

	t.Run("Ctrl-C on a build whose output is piped", func(t *testing.T) {
		// The signal also ends cat, so stead writes to a closed pipe from then on.
		r := stopped(t, "bash", setup(t), []string{"-c", `trap : INT; "$0" build 2>&1 | cat; exit ${PIPESTATUS[0]}`, devBin},
			"--tag="+dbShared+" ", `kill -INT "-$(ps -o pgid= -p $PPID | tr -d ' ')"`)
		if want := []string{dbShared}; !slices.Equal(r.tags(), want) {
			t.Errorf("podman built %q, want only %q", r.tags(), want)
		}
	})

	t.Run("SIGTERM to stead alone", func(t *testing.T) {
		for _, tt := range []struct {
			at    string
			tags  []string
			later string
		}{
			{"skopeo inspect", nil, "cannot pin"},
			{"--tag=" + db1 + " ", []string{dbShared, db1}, "image web"},
			{"--tag=" + web1 + " ", []string{dbShared, db1, webShared, web1}, "host web1-test"},
		} {
			r := stopped(t, devBin, setup(t), []string{"build"}, tt.at, term)
			if !slices.Equal(r.tags(), tt.tags) {
				t.Errorf("%s: podman built %q, want only %q", tt.at, r.tags(), tt.tags)
			}
			if all := strings.Join(append(r.stdout, r.stderr...), "\n"); strings.Contains(all, tt.later) {
				t.Errorf("%s: stead went on to %s:\n%s", tt.at, tt.later, all)
			}
		}
	})

	t.Run("Install stopped while it builds", func(t *testing.T) {
		b := pushSetup(t, "", replace("stead.yml", "version: 0.1.0", "version: 9.9.9"))
		r := stopped(t, relBin, b, []string{"install", "web1"}, "--tag="+web1+" ", term)
		if want := []string{webShared, web1}; !slices.Equal(r.tags(), want) || r.pushes() != nil {
			t.Errorf("podman built %q and pushed %q, want only %q built", r.tags(), r.pushes(), want)
		}
	})
}

func TestStubbornPodman(t *testing.T) {
	b, tmp := built{dir: t.TempDir(), out: t.TempDir()}, t.TempDir()
	if err := os.CopyFS(b.dir, os.DirFS("../../testdata/repos/valid")); err != nil {
		t.Fatal(err)
	}
	r := runStead(t, devBin, b, []string{"build", "db"}, []string{"TMPDIR=" + tmp, "STOP_AT=db:shared ", "STOP=trap '' TERM; kill -TERM $PPID"})
	left, err := os.ReadDir(tmp)
	if err != nil {
		t.Fatal(err)
	}
	// The fake podman copies its context when it is left to run.
	if _, err := os.Stat(filepath.Join(b.out, "ctx")); err == nil || r.code != 1 || len(left) > 0 {
		t.Errorf("exit %d, podman ran on: %t, TMPDIR holds %v; want exit 1, podman killed and nothing in TMPDIR", r.code, err == nil, left)
	}
}

// A ^C, ^\ or ^Z at the terminal goes to one process group.
func TestProgramsShareSteadsGroup(t *testing.T) {
	b := runBuild(t, devBin, []string{"db"}, []string{"TMPDIR=" + t.TempDir(), "STOP_AT= ", `STOP=echo "${0##*/}" $(ps -o pgid= -p $$) $PPID >>"$OUT/groups"; i=100`})
	log, err := os.ReadFile(filepath.Join(b.out, "groups"))
	if err != nil {
		t.Fatal(err)
	}
	ran := map[string]bool{}
	for _, l := range strings.Split(strings.TrimSpace(string(log)), "\n") {
		f := strings.Fields(l)
		if ran[f[0]] = true; len(f) != 3 || f[1] != f[2] {
			t.Errorf("program, its process group and stead's: %q, want the same group", f)
		}
	}
	if b.code != 0 || !ran["podman"] || !ran["skopeo"] {
		t.Errorf("exit %d after %v, want exit 0 after podman and skopeo", b.code, ran)
	}
}

func TestProgramEndsBeforeSteadSeesTheSignal(t *testing.T) {
	const late = `(sleep 0.1; kill -INT $PPID) >/dev/null 2>&1 & exit 130`
	const killed = `(sleep 0.1; kill -INT $PPID) >/dev/null 2>&1 & echo "warning: x" >&2; kill -INT $$`
	git := t.TempDir()
	write("git", "#!/bin/sh\n"+killed+"\n")(t, git)
	if err := os.Chmod(filepath.Join(git, "git"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		args, env []string
		later     string
	}{
		{[]string{"build"}, []string{"PATH=" + git + ":" + os.Getenv("PATH")}, "git cannot read this folder"},
		{[]string{"build"}, []string{"STOP_AT=skopeo inspect", "STOP=" + late}, "cannot pin"},
		{[]string{"build"}, []string{"STOP_AT=db:shared ", "STOP=" + late}, "exit status 130"},
		{[]string{"install", "web1"}, []string{"AT_LOGIN=" + late}, "podman has no login"},
	} {
		b := pushSetup(t, "", replace("stead.yml", "version: 0.1.0", "version: 9.9.9"))
		r := runStead(t, relBin, b, tt.args, append(tt.env, "TMPDIR="+t.TempDir()))
		all := strings.Join(append(r.stdout, r.stderr...), "\n")
		// Before the build of an image, stead removes the tags of its hosts.
		next := slices.ContainsFunc(r.podman, func(c []string) bool { return slices.Contains(c, web1) })
		if r.code != 1 || next || strings.Contains(all, tt.later) {
			t.Errorf("exit %d, podman ran %q, want exit 1, nothing about image web and no %q:\n%s", r.code, r.podman, tt.later, all)
		}
	}
}

func TestUnreadOutput(t *testing.T) {
	const flood = 200000 // more than a pipe holds
	exists := func(p string) bool { _, err := os.Stat(p); return err == nil }
	start := func(t *testing.T) (b built, tmp string, cmd *exec.Cmd, read *os.File) {
		b, tmp = built{dir: t.TempDir(), out: t.TempDir()}, t.TempDir()
		if err := os.CopyFS(b.dir, os.DirFS("../../testdata/repos/valid")); err != nil {
			t.Fatal(err)
		}
		committed(t, b.dir)
		read, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cmd = steadCmd(t, ctx, devBin, b, []string{"build", "db"}, []string{"TMPDIR=" + tmp, fmt.Sprintf(`AFTER=touch "$OUT/flood"; head -c %d /dev/zero >&2`, flood)})
		t.Cleanup(func() { cancel(); read.Close() })
		cmd.Stdout, cmd.Stderr = w, w
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		w.Close()
		for i := 0; !exists(filepath.Join(b.out, "flood")); i++ {
			if i == 600 {
				t.Fatal("stead has not started podman build after a minute")
			}
			time.Sleep(100 * time.Millisecond)
		}
		time.Sleep(time.Second) // until the pipe is full
		return b, tmp, cmd, read
	}

	t.Run("a signal ends the build", func(t *testing.T) {
		b, tmp, cmd, _ := start(t)
		ended := make(chan struct{})
		go func() { _ = cmd.Wait(); close(ended) }()
		_ = cmd.Process.Signal(syscall.SIGTERM)
		time.Sleep(time.Second)
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-ended:
		case <-time.After(time.Minute):
			t.Fatal("stead still runs a minute after SIGTERM")
		}
		left, err := os.ReadDir(tmp)
		if err != nil {
			t.Fatal(err)
		}
		if code := cmd.ProcessState.ExitCode(); code != 1 || len(left) > 0 || exists(b.context("localhost/stead/db:shared")) {
			t.Errorf("exit %d, TMPDIR holds %v; want exit 1, nothing in TMPDIR and podman ended", code, left)
		}
	})

	t.Run("a slow reader gets it all", func(t *testing.T) {
		_, _, cmd, read := start(t)
		time.Sleep(2 * time.Second)
		out, err := io.ReadAll(read)
		if err != nil {
			t.Fatal(err)
		}
		err = cmd.Wait()
		last := "db1: registry.example.com/stead/db:db1 sha256:" + strings.Repeat("0", 63) + "2\n"
		if n := bytes.Count(out, []byte{0}); err != nil || n != 2*flood || !bytes.HasSuffix(out, []byte(last)) {
			t.Errorf("%v, %d bytes of podman's output, the end is %q; want exit 0, %d bytes and %q", err, n, out[max(0, len(out)-200):], 2*flood, last)
		}
	})
}

func TestBuildUnderNohup(t *testing.T) {
	b := built{dir: t.TempDir(), out: t.TempDir()}
	if err := os.CopyFS(b.dir, os.DirFS("../../testdata/repos/valid")); err != nil {
		t.Fatal(err)
	}
	r := runStead(t, "nohup", b, []string{devBin, "build", "db"}, []string{"STOP_AT=db:shared ", "STOP=kill -HUP $PPID; sleep 0.5; i=100"})
	if want := []string{"localhost/stead/db:shared", "registry.example.com/stead/db:db1"}; r.code != 0 || !slices.Equal(r.tags(), want) {
		t.Errorf("exit %d, podman built %q after a SIGHUP; want exit 0 and %q\n%s", r.code, r.tags(), want, strings.Join(r.stderr, "\n"))
	}
}

func TestGitRefusal(t *testing.T) {
	const line = "stead: git cannot read this folder: building the working tree, so the images carry no revision and stead push refuses them"
	says := func(t *testing.T, b built, git string) {
		t.Helper()
		first := slices.IndexFunc(b.stderr, func(l string) bool { return strings.Contains(l, git) })
		if first < 0 || !slices.Contains(b.stderr[first+1:], line) || strings.Contains(strings.Join(b.stderr, "\n"), "not a clean git tree") {
			t.Errorf("stderr is\n%s\nwant a line with %q, then %q, and nothing about a clean git tree", strings.Join(b.stderr, "\n"), git, line)
		}
	}
	builds := func(t *testing.T, b built) {
		t.Helper()
		if want := []string{webShared, web1, web1Test}; b.code != 0 || !slices.Equal(b.tags(), want) {
			t.Fatalf("exit %d, podman built %q; want exit 0 and %q", b.code, b.tags(), want)
		}
		if strings.Contains(strings.Join(b.file(t, web1), "\n"), "org.opencontainers.image.revision") {
			t.Error("the image of web1 has a revision label, want none")
		}
	}

	t.Run("Folder that Git refuses", func(t *testing.T) {
		b := runBuild(t, devBin, []string{"web"}, []string{"LC_ALL=C", "GIT_TEST_ASSUME_DIFFERENT_OWNER=1"}, committed)
		says(t, b, "dubious ownership")
		builds(t, b)
	})

	t.Run("a folder that is no git repo", func(t *testing.T) {
		b := runBuild(t, devBin, []string{"web"}, []string{"LC_ALL=C"})
		says(t, b, "not a git repository")
		builds(t, b)
		says(t, runBuild(t, devBin, nil, []string{"PATH=" + t.TempDir()}), `exec: "git": executable file not found`)
	})
}
