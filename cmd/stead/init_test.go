package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type initRun struct {
	dir, keyFile   string
	stdout, stderr string
	code           int
}

func runInit(t *testing.T, env []string, args ...string) initRun {
	t.Helper()
	home := t.TempDir()
	r := initRun{dir: t.TempDir(), keyFile: filepath.Join(home, ".config", "sops", "age", "keys.txt")}
	cmd := exec.Command(devBin, append(append([]string{"init"}, args...), r.dir)...)
	cmd.Env = append(append(os.Environ(), "HOME="+home, "XDG_CONFIG_HOME=", "SOPS_AGE_KEY_FILE="), env...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	var ee *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &ee):
		r.code = ee.ExitCode()
	default:
		t.Fatal(err)
	}
	r.stdout, r.stderr = out.String(), errb.String()
	return r
}

func (r initRun) read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(r.dir, p))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func (r initRun) names(t *testing.T) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(r.dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			out = append(out, strings.TrimPrefix(p, r.dir+"/"))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func recipients(t *testing.T, keyFile string) []string {
	t.Helper()
	out, err := exec.Command("age-keygen", "-y", keyFile).Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.Fields(string(out))
}

func newKey(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "k")
	if out, err := exec.Command("age-keygen", "-o", p).CombinedOutput(); err != nil {
		t.Fatalf("age-keygen: %v\n%s", err, out)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func steadYml(keys ...string) string {
	return "version: " + strings.TrimSuffix(version, "-dev") + "\neditor_keys:\n  - " + strings.Join(keys, "\n  - ") + "\n"
}

func TestInit(t *testing.T) {
	ci := []string{".github/workflows/build.yml", ".github/workflows/scan.yml", "stead.yml"}

	t.Run("Init writes stead.yml", func(t *testing.T) {
		r := runInit(t, nil)
		if r.code != 0 || !slices.Equal(r.names(t), ci) {
			t.Fatalf("exit %d, files %q; want exit 0 and %q\n%s%s", r.code, r.names(t), ci, r.stdout, r.stderr)
		}
		if got, want := r.read(t, "stead.yml"), steadYml(recipients(t, r.keyFile)...); got != want {
			t.Errorf("stead.yml:\n%s\nwant:\n%s", got, want)
		}
		uses := "uses: xeome/stead@v" + strings.TrimSuffix(version, "-dev")
		build, scan := r.read(t, ci[0]), r.read(t, ci[1])
		if !strings.Contains(build, uses) || !strings.Contains(scan, uses) || strings.Contains(build, "scan: true") || !strings.Contains(scan, "scan: true") {
			t.Errorf("build.yml and scan.yml must both use %q, and only scan.yml set scan: true:\n%s\n%s", uses, build, scan)
		}
		check := exec.Command(devBin, "check", r.dir)
		if out, err := check.CombinedOutput(); err != nil {
			t.Errorf("stead check on the new repo: %v\n%s", err, out)
		}
	})

	t.Run("Init uses an existing key", func(t *testing.T) {
		key := filepath.Join(t.TempDir(), "keys.txt")
		keys := newKey(t) + newKey(t)
		write(key, keys)(t, "/")
		r := runInit(t, []string{"SOPS_AGE_KEY_FILE=" + key})
		rs := recipients(t, key)
		if r.code != 0 || len(rs) != 2 || r.read(t, "stead.yml") != steadYml(rs...) {
			t.Fatalf("exit %d, stead.yml:\n%s\nwant exit 0 and both recipients %q\n%s", r.code, r.read(t, "stead.yml"), rs, r.stderr)
		}
		if b, _ := os.ReadFile(key); string(b) != keys {
			t.Error("init changed the existing key file")
		}
		if _, err := os.Stat(r.keyFile); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("init made the default key file too: %v", err)
		}
	})

	t.Run("Init makes a key", func(t *testing.T) {
		r := runInit(t, nil)
		fi, err := os.Stat(r.keyFile)
		if r.code != 0 || err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("exit %d, key file %v %v; want exit 0 and a 0600 key file\n%s", r.code, fi, err, r.stderr)
		}
		di, err := os.Stat(filepath.Dir(r.keyFile))
		if err != nil || di.Mode().Perm() != 0o700 {
			t.Errorf("key folder %v %v; want 0700", di, err)
		}
		if !strings.Contains(r.stdout, "sops 3.12") {
			t.Errorf("stdout %q does not say that editing secrets needs sops 3.12", r.stdout)
		}
	})

	t.Run("Init prints its files and the next step", func(t *testing.T) {
		r := runInit(t, nil)
		want := "wrote " + filepath.Join(r.dir, "stead.yml") + "\n" +
			"wrote " + filepath.Join(r.dir, ".github/workflows/build.yml") + "\n" +
			"wrote " + filepath.Join(r.dir, ".github/workflows/scan.yml") + "\n" +
			"made the age key " + r.keyFile + "; editing secrets needs sops 3.12 or newer\n" +
			"next: add images/<name>/image.yml and hosts/<name>/host.yml, then run stead check\n"
		if r.code != 0 || r.stdout != want || !strings.Contains(r.stderr, "-dev build") {
			t.Errorf("exit %d, stdout %q, stderr %q; want exit 0, stdout %q and the -dev warning on stderr", r.code, r.stdout, r.stderr, want)
		}
	})

	t.Run("Init without CI", func(t *testing.T) {
		r := runInit(t, nil, "--no-ci")
		if r.code != 0 || !slices.Equal(r.names(t), []string{"stead.yml"}) {
			t.Errorf("exit %d, files %q; want exit 0 and only stead.yml\n%s", r.code, r.names(t), r.stderr)
		}
		if _, err := os.Stat(filepath.Join(r.dir, ".github")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf(".github: %v; want no folder", err)
		}
	})

	t.Run("Init refuses an existing repo", func(t *testing.T) {
		home := t.TempDir()
		dir := t.TempDir()
		write(filepath.Join(dir, "stead.yml"), "version: 0.0.1\n")(t, "/")
		write(filepath.Join(dir, ".github/workflows/scan.yml"), "old\n")(t, "/")
		cmd := exec.Command(devBin, "init", dir)
		cmd.Env = append(os.Environ(), "HOME="+home, "XDG_CONFIG_HOME=", "SOPS_AGE_KEY_FILE=")
		out, err := cmd.CombinedOutput()
		var ee *exec.ExitError
		if !errors.As(err, &ee) || ee.ExitCode() != 1 || !strings.Contains(string(out), "stead.yml") || !strings.Contains(string(out), "scan.yml") {
			t.Fatalf("err %v, output %q; want exit 1 naming stead.yml and scan.yml", err, out)
		}
		if _, err := os.Stat(filepath.Join(dir, ".github/workflows/build.yml")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("build.yml: %v; want it not written", err)
		}
		if _, err := os.Stat(filepath.Join(home, ".config")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("init made a key folder before refusing: %v", err)
		}
	})

	t.Run("key that age-keygen cannot read", func(t *testing.T) {
		key := filepath.Join(t.TempDir(), "keys.txt")
		write(key, "AGE-PLUGIN-NOPE-1QQQQ\n")(t, "/")
		r := runInit(t, []string{"SOPS_AGE_KEY_FILE=" + key})
		if r.code != 1 || !strings.Contains(r.stderr, key+": age-keygen -y failed") || len(r.names(t)) != 0 {
			t.Errorf("exit %d, stderr %q, files %q; want exit 1, the age-keygen line and no files", r.code, r.stderr, r.names(t))
		}
	})

	t.Run("no age-keygen", func(t *testing.T) {
		r := runInit(t, []string{"PATH=" + t.TempDir()})
		if r.code != 1 || !strings.Contains(r.stderr, "install age, or put your age key at "+r.keyFile) || len(r.names(t)) != 0 {
			t.Errorf("exit %d, stderr %q, files %q; want exit 1, the install line and no files", r.code, r.stderr, r.names(t))
		}
	})
}
