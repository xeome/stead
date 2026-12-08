package render_test

import (
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/xeome/stead/internal/render"
	"github.com/xeome/stead/internal/repo"
)

const (
	caddyOn   = "  caddy: {version: 2.10.2}\n"
	caddyfile = "usr/share/stead/caddy/Caddyfile"
	caddyConf = "usr/lib/systemd/system/caddy.service.d/50-stead.conf"
)

func listed(line string) mutation {
	const ntfy = "  ntfy: {topic: example}\n"
	return replace("images/web/image.yml", ntfy, ntfy+line)
}

func appended(p, text string) mutation {
	return func(t *testing.T, dir string) {
		b, err := os.ReadFile(filepath.Join(dir, p))
		if err != nil {
			t.Fatal(err)
		}
		write(p, string(b)+text)(t, dir)
	}
}

func gone(p string) mutation {
	return func(t *testing.T, dir string) {
		if err := os.RemoveAll(filepath.Join(dir, p)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPluginLevels(t *testing.T) {
	t.Run("Shipped plugins come first in build order", func(t *testing.T) {
		r := load(t, write("plugins/ntfy/rootfs/etc/ntfy.conf", "x\n"), write("plugins/ntfy/Containerfile", "RUN true\n"))
		levels, fails := render.Image(r, "web", pin)
		if len(fails) > 0 {
			t.Fatalf("render: %v", fails)
		}
		var names []string
		for _, l := range levels {
			names = append(names, l.Name)
		}
		if want := []string{"plugin ntfy", "layer base", "image web"}; !slices.Equal(names, want) {
			t.Fatalf("levels %q, want %q", names, want)
		}
		root := filepath.Dir(filepath.Dir(r.Images["web"].Dir))
		if got := slices.Sorted(maps.Keys(levels[0].Tree)); !slices.Equal(got, []string{"etc/ntfy.conf"}) || levels[0].Fragment != filepath.Join(root, "plugins/ntfy/Containerfile") {
			t.Errorf("the plugin level holds %q with the fragment %q, want etc/ntfy.conf and the plugin's Containerfile", got, levels[0].Fragment)
		}
	})
	t.Run("image app with caddy replaces a plugin app without it", func(t *testing.T) {
		tree := image(t, "web", listed(caddyOn), appended(y, "caddy: {domain: y.example.com}\n"),
			write("plugins/ntfy/apps/y.yml", "image: registry.example.com/plugin-y:1\nmemory: 32M\n"))
		if tree[caddyfile].Data == nil || !slices.Contains(lines(text(t, tree, caddyfile)), "y.example.com {") {
			t.Errorf("the image's app y sets caddy, and the image has no site for y.example.com")
		}
	})
	t.Run("a replaced plugin app does not turn Caddy on", func(t *testing.T) {
		tree := image(t, "web", listed(caddyOn),
			write("plugins/ntfy/apps/y.yml", "image: registry.example.com/plugin-y:1\nport: 80\nhost_port: 9100\nmemory: 32M\ncaddy: {domain: y.example.com}\n"))
		if tree[caddyfile].Data != nil {
			t.Errorf("only the replaced plugin app y sets caddy, and the image holds the Caddyfile:\n%s", tree[caddyfile].Data)
		}
	})
	t.Run("a plugin with no files adds no level", func(t *testing.T) {
		levels, _ := render.Image(load(t), "web", pin)
		if len(levels) != 2 || levels[0].Name != "layer base" {
			t.Errorf("%d levels, the first %q; want layer base and the image", len(levels), levels[0].Name)
		}
	})
	t.Run("Image app replaces a plugin app", func(t *testing.T) {
		tree := image(t, "web",
			write("plugins/ntfy/apps/y.yml", "image: registry.example.com/plugin-y:1\nmemory: 32M\n"),
			write("plugins/ntfy/apps/bell.yml", "image: registry.example.com/bell:1\nmemory: 32M\n"))
		if got := lines(text(t, tree, units+"y.container")); !slices.Contains(got, "Image=registry.example.com/y@"+digest) {
			t.Errorf("y.container is not the image's app:\n%s", strings.Join(got, "\n"))
		}
		if got := lines(text(t, tree, units+"bell.container")); !slices.Contains(got, "Image=registry.example.com/bell@"+digest) {
			t.Errorf("bell.container is not the plugin's app:\n%s", strings.Join(got, "\n"))
		}
	})
}

func TestTemplates(t *testing.T) {
	t.Run("Template sees the image and every app's plugin settings", func(t *testing.T) {
		tree := image(t, "web", listed(caddyOn), appended(y, "caddy: {domain: y.example.com}\n"),
			write("plugins/ntfy/templates/etc/ntfy/apps.txt", "{{.image.name}} {{.image.address}} {{.image.data_root}} {{.settings.topic}}\n"+
				"{{range .apps}}{{.name}}{{with index . \"caddy\"}} {{.domain}}{{end}}\n{{end}}"))
		want := "web registry.example.com/stead/web /var/lib/appdata example\nsite\ntunnel\nx\ny y.example.com\n"
		if got := text(t, tree, "etc/ntfy/apps.txt"); got != want {
			t.Errorf("got:\n%s\nwant:\n%s", got, want)
		}
	})
	t.Run("Template that reads a missing key fails", func(t *testing.T) {
		r := load(t, write("plugins/ntfy/templates/etc/x", "{{.settings.nope}}\n"))
		_, fails := render.Image(r, "web", pin)
		root := filepath.Dir(filepath.Dir(r.Images["web"].Dir))
		if len(fails) != 1 || fails[0].Path != filepath.Join(root, "plugins/ntfy/templates/etc/x") {
			t.Errorf("failures %v, want one at plugins/ntfy/templates/etc/x", fails)
		}
	})
	t.Run("Template writes nested settings as JSON", func(t *testing.T) {
		got := jsonTemplate(t, "{topic: example, monitors: [{url: http://y/health, every: 30}]}")
		if want := `{"monitors":[{"every":30,"url":"http://y/health"}],"topic":"example"}`; got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	})
	t.Run("Template JSON keeps &, < and > as written", func(t *testing.T) {
		got := jsonTemplate(t, "{topic: 'http://a/?x=1&y=<2>'}")
		if want := `{"topic":"http://a/?x=1&y=<2>"}`; got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	})
	t.Run("Template JSON with a number key", func(t *testing.T) {
		got := jsonTemplate(t, "{topic: example, codes: {200: up}}")
		if want := `{"codes":{"200":"up"},"topic":"example"}`; got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	})
	t.Run("Template JSON with true and null keys", func(t *testing.T) {
		got := jsonTemplate(t, "{topic: example, flags: [{true: 2, ~: 1}]}")
		if want := `{"flags":[{"null":1,"true":2}],"topic":"example"}`; got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	})
	t.Run("Template JSON of all apps with a number key", func(t *testing.T) {
		tree := image(t, "web", write("plugins/ntfy/plugin.yml", "app_settings: true\n"), appended(y, "ntfy: {codes: {200: up}}\n"),
			write("plugins/ntfy/templates/etc/ntfy/apps.json", "{{json .apps}}\n"))
		var apps []map[string]any
		if err := json.Unmarshal([]byte(text(t, tree, "etc/ntfy/apps.json")), &apps); err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(apps, func(a map[string]any) bool { return a["name"] == "y" })
		if i < 0 {
			t.Fatalf("no app y in %v", apps)
		}
		if got, _ := json.Marshal(apps[i]["ntfy"]); string(got) != `{"codes":{"200":"up"}}` {
			t.Errorf("app y's ntfy is %s, want {\"codes\":{\"200\":\"up\"}}", got)
		}
	})
	t.Run("Template JSON with two keys that read the same", func(t *testing.T) {
		r := load(t, replace("images/web/image.yml", "  ntfy: {topic: example}\n", "  ntfy: {monitors: [{codes: {1: a, 1.0: b}}]}\n"),
			write("plugins/ntfy/templates/etc/ntfy/settings.json", "{{json .settings}}\n"))
		_, fails := render.Image(r, "web", pin)
		if want := `json: two keys in monitors[0].codes both read as "1"`; len(fails) != 1 || !strings.Contains(fails[0].Msg, want) ||
			!strings.HasSuffix(fails[0].Path, "plugins/ntfy/templates/etc/ntfy/settings.json") {
			t.Errorf("failures %v, want one at plugins/ntfy/templates/etc/ntfy/settings.json that says %s", fails, want)
		}
	})
	t.Run("Template JSON names the first collision", func(t *testing.T) {
		r := load(t, replace("images/web/image.yml", "  ntfy: {topic: example}\n", "  ntfy: {k: {1: a, 1.0: b, 2: c, 2.0: d}}\n"),
			write("plugins/ntfy/templates/etc/ntfy/settings.json", "{{json .settings}}\n"))
		for range 20 {
			_, fails := render.Image(r, "web", pin)
			if want := `json: two keys in k both read as "1"`; len(fails) != 1 || !strings.Contains(fails[0].Msg, want) {
				t.Fatalf("failures %v, want one that says %s", fails, want)
			}
		}
	})
	t.Run("Template JSON names an empty key in the path", func(t *testing.T) {
		r := load(t, replace("images/web/image.yml", "  ntfy: {topic: example}\n", "  ntfy: {'': {1: x, 1.0: y}}\n"),
			write("plugins/ntfy/templates/etc/ntfy/settings.json", "{{json .settings}}\n"))
		_, fails := render.Image(r, "web", pin)
		if want := `json: two keys in "" both read as "1"`; len(fails) != 1 || !strings.Contains(fails[0].Msg, want) {
			t.Errorf("failures %v, want one that says %s", fails, want)
		}
	})
	t.Run("Template JSON of a typed container", func(t *testing.T) {
		r := load(t, write("plugins/ntfy/templates/etc/ntfy/settings.json", "{{json .settings}}\n"))
		r.Images["web"].Plugins[slices.IndexFunc(r.Images["web"].Plugins, func(u *repo.PluginUse) bool { return u.Name == "ntfy" })].Settings =
			[]map[string]any{{"codes": map[any]any{200: "up"}}}
		levels, fails := render.Image(r, "web", pin)
		if len(fails) > 0 {
			t.Fatalf("render: %v", fails)
		}
		if got, want := text(t, merged(levels), "etc/ntfy/settings.json"), `[{"codes":{"200":"up"}}]`+"\n"; got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	})
	t.Run("Unreadable template names its image", func(t *testing.T) {
		r := load(t, write("plugins/ntfy/templates/etc/x", "x\n"))
		root := filepath.Dir(filepath.Dir(r.Images["web"].Dir))
		if err := os.Chmod(filepath.Join(root, "plugins/ntfy/templates/etc/x"), 0); err != nil {
			t.Fatal(err)
		}
		if _, err := os.ReadFile(filepath.Join(root, "plugins/ntfy/templates/etc/x")); err == nil {
			t.Skip("the file stays readable, as it does for root")
		}
		_, fails := render.Image(r, "web", pin)
		if len(fails) != 1 || !strings.HasPrefix(fails[0].Msg, "image web: ") || fails[0].Path != filepath.Join(root, "plugins/ntfy/templates/etc/x") {
			t.Errorf("failures %v, want one at the template whose message starts with \"image web: \"", fails)
		}
	})
	t.Run("Template failure names its image", func(t *testing.T) {
		r := load(t, write("plugins/ntfy/templates/etc/x", "{{.settings.nope}}\n"))
		_, fails := render.Image(r, "web", pin)
		if len(fails) != 1 || !strings.HasPrefix(fails[0].Msg, "image web: ") {
			t.Errorf("failures %v, want one whose message starts with \"image web: \"", fails)
		}
	})
	t.Run("Plugin with app settings does not ship when no app sets its key", func(t *testing.T) {
		if tree := image(t, "web", listed(caddyOn)); tree[caddyfile].Data != nil || tree[caddyConf].Data != nil {
			t.Errorf("no app sets caddy, and the image holds Caddy's files")
		}
	})
	t.Run("Plugin with app settings ships when an app sets its key", func(t *testing.T) {
		text(t, image(t, "web", listed(caddyOn), appended(y, "caddy: {domain: y.example.com}\n")), caddyfile)
	})
}

func jsonTemplate(t *testing.T, settings string) string {
	tree := image(t, "web", replace("images/web/image.yml", "  ntfy: {topic: example}\n", "  ntfy: "+settings+"\n"),
		write("plugins/ntfy/templates/etc/ntfy/settings.json", "{{json .settings}}\n"))
	return strings.TrimSuffix(text(t, tree, "etc/ntfy/settings.json"), "\n")
}

func TestCaddy(t *testing.T) {
	t.Run("Caddyfile with a site per fronted app", func(t *testing.T) {
		tree := image(t, "web",
			listed("  caddy:\n    version: 2.10.2\n    address_sets:\n      lan: [10.0.0.0/8, 192.168.0.0/16]\n"),
			appended(y, "caddy:\n  domain: y.example.com\n  allow_from: lan\n  lines: [encode gzip, \"header X-Site y\"]\n"),
			appended("images/web/apps/x.yml", "caddy: {domain: x.example.com}\n"))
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
		tree := image(t, "web",
			listed("  caddy:\n    version: 2.10.2\n    address_sets:\n      lan: [10.0.0.0/8]\n"),
			appended(y, "caddy:\n  domain: y.example.com\n  allow_from: lan\n"+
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
		tree := image(t, "web", listed("  caddy: {version: 2.10.2, secrets: [dns, mail]}\n"), appended(y, "caddy: {domain: y.example.com}\n"),
			gone("hosts/web1"), gone("hosts/web1-test"))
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
		got := text(t, image(t, "web", listed(caddyOn), appended(y, "caddy: {domain: y.example.com}\n")), caddyConf)
		if strings.Contains(got, "[Unit]") || strings.Contains(got, "EnvironmentFile") || !strings.HasPrefix(got, "[Service]\n") {
			t.Errorf("got:\n%s\nwant no [Unit] section and no EnvironmentFile", got)
		}
	})
	t.Run("Host network app behind Caddy", func(t *testing.T) {
		tree := image(t, "web", listed(caddyOn),
			replace("images/web/apps/tunnel.yml", "network: host\n", "network: host\nhost_port: 2007\ncaddy: {domain: tunnel.example.com}\n"))
		unit := lines(text(t, tree, units+"tunnel.container"))
		if !slices.Contains(unit, "Network=host") || slices.ContainsFunc(unit, func(l string) bool { return strings.HasPrefix(l, "PublishPort=") }) {
			t.Errorf("tunnel.container wants Network=host and no PublishPort=:\n%s", strings.Join(unit, "\n"))
		}
		if got := lines(text(t, tree, caddyfile)); !slices.Contains(got, "\treverse_proxy 127.0.0.1:2007") {
			t.Errorf("the Caddyfile does not proxy to 127.0.0.1:2007:\n%s", strings.Join(got, "\n"))
		}
	})
	t.Run("Plugin check units join the boot check", func(t *testing.T) {
		tree := image(t, "web", listed(caddyOn), appended(y, "caddy: {domain: y.example.com}\n"))
		if got, want := text(t, tree, dropIn), "[Unit]\nAfter=site.service tunnel.service x.service y.service caddy.service\n"; got != want {
			t.Errorf("drop-in %q, want %q", got, want)
		}
		if r := bootCheck(t, tree, required, fake{inactive: "caddy.service", code: "200"}); r.exit != 1 || !strings.Contains(r.stderr, "caddy.service") {
			t.Errorf("exit %d, stderr %q; want the required check to fail on caddy.service", r.exit, r.stderr)
		}
	})
}
