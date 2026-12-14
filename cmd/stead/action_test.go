package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const fakeGrype = `#!/bin/sh
echo "$1 $GRYPE_REGISTRY_AUTH_AUTHORITY $GRYPE_REGISTRY_AUTH_USERNAME $GRYPE_REGISTRY_AUTH_PASSWORD" >>"$OUT/grype.log"
case $1 in
*"$GRYPE_FAIL"*) echo "failed to fetch image" >&2; exit 1 ;;
*"$KEV"*) echo '{"matches":[{"vulnerability":{"id":"GHSA-jfh8-c2jp-5v3q","knownExploited":[{"cve":"CVE-2021-44228"}]},"artifact":{"name":"log4j-core","version":"2.14.1"}}]}' ;;
*"$KEV2"*) echo '{"matches":[{"vulnerability":{"id":"GHSA-jfh8-c2jp-5v3q","knownExploited":[{"cve":"CVE-2021-44228"},{"cve":"CVE-2021-45046"}]},"artifact":{"name":"log4j-core","version":"2.14.1"}}]}' ;;
*) echo '{"matches":[{"vulnerability":{"id":"CVE-2020-0001","knownExploited":null},"artifact":{"name":"zlib","version":"1.0"}},{"vulnerability":{"id":"CVE-2020-0002"},"artifact":{"name":"zlib","version":"1.0"}}]}' ;;
esac
`

var appImage = "registry.example.com/apps/site@sha256:" + strings.Repeat("a", 64)

func chmodX(t *testing.T, p string) {
	t.Helper()
	if err := os.Chmod(p, 0o755); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// pinned matches the repo's pin to the stead that action.sh builds, so stead check
// passes the pin and each case fails, if at all, for its own reason.
var pinned = replace("stead.yml", "version: 0.1.0", "version: "+strings.TrimSuffix(version, "-dev"))

func copyValid(t *testing.T, muts ...mutation) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS("../../testdata/repos/valid")); err != nil {
		t.Fatal(err)
	}
	for _, m := range append([]mutation{pinned}, muts...) {
		m(t, dir)
	}
	return dir
}

func runAction(t *testing.T, b built, env ...string) built {
	t.Helper()
	script, err := filepath.Abs("../../scripts/action.sh")
	if err != nil {
		t.Fatal(err)
	}
	grype := filepath.Join(t.TempDir(), "grype")
	write(grype, fakeGrype)(t, "/")
	chmodX(t, grype)
	write(filepath.Join(b.out, "run"), "[Container]\nImage="+appImage+"\n")(t, "/")
	return runStead(t, script, b, nil, append([]string{"RUNNER_TEMP=" + t.TempDir(), "GITHUB_EVENT_NAME=", "GITHUB_REF_NAME=", "STEAD_DEFAULT_BRANCH=", "STEAD_TEST=", "STEAD_USERNAME=u", "STEAD_PASSWORD=p",
		"STEAD_GRYPE=" + grype, "GRYPE_FAIL=no such image", "KEV=no such image", "KEV2=no such image"}, env...))
}

func (b built) lines(t *testing.T, name string) []string {
	t.Helper()
	data := strings.TrimRight(readFile(t, filepath.Join(b.out, name)), "\n")
	return strings.Split(data, "\n")
}

func TestAction(t *testing.T) {
	login := []string{"login", "--username", "u", "--password-stdin", "registry.example.com"}
	pushRepo := func(t *testing.T, muts ...mutation) built {
		return pushSetup(t, "", append([]mutation{pinned}, muts...)...)
	}

	t.Run("Push after a failed host build", func(t *testing.T) {
		b := runAction(t, pushRepo(t), "STEAD_SCAN=false", "FAIL=:web1")
		pushed := slices.Collect(func(yield func(string) bool) {
			for _, p := range b.pushes() {
				if !yield(p[len(p)-1]) {
					return
				}
			}
		})
		if b.code == 0 || !slices.Contains(pushed, web1Test) || slices.Contains(pushed, web1) {
			t.Errorf("exit %d, pushed %q; want a non-zero exit, %s pushed and %s not\n%s", b.code, pushed, web1Test, web1, strings.Join(b.stderr, "\n"))
		}
		if !slices.ContainsFunc(b.podman, func(c []string) bool { return slices.Equal(c, login) }) {
			t.Errorf("podman calls %q hold no %q", b.podman, login)
		}
	})

	t.Run("scan value other than true or false", func(t *testing.T) {
		b := runAction(t, pushRepo(t), "STEAD_SCAN=yes")
		if b.code == 0 || b.podman != nil {
			t.Errorf("exit %d, podman calls %q; want a non-zero exit and no podman call", b.code, b.podman)
		}
	})

	t.Run("failing check stops the build and the push", func(t *testing.T) {
		b := runAction(t, pushRepo(t, write("hosts/db1/host.yml", "image: db\n")), "STEAD_SCAN=false")
		if b.code == 0 || slices.ContainsFunc(b.podman, func(c []string) bool { return c[0] == "build" || c[0] == "push" }) {
			t.Errorf("exit %d, podman calls %q; want a non-zero exit and no build or push", b.code, b.podman)
		}
	})

	t.Run("failing check runs before the registry login", func(t *testing.T) {
		b := runAction(t, built{dir: copyValid(t,
			replace("images/db/image.yml", "address: registry.example.com/stead/db\n", ""),
			replace("images/web/image.yml", "address: registry.example.com/stead/web\n", "")), out: t.TempDir()}, "STEAD_SCAN=false")
		if b.code == 0 || b.podman != nil {
			t.Errorf("exit %d, podman calls %q; want a non-zero exit and no podman call", b.code, b.podman)
		}
	})

	scanned := []string{
		"registry:registry.example.com/stead/db:db1 registry.example.com u p",
		"registry:" + appImage + " registry.example.com u p",
		"registry:registry.example.com/stead/web:web1 registry.example.com u p",
		"registry:" + appImage + " registry.example.com u p",
	}

	t.Run("Scan fails on a known-exploited match", func(t *testing.T) {
		b := runAction(t, built{dir: copyValid(t), out: t.TempDir()}, "STEAD_SCAN=true", "KEV=stead/web:web1")
		head := slices.Index(b.stdout, "registry.example.com/stead/web:web1: known-exploited:")
		if b.code != 1 || head < 0 || head+1 >= len(b.stdout) || strings.TrimSpace(b.stdout[head+1]) != "CVE-2021-44228 log4j-core 2.14.1" {
			t.Errorf("exit %d, stdout %q; want exit 1 and the web1 known-exploited line followed by CVE-2021-44228 log4j-core 2.14.1", b.code, b.stdout)
		}
		if got := b.lines(t, "grype.log"); !slices.Equal(got, scanned) {
			t.Errorf("grype ran on %q; want %q", got, scanned)
		}
	})

	t.Run("Scan prints every CVE of a match's known-exploited records", func(t *testing.T) {
		b := runAction(t, built{dir: copyValid(t), out: t.TempDir()}, "STEAD_SCAN=true", "KEV2=stead/web:web1")
		head := slices.Index(b.stdout, "registry.example.com/stead/web:web1: known-exploited:")
		want := []string{"CVE-2021-44228 log4j-core 2.14.1", "CVE-2021-45046 log4j-core 2.14.1"}
		var got []string
		if head >= 0 {
			for _, l := range b.stdout[head+1 : min(head+3, len(b.stdout))] {
				got = append(got, strings.TrimSpace(l))
			}
		}
		if b.code != 1 || !slices.Equal(got, want) {
			t.Errorf("exit %d, stdout %q; want exit 1 and the web1 known-exploited line followed by %q", b.code, b.stdout, want)
		}
	})

	t.Run("scan without a known-exploited match", func(t *testing.T) {
		b := runAction(t, built{dir: copyValid(t), out: t.TempDir()}, "STEAD_SCAN=true")
		if b.code != 0 || !slices.Equal(b.lines(t, "grype.log"), scanned) {
			t.Errorf("exit %d, grype ran on %q; want exit 0 and %q\n%s", b.code, b.lines(t, "grype.log"), scanned, strings.Join(b.stderr, "\n"))
		}
		if !slices.ContainsFunc(b.podman, func(c []string) bool { return slices.Equal(c, login) }) {
			t.Errorf("podman calls %q hold no %q", b.podman, login)
		}
	})

	t.Run("scan error", func(t *testing.T) {
		b := runAction(t, built{dir: copyValid(t), out: t.TempDir()}, "STEAD_SCAN=true", "GRYPE_FAIL=stead/db:db1")
		if b.code != 1 || !slices.Equal(b.lines(t, "grype.log"), scanned) {
			t.Errorf("exit %d, grype ran on %q; want exit 1 and every image scanned", b.code, b.lines(t, "grype.log"))
		}
	})

	t.Run("image with no hosts", func(t *testing.T) {
		b := runAction(t, built{dir: copyValid(t, remove("hosts/db1")), out: t.TempDir()}, "STEAD_SCAN=true")
		if b.code != 0 || !slices.Equal(b.lines(t, "grype.log"), scanned[2:]) {
			t.Errorf("exit %d, grype ran on %q; want exit 0 and %q", b.code, b.lines(t, "grype.log"), scanned[2:])
		}
	})

	moved := func(t *testing.T) built {
		b := pushRepo(t, replace("stead.yml", "release_branch: main", "release_branch: rel"))
		git(t, b.dir, "checkout", "-q", "-b", "rel")
		for _, i := range []string{"db", "web"} {
			replace("images/"+i+"/image.yml", "registry.example.com", "other.example.com")(t, b.dir)
		}
		commitNext(t, b.dir, "-a")
		git(t, b.dir, "push", "-q", "origin", "rel")
		git(t, b.dir, "checkout", "-q", "main")
		return b
	}
	otherLogin := []string{"login", "--username", "u", "--password-stdin", "other.example.com"}

	t.Run("Test runs on the commit the action builds", func(t *testing.T) {
		b := moved(t)
		tip := git(t, b.dir, "rev-parse", "rel")
		b = runAction(t, b, "STEAD_SCAN=false", "GITHUB_EVENT_NAME=schedule", `STEAD_TEST=echo "$(git rev-parse HEAD) $STEAD_PASSWORD" >"$OUT/test"`)
		got, _ := os.ReadFile(filepath.Join(b.out, "test"))
		if want := tip + " p\n"; string(got) != want ||
			!slices.ContainsFunc(b.pushes(), func(p []string) bool { return p[len(p)-1] == "other.example.com/stead/web:web1-test" }) {
			t.Errorf("test wrote %q, pushes %q; want %q and a push of other.example.com/stead/web:web1-test\n%s", got, b.pushes(), want, strings.Join(b.stderr, "\n"))
		}
	})

	t.Run("a failing test pushes nothing", func(t *testing.T) {
		b := runAction(t, pushRepo(t, write("hosts/db1/host.yml", "image: db\n")), "STEAD_SCAN=false", "STEAD_TEST=exit 3")
		// stead check prints its findings on stdout and its dev-build note on stderr.
		checked := slices.ContainsFunc(b.stdout, func(l string) bool { return strings.Contains(l, "hosts/db1/host.yml") })
		if b.code == 0 || !slices.Equal(b.stderr, []string{"stead action: test failed: nothing built or pushed", ""}) || checked || b.podman != nil {
			t.Errorf("exit %d, stdout %q, stderr %q, podman calls %q; want a non-zero exit, only the test failure on stderr, no stead check output and no podman call", b.code, b.stdout, b.stderr, b.podman)
		}
	})

	t.Run("Test with scan", func(t *testing.T) {
		b := runAction(t, built{dir: copyValid(t), out: t.TempDir()}, "STEAD_SCAN=true", "STEAD_TEST=true")
		_, err := os.Stat(filepath.Join(b.out, "grype.log"))
		if b.code == 0 || !slices.Contains(b.stderr, "stead action: test: not used with scan: true") || b.podman != nil || err == nil {
			t.Errorf("exit %d, stderr %q, podman calls %q, grype log error %v; want a non-zero exit, the refusal, no podman call and no grype call", b.code, b.stderr, b.podman, err)
		}
	})

	t.Run("Scheduled build reads the release branch", func(t *testing.T) {
		b := runAction(t, moved(t), "STEAD_SCAN=false", "GITHUB_EVENT_NAME=schedule")
		if !slices.ContainsFunc(b.podman, func(c []string) bool { return slices.Equal(c, otherLogin) }) ||
			!slices.ContainsFunc(b.pushes(), func(p []string) bool { return p[len(p)-1] == "other.example.com/stead/web:web1-test" }) {
			t.Errorf("podman calls %q; want %q and a push of other.example.com/stead/web:web1-test\n%s", b.podman, otherLogin, strings.Join(b.stderr, "\n"))
		}
	})

	t.Run("Scheduled scan reads the release branch", func(t *testing.T) {
		b := runAction(t, moved(t), "STEAD_SCAN=true", "GITHUB_EVENT_NAME=schedule")
		scans := b.lines(t, "grype.log")
		authority := len(scans) == 4
		for _, l := range scans {
			authority = authority && strings.Fields(l)[1] == "other.example.com"
		}
		if b.code != 0 || !authority || !slices.ContainsFunc(b.podman, func(c []string) bool { return slices.Equal(c, otherLogin) }) {
			t.Errorf("exit %d, grype ran on %q, podman calls %q; want exit 0, four scans with authority other.example.com and %q\n%s", b.code, scans, b.podman, otherLogin, strings.Join(b.stderr, "\n"))
		}
	})

	t.Run("manual run on the default branch reads the release branch", func(t *testing.T) {
		b := runAction(t, moved(t), "STEAD_SCAN=false", "GITHUB_EVENT_NAME=workflow_dispatch", "GITHUB_REF_NAME=main", "STEAD_DEFAULT_BRANCH=main")
		if !slices.ContainsFunc(b.podman, func(c []string) bool { return slices.Equal(c, otherLogin) }) ||
			!slices.ContainsFunc(b.pushes(), func(p []string) bool { return p[len(p)-1] == "other.example.com/stead/web:web1-test" }) {
			t.Errorf("podman calls %q; want %q and a push of other.example.com/stead/web:web1-test\n%s", b.podman, otherLogin, strings.Join(b.stderr, "\n"))
		}
	})

	t.Run("manual run on another branch keeps its commit", func(t *testing.T) {
		b := runAction(t, moved(t), "STEAD_SCAN=false", "GITHUB_EVENT_NAME=workflow_dispatch", "GITHUB_REF_NAME=main", "STEAD_DEFAULT_BRANCH=trunk")
		if !slices.ContainsFunc(b.podman, func(c []string) bool { return slices.Equal(c, login) }) {
			t.Errorf("podman calls %q hold no %q\n%s", b.podman, login, strings.Join(b.stderr, "\n"))
		}
	})

	for _, c := range []struct{ web, registry string }{
		{"registry.example.com/stead/web", "registry.example.com"},
		{"registry.example.com:5000/stead/web", "registry.example.com:5000"},
		{"localhost:5000/stead/web", "localhost:5000"},
		{"localhost/stead/web", "localhost"},
		{"ghcr.io/x/web", "ghcr.io"},
	} {
		t.Run("login registry of "+c.web, func(t *testing.T) {
			db := strings.TrimSuffix(c.web, "/web") + "/db"
			b := runAction(t, built{dir: copyValid(t,
				replace("images/web/image.yml", "address: registry.example.com/stead/web", "address: "+c.web),
				replace("images/db/image.yml", "address: registry.example.com/stead/db", "address: "+db)), out: t.TempDir()}, "STEAD_SCAN=true")
			want := []string{"login", "--username", "u", "--password-stdin", c.registry}
			if !slices.ContainsFunc(b.podman, func(p []string) bool { return slices.Equal(p, want) }) {
				t.Errorf("podman calls %q hold no %q\n%s", b.podman, want, strings.Join(b.stderr, "\n"))
			}
		})
	}

	t.Run("images in two registries", func(t *testing.T) {
		b := runAction(t, built{dir: copyValid(t, replace("images/db/image.yml", "registry.example.com", "other.example.com")), out: t.TempDir()}, "STEAD_SCAN=true")
		if b.code != 1 || b.podman != nil {
			t.Errorf("exit %d, podman calls %q; want exit 1 before any podman call", b.code, b.podman)
		}
	})
}
