package main

import (
	"runtime/debug"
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
		name, ldflags string
		settings      []debug.BuildSetting
		want          string
		wantModified  bool
	}{
		{"a commit set at build time wins and counts as clean", "abc123", set("vcs.revision", "def456", "vcs.modified", "true"), "abc123", false},
		{"a checkout build", "", set("vcs.revision", "def456", "vcs.modified", "false"), "def456", false},
		{"a checkout build of a changed tree", "", set("vcs.revision", "def456", "vcs.modified", "true"), "def456", true},
		{"a build that records no commit", "", set("GOOS", "linux"), "unknown", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got, modified := cliRevision(tt.ldflags, tt.settings); got != tt.want || modified != tt.wantModified {
				t.Errorf("got %q, modified %v; want %q, modified %v", got, modified, tt.want, tt.wantModified)
			}
		})
	}
}

func TestResolveVersion(t *testing.T) {
	rev := []debug.BuildSetting{{Key: "vcs.revision", Value: "abc123"}}
	tests := []struct {
		name, ldflags, main string
		settings            []debug.BuildSetting
		want                string
	}{
		{"Version of a go install of a release", "", "v0.1.0", nil, "0.1.0"},
		{"pseudo-version", "", "v0.0.0-20250101000000-abcdef123456", nil, "dev"},
		{"prerelease", "", "v0.2.0-rc.1", nil, "dev"},
		{"Version of a checkout build", "", "v0.1.0", rev, "dev"},
		{"devel", "", "(devel)", nil, "dev"},
		{"ldflags wins", "9.9.9", "(devel)", rev, "9.9.9"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := resolveVersion(tt.ldflags, tt.main, tt.settings); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}
