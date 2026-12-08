package build_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/xeome/stead/internal/build"
	"github.com/xeome/stead/internal/hostfiles"
	"github.com/xeome/stead/internal/render"
)

func edited(p, old, new string) mutation {
	return func(t *testing.T, dir string) {
		b, err := os.ReadFile(filepath.Join(dir, p))
		if err != nil {
			t.Fatal(err)
		}
		if n := strings.Count(string(b), old); n != 1 {
			t.Fatalf("%s: %q found %d times", p, old, n)
		}
		write(p, strings.Replace(string(b), old, new, 1))(t, dir)
	}
}

const ntfy = "  ntfy: {topic: example}\n"

var caddyOn = []mutation{
	edited("images/web/image.yml", ntfy, ntfy+"  caddy: {version: 2.10.2, modules: [github.com/example/mod@v1.0.0]}\n"),
	edited(y, "memory: 64M\n", "memory: 64M\ncaddy: {domain: y.example.com}\n"),
}

func TestCaddyBuild(t *testing.T) {
	r := load(t, caddyOn...)
	levels, fails := render.Image(r, "web", pin)
	if len(fails) > 0 {
		t.Fatalf("render: %v", fails)
	}
	dir := t.TempDir()
	var asked []string
	units, err := build.Shared(dir, r.Images["web"], levels, clean, func(ref string) (string, error) {
		asked = append(asked, ref)
		return digest, nil
	})
	c := read(t, dir, units, err)

	t.Run("Caddy builder stage", func(t *testing.T) {
		want := "FROM docker.io/library/caddy@" + digest + " AS caddy\n" +
			"RUN CGO_ENABLED=0 xcaddy build v2.10.2 --with github.com/example/mod@v1.0.0 --output /usr/bin/caddy\n" +
			"FROM quay.io/fedora/fedora-bootc:44\n"
		if !strings.HasPrefix(c.file, want) {
			t.Errorf("the Containerfile starts:\n%.400s\nwant:\n%s", c.file, want)
		}
		if !slices.Equal(asked, []string{"docker.io/library/caddy:2.10.2-builder"}) {
			t.Errorf("pin was asked for %q, want only docker.io/library/caddy:2.10.2-builder", asked)
		}
	})
	t.Run("Shared image installs the caddy package", func(t *testing.T) {
		log, out, code := run(t, c.script(t, 0), false, map[string]string{"uname": "echo x86_64"})
		if code != 0 || !slices.Contains(strings.Fields(log[0]), "caddy") || !slices.Contains(called(t, log, "rm"), "/var/lib/caddy") {
			t.Errorf("exit %d, the step ran:\n%s\nwant dnf to install caddy and rm to remove /var/lib/caddy\n%s", code, strings.Join(log, "\n"), out)
		}
		lines := c.lines()
		at := slices.Index(lines, "COPY --from=caddy /usr/bin/caddy /usr/bin/caddy")
		if at < 0 || at < slices.Index(lines, "EOF") || at > slices.Index(lines, "ADD hostfiles.tar /") {
			t.Errorf("the binary is not copied between the packages and the host files:\n%s", c.file)
		}
	})
	t.Run("Caddy is enabled", func(t *testing.T) {
		log, _, _ := run(t, c.script(t, -3), false, nil)
		if len(log) == 0 || !slices.Contains(strings.Fields(log[0]), "caddy.service") {
			t.Errorf("the step ran:\n%s\nwant systemctl enable with caddy.service", strings.Join(log, "\n"))
		}
		if u := (hostfiles.Unit{Name: "caddy.service", On: true, Reason: "plugin caddy checks it at boot"}); !c.reports(u) {
			t.Errorf("the report has no %+v: %+v", u, c.units)
		}
	})
	t.Run("Host build runs caddy adapt", func(t *testing.T) {
		h := host(t, "web1", caddyOn...)
		log, out, code := run(t, h.script(t, 0), true, nil)
		if code != 0 || !slices.Contains(log, "caddy adapt --config /usr/share/stead/caddy/Caddyfile") {
			t.Errorf("exit %d after %q, want caddy adapt --config /usr/share/stead/caddy/Caddyfile\n%s", code, log, out)
		}
	})
	t.Run("no Caddy stage when no app sets caddy", func(t *testing.T) {
		c := shared(t, "web", clean, caddyOn[0])
		if !strings.HasPrefix(c.file, "FROM quay.io/fedora/fedora-bootc:44\n") || strings.Contains(c.file, "caddy") {
			t.Errorf("the Containerfile names caddy:\n%s", c.file)
		}
		if h := host(t, "web1", caddyOn[0]); strings.Contains(h.file, "caddy") {
			t.Errorf("the host Containerfile names caddy:\n%s", h.file)
		}
	})
}
