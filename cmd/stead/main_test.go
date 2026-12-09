package main

import (
	"os/exec"
	"path/filepath"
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
		if out, err := exec.Command(bin, "version").Output(); err != nil || string(out) != "0.1.0\n" {
			t.Fatalf("stead version: %q, %v; want 0.1.0", out, err)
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
		if err != nil || string(out) != version+"\n" || !strings.Contains(version, ".") {
			t.Errorf("stead version: %q, %v; want %q", out, err, version)
		}
	})
}
