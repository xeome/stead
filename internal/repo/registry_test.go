package repo_test

import (
	"testing"

	"github.com/xeome/stead/internal/repo"
)

func TestRegistry(t *testing.T) {
	for _, c := range []struct{ ref, registry, rest string }{
		{"registry.example.com/web", "registry.example.com", "web"},
		{"registry.example.com:5000/web", "registry.example.com:5000", "web"},
		{"localhost:5000/web", "localhost:5000", "web"},
		{"localhost/web", "localhost", "web"},
		{"nginx", "docker.io", "nginx"},
		{"library/nginx", "docker.io", "library/nginx"},
		{"postgres:16", "docker.io", "postgres:16"},
		{"localhost", "docker.io", "localhost"},
		{"ghcr.io/x/y", "ghcr.io", "x/y"},
	} {
		if registry, rest := repo.Registry(c.ref); registry != c.registry || rest != c.rest {
			t.Errorf("Registry(%q) = %q, %q; want %q, %q", c.ref, registry, rest, c.registry, c.rest)
		}
	}
}

func TestReleaseBranch(t *testing.T) {
	for _, c := range []struct {
		yml, want string
		err       bool
	}{
		{"release_branch: rel\neditor_keys: {main: x}\n", "rel", false},
		{"editor_keys: {main: x}\n", "", false},
		{"release_branch: [rel]\n", "", true},
		{"version: a\nversion: a\nrelease_branch: rel\n", "", true},
		{"just a scalar\n", "", true},
		{"a: [\n", "", true},
	} {
		got, err := repo.ReleaseBranch([]byte(c.yml))
		if (err != nil) != c.err || !c.err && got != c.want {
			t.Errorf("ReleaseBranch(%q) = %q, %v; want %q, error %v", c.yml, got, err, c.want, c.err)
		}
	}
}

func TestTestHost(t *testing.T) {
	for _, c := range []struct {
		yml  string
		want bool
	}{
		{"image: [x]\ntest_host: true\n", true},
		{"test_host: maybe\n", false},
	} {
		if got := repo.TestHost([]byte(c.yml)); got != c.want {
			t.Errorf("TestHost(%q) = %v; want %v", c.yml, got, c.want)
		}
	}
}
