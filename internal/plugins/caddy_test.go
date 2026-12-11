package plugins_test

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/xeome/stead/internal/build"
	"github.com/xeome/stead/internal/hostfiles"
	"github.com/xeome/stead/internal/render"
	"github.com/xeome/stead/internal/repo"
)

const (
	web       = "images/web/image.yml"
	y         = "images/web/apps/y.yml"
	caddyOn   = "  caddy: {version: 2.10.2}\n"
	caddyfile = "usr/share/stead/caddy/Caddyfile"
	caddyConf = "usr/lib/systemd/system/caddy.service.d/50-stead.conf"
	units     = "usr/share/containers/systemd/"
	required  = "usr/lib/greenboot/check/required.d/50-stead-apps.sh"
)

var digest = "sha256:" + strings.Repeat("1", 64)

func pin(string) (string, error) { return digest, nil }

type mutation func(t *testing.T, dir string)

func write(p, content string) mutation {
	return func(t *testing.T, dir string) {
		p := filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func replace(p, old, new string) mutation {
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

func listed(line string) mutation {
	const ntfy = "  ntfy: {topic: example}\n"
	return replace(web, ntfy, ntfy+line)
}

func site(text string) mutation { return replace(y, "memory: 64M\n", "memory: 64M\n"+text) }

var fronted = site("caddy: {domain: y.example.com}\n")

func check(t *testing.T, muts ...mutation) (*repo.Repo, []string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS("../../testdata/repos/valid")); err != nil {
		t.Fatal(err)
	}
	for _, m := range muts {
		m(t, dir)
	}
	r, fails := repo.Load(dir, "")
	fails = append(fails, render.Check(r)...)
	repo.Sort(fails)
	var out []string
	for _, f := range fails {
		f.Path, _ = filepath.Rel(dir, f.Path)
		out = append(out, f.String())
	}
	return r, out
}

func load(t *testing.T, muts ...mutation) *repo.Repo {
	t.Helper()
	r, fails := check(t, muts...)
	if len(fails) > 0 {
		t.Fatalf("check:\n%s", strings.Join(fails, "\n"))
	}
	return r
}

func image(t *testing.T, muts ...mutation) render.Tree {
	t.Helper()
	levels, fails := render.Image(load(t, muts...), "web", pin)
	if len(fails) > 0 {
		t.Fatalf("render: %v", fails)
	}
	tree := render.Tree{}
	for _, l := range levels {
		maps.Copy(tree, l.Tree)
	}
	return tree
}

func text(t *testing.T, tree render.Tree, p string) string {
	t.Helper()
	e, ok := tree[p]
	if !ok {
		t.Fatalf("no %s in the tree, which holds %v", p, slices.Sorted(maps.Keys(tree)))
	}
	return string(e.Data)
}

func TestCaddyCheck(t *testing.T) {
	const (
		forum = "images/db/apps/forum.yml"
		db    = "address: registry.example.com/stead/db\nfedora: 44\nplugins:\n" + caddyOn
		at    = "images/web/image.yml: caddy: "
	)
	tests := []struct {
		name string
		muts []mutation
		want []string
	}{
		{"Local plugin with a built-in plugin's name", []mutation{write("plugins/caddy/plugin.yml", "app_settings: false\n")},
			[]string{"plugins/caddy: a built-in plugin has this name"}},
		{"App fronted by Caddy", []mutation{listed(caddyOn), fronted}, nil},
		{"Pod fronted by Caddy", []mutation{write("images/db/image.yml", db),
			replace(forum, "host_port: 8080\n", "host_port: 8080\ncaddy: {domain: forum.example.com}\n")}, nil},
		{"a caddy key on a pod member", []mutation{write("images/db/image.yml", db),
			replace(forum, "  - image: registry.example.com/forum:2\n", "  - image: registry.example.com/forum:2\n    caddy: {domain: forum.example.com}\n")},
			[]string{"images/db/apps/forum.yml:9: caddy: unknown key"}},
		{"Plugin secret missing on a host", []mutation{listed("  caddy: {version: 2.10.2, secrets: [dns]}\n"), fronted}, []string{
			"hosts/web1-test/host.yml: secrets/dns.env.sops: missing, plugin caddy lists secret dns",
			"hosts/web1/host.yml: secrets/dns.env.sops: missing, plugin caddy lists secret dns",
		}},
		{"a secret of Caddy when no app sets caddy", []mutation{listed("  caddy: {version: 2.10.2, secrets: [dns]}\n")}, nil},

		{"Caddy without a version", []mutation{listed("  caddy: {modules: [github.com/example/mod@v1.0.0]}\n"), fronted},
			[]string{at + "version: required"}},
		{"caddy with no settings", []mutation{listed("  caddy:\n"), fronted}, []string{at + "version: required"}},
		{"Caddy settings are checked only when Caddy ships", []mutation{listed("  caddy: {colour: blue}\n")}, nil},
		{"Unknown Caddy setting", []mutation{listed("  caddy: {version: 2.10.2, colour: blue}\n"), fronted},
			[]string{at + "colour: unknown key"}},
		{"Caddy settings that are not a map", []mutation{listed("  caddy: 2.10.2\n"), fronted}, []string{at + "want a map"}},
		{"a version that is not a string", []mutation{listed("  caddy: {version: 2.10}\n"), fronted},
			[]string{at + `version: want a string, such as "2.10.2"`}},
		{"modules that are not a list", []mutation{listed("  caddy: {version: 2.10.2, modules: github.com/example/mod@v1.0.0}\n"), fronted},
			[]string{at + "modules: want a list"}},
		{"address sets that are not a map", []mutation{listed("  caddy: {version: 2.10.2, address_sets: [10.0.0.0/8]}\n"), fronted},
			[]string{at + "address_sets: want a map"}},
		{"an address set that is not a list", []mutation{listed("  caddy: {version: 2.10.2, address_sets: {lan: 10.0.0.0/8}}\n"), fronted},
			[]string{at + "address_sets: lan: want a list"}},

		{"Caddy site without a domain", []mutation{listed(caddyOn), site("caddy: {lines: [encode gzip]}\n")},
			[]string{at + "app y: domain: required"}},
		{"a caddy key with an empty map", []mutation{listed(caddyOn), site("caddy: {}\n")}, []string{at + "app y: domain: required"}},
		{"bare caddy key", []mutation{listed(caddyOn), site("caddy:\n")}, []string{"images/web/apps/y.yml:5: caddy: settings required"}},
		{"Caddy site without host_port", []mutation{listed(caddyOn),
			write("images/web/apps/cache.yml", "image: registry.example.com/cache:1\nmemory: 64M\ncaddy: {domain: cache.example.com}\n")},
			[]string{"images/web/apps/cache.yml:3: host_port: required, because caddy is set"}},
		{"allow_from that names no address set", []mutation{listed(caddyOn), site("caddy:\n  domain: y.example.com\n  allow_from: lan\n")},
			[]string{at + "app y: allow_from: image web has no address set lan"}},
		{"allow_from that names none of the address sets", []mutation{listed("  caddy: {version: 2.10.2, address_sets: {wan: [192.0.2.0/24]}}\n"),
			site("caddy:\n  domain: y.example.com\n  allow_from: lan\n")},
			[]string{at + "app y: allow_from: image web has no address set lan"}},
		{"allow_from that is not a string", []mutation{listed(caddyOn), site("caddy:\n  domain: y.example.com\n  allow_from: [lan]\n")},
			[]string{at + "app y: allow_from: want a string"}},
		{"Unknown key in a Caddy site", []mutation{listed(caddyOn), site("caddy:\n  domain: y.example.com\n  allwo_from: lan\n")},
			[]string{at + "app y: allwo_from: unknown key"}},
		{"App caddy key that is not a map", []mutation{listed(caddyOn), site("caddy: y.example.com\n")},
			[]string{at + "app y: want a map"}},
		{"lines that are not a list", []mutation{listed(caddyOn), site("caddy: {domain: y.example.com, lines: encode gzip}\n")},
			[]string{at + "app y: lines: want a list"}},
		{"Two bad Caddy sites", []mutation{listed(caddyOn), site("caddy: {domain: y.example.com, colour: blue}\n"),
			replace("images/web/apps/x.yml", "memory: 128M\n", "memory: 128M\ncaddy: {lines: [encode gzip]}\n")},
			[]string{at + "app x: domain: required", at + "app y: colour: unknown key"}},
		{"a bad setting beside a bad site", []mutation{listed("  caddy: {colour: blue}\n"), site("caddy: {}\n")},
			[]string{at + "colour: unknown key", at + "version: required", at + "app y: domain: required"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, got := check(t, tt.muts...); !slices.Equal(got, tt.want) {
				t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(tt.want, "\n"))
			}
		})
	}
}

func TestCaddyFiles(t *testing.T) {
	t.Run("Caddyfile with a site per fronted app", func(t *testing.T) {
		tree := image(t,
			listed("  caddy:\n    version: 2.10.2\n    address_sets:\n      lan: [10.0.0.0/8, 192.168.0.0/16]\n"),
			site("caddy:\n  domain: y.example.com\n  allow_from: lan\n  lines: [encode gzip, \"header X-Site y\"]\n"),
			replace("images/web/apps/x.yml", "memory: 128M\n", "memory: 128M\ncaddy: {domain: x.example.com}\n"))
		want := "import /etc/stead/caddy/*\n\n" +
			"x.example.com {\n\treverse_proxy 127.0.0.1:9001\n}\n\n" +
			"y.example.com {\n\t@outside not remote_ip 10.0.0.0/8 192.168.0.0/16\n\thandle @outside {\n\t\tabort\n\t}\n\tencode gzip\n\theader X-Site y\n\treverse_proxy 127.0.0.1:9000\n}\n"
		if got := text(t, tree, caddyfile); got != want {
			t.Errorf("got:\n%s\nwant:\n%s", got, want)
		}
		if got := text(t, tree, "usr/lib/tmpfiles.d/caddy.conf"); got != "d /var/lib/caddy 0750 caddy caddy - -\n" {
			t.Errorf("caddy.conf %q", got)
		}
	})
	t.Run("An allow_from site refuses outside requests even when its lines hold handle or route", func(t *testing.T) {
		tree := image(t,
			listed("  caddy:\n    version: 2.10.2\n    address_sets:\n      lan: [10.0.0.0/8]\n"),
			site("caddy:\n  domain: y.example.com\n  allow_from: lan\n"+
				"  lines: [\"handle /in/* {\", \"respond in\", \"}\", \"route /r/* {\", \"respond r\", \"}\"]\n"))
		dir := t.TempDir()
		if err := render.Write(tree, dir); err != nil {
			t.Fatal(err)
		}
		out, err := exec.Command("caddy", "adapt", "--config", filepath.Join(dir, caddyfile)).Output()
		if err != nil {
			t.Fatalf("caddy adapt: %v", err)
		}
		// Caddy runs a site's routes in this order, and the first route that answers ends the request.
		var cfg struct {
			Apps struct {
				HTTP struct {
					Servers map[string]struct {
						Routes []struct {
							Handle []struct {
								Routes []struct{ Match, Handle json.RawMessage }
							}
						}
					}
				}
			}
		}
		if err := json.Unmarshal(out, &cfg); err != nil || len(cfg.Apps.HTTP.Servers["srv0"].Routes) != 1 {
			t.Fatalf("want one site in the adapted config: %v\n%s", err, out)
		}
		first := cfg.Apps.HTTP.Servers["srv0"].Routes[0].Handle[0].Routes[0]
		if string(first.Match) != `[{"not":[{"remote_ip":{"ranges":["10.0.0.0/8"]}}]}]` || !strings.Contains(string(first.Handle), `"abort":true`) {
			t.Errorf("the first route of the site does not abort a request from outside lan:\n%s", out)
		}
	})
	t.Run("Caddy drop-in runs the stead Caddyfile without --environ", func(t *testing.T) {
		tree := image(t, listed("  caddy: {version: 2.10.2, secrets: [dns, mail]}\n"), fronted, func(t *testing.T, dir string) {
			for _, h := range []string{"hosts/web1", "hosts/web1-test"} {
				if err := os.RemoveAll(filepath.Join(dir, h)); err != nil {
					t.Fatal(err)
				}
			}
		})
		const config = " --config /usr/share/stead/caddy/Caddyfile"
		want := "[Unit]\nRequires=stead-secrets.service\nAfter=stead-secrets.service\n\n[Service]\n" +
			"ExecStartPre=\nExecStartPre=/usr/bin/caddy validate" + config + "\n" +
			"ExecStart=\nExecStart=/usr/bin/caddy run" + config + "\n" +
			"ExecReload=\nExecReload=/usr/bin/caddy reload" + config + " --force\n" +
			"EnvironmentFile=/run/stead/secrets/dns.env\nEnvironmentFile=/run/stead/secrets/mail.env\n"
		if got := text(t, tree, caddyConf); got != want {
			t.Errorf("got:\n%s\nwant:\n%s", got, want)
		}
	})
	t.Run("a drop-in without secrets", func(t *testing.T) {
		got := text(t, image(t, listed(caddyOn), fronted), caddyConf)
		if strings.Contains(got, "[Unit]") || strings.Contains(got, "EnvironmentFile") || !strings.HasPrefix(got, "[Service]\n") {
			t.Errorf("got:\n%s\nwant no [Unit] section and no EnvironmentFile", got)
		}
	})
	t.Run("Host network app behind Caddy", func(t *testing.T) {
		tree := image(t, listed(caddyOn),
			replace("images/web/apps/tunnel.yml", "network: host\n", "network: host\nhost_port: 2007\ncaddy: {domain: tunnel.example.com}\n"))
		unit := strings.Split(text(t, tree, units+"tunnel.container"), "\n")
		if !slices.Contains(unit, "Network=host") || slices.ContainsFunc(unit, func(l string) bool { return strings.HasPrefix(l, "PublishPort=") }) {
			t.Errorf("tunnel.container wants Network=host and no PublishPort=:\n%s", strings.Join(unit, "\n"))
		}
		if got := strings.Split(text(t, tree, caddyfile), "\n"); !slices.Contains(got, "\treverse_proxy 127.0.0.1:2007") {
			t.Errorf("the Caddyfile does not proxy to 127.0.0.1:2007:\n%s", strings.Join(got, "\n"))
		}
	})
	t.Run("Fronted app is probed on its host_port", func(t *testing.T) {
		const url = "http://127.0.0.1:9000/"
		if got := text(t, image(t, listed(caddyOn), fronted), required); !strings.Contains(got, url) {
			t.Errorf("the required boot check does not name %s:\n%s", url, got)
		}
	})
}

var scriptRe = regexp.MustCompile(`(?ms)^RUN[^\n]*<<'EOF'\n(.*?\n)EOF$`)

func scripts(file string) []string {
	var out []string
	for _, m := range scriptRe.FindAllStringSubmatch(file, -1) {
		out = append(out, m[1])
	}
	return out
}

func sh(t *testing.T, script string, real bool, fakes ...string) (log []string, out string, code int) {
	t.Helper()
	bin, logFile := t.TempDir(), filepath.Join(t.TempDir(), "log")
	for _, name := range fakes {
		body := "#!/bin/sh\necho \"${CGO_ENABLED+CGO_ENABLED=$CGO_ENABLED }" + name + " $*\" >>\"$LOG\"\n"
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("/bin/sh", "-c", script)
	cmd.Env = []string{"PATH=" + bin, "LOG=" + logFile}
	if real {
		cmd.Env[0] += ":" + os.Getenv("PATH")
	}
	b, err := cmd.CombinedOutput()
	var ee *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &ee):
		code = ee.ExitCode()
	default:
		t.Fatal(err)
	}
	if l, err := os.ReadFile(logFile); err == nil {
		log = strings.Split(strings.TrimRight(string(l), "\n"), "\n")
	}
	return log, string(b), code
}

func sharedFile(t *testing.T, r *repo.Repo, pin func(string) (string, error)) (string, []hostfiles.Unit) {
	t.Helper()
	levels, fails := render.Image(r, "web", pin)
	if len(fails) > 0 {
		t.Fatalf("render: %v", fails)
	}
	dir := t.TempDir()
	units, err := build.Shared(dir, r.Images["web"], levels, build.Labels{})
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "Containerfile"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b), units
}

func hostFile(t *testing.T, r *repo.Repo) string {
	t.Helper()
	tree, fails := render.Host(r, "web1")
	if len(fails) > 0 {
		t.Fatalf("render: %v", fails)
	}
	dir := t.TempDir()
	if _, err := build.Host(dir, "sha256:"+strings.Repeat("2", 64), r.Images["web"], tree, build.Labels{}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "Containerfile"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func modules(list string) mutation {
	return listed("  caddy: {version: 2.10.2, modules: " + list + "}\n")
}

func TestCaddyBuild(t *testing.T) {
	const final = "FROM quay.io/fedora/fedora-bootc:44\n"
	r := load(t, modules("[github.com/example/mod@v1.0.0]"), fronted)
	var asked []string
	file, reported := sharedFile(t, r, func(ref string) (string, error) {
		asked = append(asked, ref)
		return digest, nil
	})
	lines := strings.Split(file, "\n")

	t.Run("Caddy builder stage", func(t *testing.T) {
		stage, _, found := strings.Cut(file, final)
		if want := "FROM docker.io/library/caddy@" + digest + " AS caddy\nRUN "; !found || !strings.HasPrefix(stage, want) {
			t.Fatalf("the Containerfile starts:\n%.400s\nwant %q and a script before %q", file, want, final)
		}
		if !slices.Contains(asked, "docker.io/library/caddy:2.10.2-builder") {
			t.Errorf("pin was asked for %q, want docker.io/library/caddy:2.10.2-builder among them", asked)
		}
		log, out, code := sh(t, scripts(stage)[0], false, "xcaddy")
		if want := []string{"CGO_ENABLED=0 xcaddy build v2.10.2 --with github.com/example/mod@v1.0.0 --output /usr/bin/caddy"}; code != 0 || !slices.Equal(log, want) {
			t.Errorf("exit %d, the stage ran %q, want %q\n%s", code, log, want, out)
		}
	})
	t.Run("Shared image installs the caddy package", func(t *testing.T) {
		dnf := slices.IndexFunc(lines, func(l string) bool {
			return strings.HasPrefix(l, "dnf ") && slices.Contains(strings.Fields(l), "install")
		})
		if dnf < 0 || !slices.Contains(strings.Fields(lines[dnf]), "caddy") {
			t.Errorf("the package step does not install caddy:\n%s", file)
		}
		files, bin, state := slices.Index(lines, "ADD hostfiles.tar /"), slices.Index(lines, "COPY --from=caddy /usr/bin/caddy /usr/bin/caddy"), slices.Index(lines, "RUN rm -rf /var/lib/caddy")
		if files < 0 || bin < files || state < dnf {
			t.Errorf("want the binary copied after the host files, and /var/lib/caddy removed after the packages:\n%s", file)
		}
	})
	t.Run("Caddy is enabled", func(t *testing.T) {
		if !slices.ContainsFunc(lines, func(l string) bool {
			return strings.HasPrefix(l, "systemctl enable ") && slices.Contains(strings.Fields(l), "caddy.service")
		}) {
			t.Errorf("no systemctl enable with caddy.service:\n%s", file)
		}
		if u := (hostfiles.Unit{Name: "caddy.service", On: true, Reason: "plugin caddy checks it at boot"}); !slices.Contains(reported, u) {
			t.Errorf("the report has no %+v: %+v", u, reported)
		}
	})
	t.Run("Host build runs caddy adapt", func(t *testing.T) {
		log, out, code := sh(t, scripts(hostFile(t, r))[0], true, "caddy")
		if code != 0 || !slices.Contains(log, "caddy adapt --config /usr/share/stead/caddy/Caddyfile") {
			t.Errorf("exit %d after %q, want caddy adapt --config /usr/share/stead/caddy/Caddyfile\n%s", code, log, out)
		}
	})
	t.Run("no Caddy stage when no app sets caddy", func(t *testing.T) {
		r := load(t, modules("[github.com/example/mod@v1.0.0]"))
		if file, _ := sharedFile(t, r, pin); !strings.HasPrefix(file, final) || strings.Contains(file, "caddy") {
			t.Errorf("the Containerfile names caddy:\n%s", file)
		}
		if file := hostFile(t, r); strings.Contains(file, "caddy") {
			t.Errorf("the host Containerfile names caddy:\n%s", file)
		}
	})
}

func TestCaddyModules(t *testing.T) {
	const (
		unversioned = "caddy: modules: want path@version, got "
		unpinned    = "caddy: modules: want a pinned version (a vX.Y.Z tag or a commit hash), got "
	)
	tests := []struct {
		name, module, want string
	}{
		{"a tag", "github.com/example/mod@v0.1.0", ""},
		{"a tag with a pre-release", "github.com/example/mod@v1.0.0-rc.1", ""},
		{"a commit hash of 7 characters", "github.com/caddyserver/replace-response@8096288", ""},
		{"a commit hash of 40 characters", "github.com/example/mod@" + strings.Repeat("0a1b2", 8), ""},
		{"Caddy module without a version", "github.com/example/other", unversioned},
		{"a module with a bare @", "github.com/example/other@", unversioned},
		{"a module with no path", "@v1.0.0", unversioned},
		{"Caddy module with a version that is not pinned", "github.com/example/a@latest", unpinned},
		{"the branch master", "github.com/example/b@master", unpinned},
		{"the branch develop", "github.com/example/b@develop", unpinned},
		{"a tag with two numbers", "github.com/example/b@v1.2", unpinned},
		{"a tag with four numbers", "github.com/example/b@v1.2.3.4", unpinned},
		{"a tag with an empty pre-release", "github.com/example/b@v1.2.3-", unpinned},
		{"a tag with no v", "github.com/example/b@1.2.3", unpinned},
		{"a commit hash of 6 characters", "github.com/example/b@abcdef", unpinned},
		{"a commit hash of 41 characters", "github.com/example/b@" + strings.Repeat("0a1b2", 8) + "c", unpinned},
		{"a commit hash in upper case", "github.com/example/b@ABCDEF0", unpinned},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			file, _ := sharedFile(t, load(t, modules("[github.com/example/first@v1.0.0, \""+tt.module+"\"]"), fronted), pin)
			log, out, code := sh(t, scripts(file)[0], false, "xcaddy")
			if tt.want == "" {
				if want := "--with " + tt.module + " --output"; code != 0 || len(log) != 1 || !strings.Contains(log[0], want) {
					t.Errorf("exit %d, the stage ran %q, want xcaddy once with %q\n%s", code, log, want, out)
				}
				return
			}
			if want := tt.want + tt.module; code == 0 || log != nil || !slices.Contains(strings.Split(out, "\n"), want) {
				t.Errorf("exit %d, the stage ran %q and printed:\n%s\nwant a failure before xcaddy and the line %q", code, log, out, want)
			}
		})
	}
}
