package render_test

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/xeome/stead/internal/render"
	"github.com/xeome/stead/internal/repo"
)

const bellApps = "etc/bell/apps"

func listed(line string) mutation {
	const ntfy = "  ntfy: {topic: example}\n"
	return replace("images/web/image.yml", ntfy, ntfy+line)
}

func bell(muts ...mutation) []mutation {
	return append([]mutation{
		write("plugins/bell/plugin.yml", "app_settings: true\n"),
		write("plugins/bell/templates/"+bellApps, "{{range .apps}}{{with index . \"bell\"}}{{.sound}}\n{{end}}{{end}}"),
		listed("  bell: {}\n"),
	}, muts...)
}

func builtIn(files map[string]string) fstest.MapFS {
	fsys := fstest.MapFS{}
	for p, text := range files {
		fsys[p] = &fstest.MapFile{Data: []byte(text)}
	}
	return fsys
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
		if got := slices.Sorted(maps.Keys(levels[0].Tree)); !slices.Equal(got, []string{"etc/ntfy.conf"}) || levels[0].Fragment != "RUN true\n" {
			t.Errorf("the plugin level holds %q with the fragment %q, want etc/ntfy.conf and the plugin's Containerfile", got, levels[0].Fragment)
		}
	})
	t.Run("image app with a plugin's key replaces a plugin app without it", func(t *testing.T) {
		tree := image(t, "web", bell(appended(y, "bell: {sound: ding}\n"),
			write("plugins/ntfy/apps/y.yml", "image: registry.example.com/plugin-y:1\nmemory: 32M\n"))...)
		if got := string(tree[bellApps].Data); got != "ding\n" {
			t.Errorf("the image's app y sets bell, and %s holds %q, want ding", bellApps, got)
		}
	})
	t.Run("a replaced plugin app does not turn a plugin on", func(t *testing.T) {
		tree := image(t, "web", bell(
			write("plugins/ntfy/apps/y.yml", "image: registry.example.com/plugin-y:1\nmemory: 32M\nbell: {sound: ding}\n"))...)
		if tree[bellApps].Data != nil {
			t.Errorf("only the replaced plugin app y sets bell, and the image holds %s:\n%s", bellApps, tree[bellApps].Data)
		}
	})
	t.Run("a built-in plugin ships the files that a local plugin can", func(t *testing.T) {
		dir := copyRepo(t, "valid", listed("  bell: {}\n"))
		r, fails := repo.LoadWith(dir, "", builtIn(map[string]string{
			"bell/plugin.yml":              "app_settings: false\n",
			"bell/Containerfile":           "RUN bell --version\n",
			"bell/build.Containerfile":     "FROM {{pin \"docker.io/library/bell:1\"}} AS bell\n",
			"bell/rootfs/etc/bell.conf":    "x\n",
			"bell/templates/etc/bell/name": "{{.image.name}}\n",
			"bell/apps/ring.yml":           "image: registry.example.com/ring:1\nmemory: 32M\n",
		}))
		if len(fails) > 0 {
			t.Fatalf("load: %v", fails)
		}
		levels, fails := render.Image(r, "web", pin)
		if len(fails) > 0 {
			t.Fatalf("render: %v", fails)
		}
		first := levels[0]
		if got := slices.Sorted(maps.Keys(first.Tree)); first.Name != "plugin bell" || !slices.Equal(got, []string{"etc/bell.conf", "etc/bell/name"}) ||
			first.Fragment != "RUN bell --version\n" || first.Build != "FROM docker.io/library/bell@"+digest+" AS bell\n" {
			t.Errorf("the first level is %q with %q, the fragment %q and the build stage %q", first.Name, got, first.Fragment, first.Build)
		}
		if got := text(t, merged(levels), units+"ring.container"); !slices.Contains(lines(got), "Image=registry.example.com/ring@"+digest) {
			t.Errorf("ring.container is not the built-in plugin's app:\n%s", got)
		}
	})
	t.Run("a broken built-in plugin fails the check", func(t *testing.T) {
		_, fails := repo.LoadWith(copyRepo(t, "valid"), "", builtIn(map[string]string{"bell/plugin.yml": "colour: blue\n"}))
		if want := []repo.Failure{{Path: "built-in/bell/plugin.yml", Line: 1, Msg: "colour: unknown key"}}; !slices.Equal(fails, want) {
			t.Errorf("failures %v, want %v", fails, want)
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
		tree := image(t, "web", bell(appended(y, "bell: {sound: ding}\n"),
			write("plugins/ntfy/templates/etc/ntfy/apps.txt", "{{.image.name}} {{.image.address}} {{.image.data_root}} {{.settings.topic}}\n"+
				"{{range .apps}}{{.name}}{{with index . \"bell\"}} {{.sound}}{{end}}\n{{end}}"))...)
		want := "web registry.example.com/stead/web /var/lib/appdata example\nsite\ntunnel\nx\ny ding\n"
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
		if tree := image(t, "web", bell()...); tree[bellApps].Data != nil {
			t.Errorf("no app sets bell, and the image holds %s", bellApps)
		}
	})
	t.Run("Plugin with app settings ships when an app sets its key", func(t *testing.T) {
		text(t, image(t, "web", bell(appended(y, "bell: {sound: ding}\n"))...), bellApps)
	})
	t.Run("Template pins an image", func(t *testing.T) {
		tree := image(t, "web", write("plugins/ntfy/templates/etc/ntfy/image", "{{pin \"nginx:1.27\"}}\n"))
		if got, want := text(t, tree, "etc/ntfy/image"), "docker.io/library/nginx@"+digest+"\n"; got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})
	imageYml := func(r *repo.Repo) string { return filepath.Join(r.Images["web"].Dir, "image.yml") }
	t.Run("Template fail reports its message for the image", func(t *testing.T) {
		r := load(t, write("plugins/ntfy/templates/etc/x", "{{fail \"ntfy: topic: want a short name\"}}\n"))
		_, fails := render.Image(r, "web", pin)
		if want := []repo.Failure{{Path: imageYml(r), Msg: "ntfy: topic: want a short name"}}; !slices.Equal(fails, want) {
			t.Errorf("failures %v, want %v", fails, want)
		}
	})
	t.Run("a fail message of two lines gives two failures", func(t *testing.T) {
		r := load(t, write("plugins/ntfy/templates/etc/x", "{{fail \"ntfy: one\\nntfy: two\\n\"}}\n"))
		_, fails := render.Image(r, "web", pin)
		if want := []repo.Failure{{Path: imageYml(r), Msg: "ntfy: one"}, {Path: imageYml(r), Msg: "ntfy: two"}}; !slices.Equal(fails, want) {
			t.Errorf("failures %v, want %v", fails, want)
		}
	})
	t.Run("Template fail with no message", func(t *testing.T) {
		for _, msg := range []string{`""`, `"\n"`} {
			r := load(t, write("plugins/ntfy/templates/etc/x", "{{fail "+msg+"}}\n"))
			_, fails := render.Image(r, "web", pin)
			if want := []repo.Failure{{Path: imageYml(r), Msg: "plugin ntfy: templates/etc/x: fail called with no message"}}; !slices.Equal(fails, want) {
				t.Errorf("fail %s: failures %v, want %v", msg, fails, want)
			}
		}
	})
	t.Run("Identical fail lines print once", func(t *testing.T) {
		r := load(t, write("plugins/ntfy/templates/etc/x", "{{fail \"ntfy: same\\nntfy: same\"}}\n"),
			write("plugins/ntfy/templates/etc/z", "{{fail \"ntfy: same\"}}\n"))
		if fails := render.Check(r); len(fails) != 1 || fails[0].Msg != "ntfy: same" {
			t.Errorf("failures %v, want ntfy: same once", fails)
		}
	})
	t.Run("a failing template does not stop the plugin's other files", func(t *testing.T) {
		r := load(t, write("plugins/ntfy/templates/etc/x", "{{fail \"ntfy: x\"}}\n"), write("plugins/ntfy/templates/etc/z", "{{.settings.nope}}\n"))
		_, fails := render.Image(r, "web", pin)
		if len(fails) != 2 || fails[0].Msg != "ntfy: x" || !strings.HasSuffix(fails[1].Path, "plugins/ntfy/templates/etc/z") {
			t.Errorf("failures %v, want ntfy: x at image.yml and one at plugins/ntfy/templates/etc/z", fails)
		}
	})
	t.Run("Template error of a built-in plugin", func(t *testing.T) {
		r, fails := repo.LoadWith(copyRepo(t, "valid", listed("  bell: {}\n")), "", builtIn(map[string]string{
			"bell/plugin.yml":      "app_settings: false\n",
			"bell/templates/etc/x": "{{.settings.nope}}\n",
		}))
		if len(fails) > 0 {
			t.Fatalf("load: %v", fails)
		}
		_, fails = render.Image(r, "web", pin)
		if len(fails) != 1 || fails[0].Path != imageYml(r) || !strings.HasPrefix(fails[0].Msg, "plugin bell: templates/etc/x: ") {
			t.Errorf("failures %v, want one at images/web/image.yml that starts \"plugin bell: templates/etc/x: \"", fails)
		}
	})
	t.Run("Build stage image that cannot be pinned", func(t *testing.T) {
		r := loadRepo(t, "plugin")
		_, fails := render.Image(r, "edge", func(ref string) (string, error) {
			if strings.Contains(ref, "nginx") {
				return "", errors.New("no such tag")
			}
			return digest, nil
		})
		if len(fails) != 1 || !strings.HasSuffix(fails[0].Path, "plugins/proxy/build.Containerfile") || !strings.HasSuffix(fails[0].Msg, "no such tag") {
			t.Errorf("failures %v, want one at plugins/proxy/build.Containerfile that ends in \"no such tag\"", fails)
		}
	})
}

func jsonTemplate(t *testing.T, settings string) string {
	tree := image(t, "web", replace("images/web/image.yml", "  ntfy: {topic: example}\n", "  ntfy: "+settings+"\n"),
		write("plugins/ntfy/templates/etc/ntfy/settings.json", "{{json .settings}}\n"))
	return strings.TrimSuffix(text(t, tree, "etc/ntfy/settings.json"), "\n")
}

func TestPluginUnits(t *testing.T) {
	t.Run("Plugin check units join the boot check", func(t *testing.T) {
		tree := image(t, "web", write("plugins/ntfy/plugin.yml", "app_settings: false\ncheck: [ntfy.service]\n"))
		if got, want := text(t, tree, dropIn), "[Unit]\nAfter=site.service tunnel.service x.service y.service ntfy.service\n"; got != want {
			t.Errorf("drop-in %q, want %q", got, want)
		}
		if r := bootCheck(t, tree, required, fake{inactive: "ntfy.service", code: "200"}); r.exit != 1 || !strings.Contains(r.stderr, "ntfy.service") {
			t.Errorf("exit %d, stderr %q; want the required check to fail on ntfy.service", r.exit, r.stderr)
		}
	})
}
