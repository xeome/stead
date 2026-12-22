package main

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const fakePodman = `#!/bin/sh
[ "$1" != version ] || { echo "${PODMAN_VERSION:-5.1.0-dev}"; exit 0; }
if [ "$1 $#" = "login 2" ]; then
	[ "$2" != "${ID_TOKEN:-}" ] || { echo "Error: currently logged in, auth file contains an Identity token" >&2; exit 125; }
	echo "Username: "
	[ "$2" = "${NO_LOGIN:-}" ] || exit 0
	echo "Error: EOF" >&2
	exit 125
fi
echo "$*" >>"$OUT/podman.log"
case $1 in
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

func runStead(t *testing.T, bin string, b built, args, env []string) built {
	t.Helper()
	fakes := t.TempDir()
	write(filepath.Join(fakes, "podman"), fakePodman)(t, "/")
	write(filepath.Join(fakes, "skopeo"), "#!/bin/sh\n[ -z \"${SKOPEO_FAIL:-}\" ] || { echo 'manifest unknown' >&2; exit 1; }\necho sha256:"+strings.Repeat("c", 64)+"\n")(t, "/")
	for _, f := range []string{"podman", "skopeo"} {
		if err := os.Chmod(filepath.Join(fakes, f), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = b.dir
	cmd.Env = append(append(append(os.Environ(), gitEnv...), "PATH="+fakes+":"+os.Getenv("PATH"), "OUT="+b.out), env...)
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
