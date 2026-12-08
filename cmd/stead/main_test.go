package main

import (
	"runtime/debug"
	"testing"
)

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
