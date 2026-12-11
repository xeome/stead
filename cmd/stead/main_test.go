package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
)

func TestCLIRevision(t *testing.T) {
	set := func(kv ...string) (out []debug.BuildSetting) {
		for i := 0; i < len(kv); i += 2 {
			out = append(out, debug.BuildSetting{Key: kv[i], Value: kv[i+1]})
		}
		return out
	}
	tests := []struct {
		name, ldflags, version string
		settings               []debug.BuildSetting
		want                   string
		wantModified           bool
	}{
		{"a commit set at build time wins and counts as clean", "abc123", "0.1.0-dev", set("vcs.revision", "def456", "vcs.modified", "true"), "abc123", false},
		{"a checkout build", "", "0.1.0-dev", set("vcs.revision", "def456", "vcs.modified", "false"), "def456", false},
		{"a checkout build of a changed tree", "", "0.1.0-dev", set("vcs.revision", "def456", "vcs.modified", "true"), "def456", true},
		{"a build that records no commit", "", "0.1.0-dev", set("GOOS", "linux"), "unknown", true},
		{"a release build that records no commit", "", "0.1.0", set("GOOS", "linux"), "v0.1.0", false},
		{"a release checkout build of a changed tree", "", "0.1.0", set("vcs.revision", "def456", "vcs.modified", "true"), "def456", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got, modified := cliRevision(tt.ldflags, tt.version, tt.settings); got != tt.want || modified != tt.wantModified {
				t.Errorf("got %q, modified %v; want %q, modified %v", got, modified, tt.want, tt.wantModified)
			}
		})
	}
}

func TestVersion(t *testing.T) {
	t.Run("Version of a go install of a release", func(t *testing.T) {
		// go install at a tag has no VCS settings; -X stands for the tag's version line.
		bin := filepath.Join(t.TempDir(), "stead")
		if out, err := exec.Command("go", "build", "-buildvcs=false", "-ldflags", "-X main.version=0.1.0", "-o", bin, ".").CombinedOutput(); err != nil {
			t.Fatalf("go build: %v\n%s", err, out)
		}
		if out, err := exec.Command(bin, "version").Output(); err != nil || string(out) != "0.1.0\nrevision v0.1.0, modified false\n" {
			t.Fatalf("stead version: %q, %v; want 0.1.0 and the revision line", out, err)
		}
		b := runBuild(t, bin, []string{"web"}, nil)
		want := `LABEL stead.cli.revision="v0.1.0" stead.cli.modified="false"`
		if f := b.file(t, web1); b.code != 0 || !slices.Contains(f, want) {
			t.Errorf("exit %d; want exit 0 and %s in:\n%s\n%q", b.code, want, strings.Join(f, "\n"), b.stderr)
		}
	})

	t.Run("Version of a checkout build", func(t *testing.T) {
		bin := filepath.Join(t.TempDir(), "stead")
		if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
			t.Fatalf("go build: %v\n%s", err, out)
		}
		out, err := exec.Command(bin, "version").Output()
		lines := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
		if err != nil || len(lines) != 2 || lines[0] != version || !strings.Contains(version, ".") ||
			!regexp.MustCompile(`^revision [0-9a-f]{40}, modified (true|false)$`).MatchString(lines[1]) {
			t.Errorf("stead version: %q, %v; want %q and the revision line", out, err, version)
		}
		if long, err := exec.Command(bin, "--version").Output(); err != nil || string(long) != string(out) {
			t.Errorf("stead --version: %q, %v; want %q", long, err, out)
		}
	})
}

func runIn(t *testing.T, bin, dir string, env []string, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	cmd.Env = append(append(os.Environ(), gitEnv...), env...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	var ee *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &ee):
		code = ee.ExitCode()
	default:
		t.Fatal(err)
	}
	return out.String(), errb.String(), code
}

func TestHelp(t *testing.T) {
	t.Run("help lists every command", func(t *testing.T) {
		out, stderr, code := runIn(t, devBin, t.TempDir(), nil, "help")
		lines := strings.Split(out, "\n")
		for _, c := range commands {
			if code != 0 || !slices.ContainsFunc(lines, func(l string) bool { return strings.HasPrefix(l, "  stead "+c.name+" ") }) {
				t.Errorf("exit %d, stdout %q, stderr %q; want exit 0 and a line for stead %s", code, out, stderr, c.name)
			}
		}
		if !slices.Contains(lines, "exit codes: 0 ok, 1 failure, 2 usage") {
			t.Errorf("stdout %q; want the line exit codes: 0 ok, 1 failure, 2 usage", out)
		}
	})

	t.Run("Help for one command", func(t *testing.T) {
		realGit, err := exec.LookPath("git")
		if err != nil {
			t.Fatal(err)
		}
		for _, cmd := range commands {
			c := cmd.name
			t.Run(c, func(t *testing.T) {
				dir, fakes := t.TempDir(), t.TempDir()
				calls := filepath.Join(t.TempDir(), "calls")
				write(filepath.Join(fakes, "git"), "#!/bin/sh\necho \"git $*\" >>'"+calls+"'\nexec '"+realGit+"' \"$@\"\n")(t, "/")
				write(filepath.Join(fakes, "podman"), "#!/bin/sh\necho \"podman $*\" >>'"+calls+"'\necho 5.1.0\n")(t, "/")
				chmodX(t, filepath.Join(fakes, "git"))
				chmodX(t, filepath.Join(fakes, "podman"))
				want, _, _ := runIn(t, devBin, dir, nil, "help", c)
				out, stderr, code := runIn(t, devBin, dir, []string{"PATH=" + fakes + ":" + os.Getenv("PATH")}, c, "-h")
				ran, _ := os.ReadFile(calls)
				wrote, _ := os.ReadDir(dir)
				if code != 0 || out != "" || stderr != want || !strings.HasPrefix(want, "usage: stead "+c) || len(ran) != 0 || len(wrote) != 0 {
					t.Errorf("exit %d, stdout %q, stderr %q, calls %q, files %v; want exit 0, no stdout, stderr %q, no calls and no files", code, out, stderr, ran, wrote, want)
				}
			})
		}
	})

	t.Run("Help for an unknown command", func(t *testing.T) {
		dir := t.TempDir()
		want, _, _ := runIn(t, devBin, dir, nil, "help", "help")
		out, stderr, code := runIn(t, devBin, dir, nil, "help", "nope")
		if code != 2 || out != "" || stderr != "stead: no command named nope\n"+want || !strings.HasPrefix(want, "usage: stead help") {
			t.Errorf("exit %d, stdout %q, stderr %q; want exit 2, no stdout and stderr %q", code, out, stderr, "stead: no command named nope\n"+want)
		}
	})

	t.Run("Install with no host", func(t *testing.T) {
		dir := t.TempDir()
		want, _, _ := runIn(t, devBin, dir, nil, "help", "install")
		out, stderr, code := runIn(t, devBin, dir, nil, "install")
		if code != 2 || out != "" || stderr != want || !strings.HasPrefix(want, "usage: stead install") {
			t.Errorf("exit %d, stdout %q, stderr %q; want exit 2, no stdout and stderr %q", code, out, stderr, want)
		}
	})
}

func TestErrors(t *testing.T) {
	tests := []struct {
		args       []string
		noOrigin   bool
		wantStderr string
	}{
		{[]string{"init"}, false, "stead: stead.yml exists"},
		{[]string{"build", "nope"}, false, "stead: no image named nope"},
		{[]string{"push", "nope"}, false, "stead: no image named nope"},
		{[]string{"install", "nope"}, false, "stead: no host named nope"},
		{[]string{"secret", "edit", "nope", "site"}, false, "stead: no host named nope"},
		{[]string{"release-tip"}, true, "stead: git ls-remote --symref origin HEAD: exit status 128"},
	}
	for _, tt := range tests {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			b := pushSetup(t, "", replace("stead.yml", "version: 0.1.0", "version: 9.9.9"))
			if tt.noOrigin {
				git(t, b.dir, "remote", "remove", "origin")
			}
			out, stderr, code := runIn(t, relBin, b.dir, nil, tt.args...)
			if code != 1 || out != "" || stderr != tt.wantStderr+"\n" {
				t.Errorf("exit %d, stdout %q, stderr %q; want exit 1, no stdout and stderr %q", code, out, stderr, tt.wantStderr)
			}
		})
	}
}
