package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// It answers from the files of $TAGS, one per reference, and logs each reference it is asked for.
const fakeSkopeo = `#!/bin/sh
for ref in "$@"; do :; done
ref=${ref#docker://}
echo "$ref" >>"$TAGS/log"
cat "$TAGS/$(echo "$ref" | tr /: __)" 2>/dev/null && exit
echo "Error: parsing image name \"docker://$ref\": reading manifest ${ref##*:} in ${ref%:*}: manifest unknown" >&2
exit 2
`

var (
	oldDigest = "sha256:" + strings.Repeat("1", 64)
	newDigest = "sha256:" + strings.Repeat("2", 64)
)

const (
	yApp  = "images/web/apps/y.yml"
	forum = "images/db/apps/forum.yml"
)

type updates struct{ dir, fakes, tags string }

// updateSetup gives the registry a digest for every tag of the valid repo's apps.
func updateSetup(t *testing.T, muts ...mutation) updates {
	t.Helper()
	u := updates{t.TempDir(), t.TempDir(), t.TempDir()}
	if err := os.CopyFS(u.dir, os.DirFS("../../testdata/repos/valid")); err != nil {
		t.Fatal(err)
	}
	write("skopeo", fakeSkopeo)(t, u.fakes)
	chmodX(t, filepath.Join(u.fakes, "skopeo"))
	for _, ref := range []string{"site:3", "tunnel:1", "x:1", "x:2", "y:1", "forum:2", "postgres:16"} {
		u.tag(t, "registry.example.com/"+ref, newDigest)
	}
	for _, m := range muts {
		m(t, u.dir)
	}
	return u
}

func (u updates) tag(t *testing.T, ref, digest string) {
	t.Helper()
	write(strings.NewReplacer("/", "_", ":", "_").Replace(ref), digest+"\n")(t, u.tags)
}

func (u updates) run(t *testing.T, apps ...string) (stdout, stderr string, code int) {
	t.Helper()
	return runIn(t, devBin, u.dir, []string{"PATH=" + u.fakes + ":" + os.Getenv("PATH"), "TAGS=" + u.tags}, append([]string{"update"}, apps...)...)
}

func (u updates) asked(t *testing.T) []string {
	t.Helper()
	b, _ := os.ReadFile(filepath.Join(u.tags, "log"))
	return strings.Fields(string(b))
}

func (u updates) files(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := fs.WalkDir(os.DirFS(u.dir), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(filepath.Join(u.dir, p))
		out[p] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// same fails for each file that is not as in before, but for the files in want.
func (u updates) same(t *testing.T, before, want map[string]string) {
	t.Helper()
	after := u.files(t)
	for p := range after {
		if _, ok := before[p]; !ok {
			t.Errorf("a new file %s", p)
		}
	}
	for p, w := range before {
		if x, ok := want[p]; ok {
			w = x
		}
		if after[p] != w {
			t.Errorf("%s:\n%s\nwant:\n%s", p, after[p], w)
		}
	}
}

func TestUpdate(t *testing.T) {
	t.Run("Update of every app file", func(t *testing.T) {
		// The layer's x is in no image, because image web has its own x.
		u := updateSetup(t, write("plugins/spare/plugin.yml", "{}\n"),
			write("plugins/spare/apps/helper.yml", "image: registry.example.com/y:1\nmemory: 64M\n"))
		before := u.files(t)
		out, stderr, code := u.run(t)
		want := map[string]string{}
		for p, b := range before {
			if !strings.Contains(p, "/apps/") || !strings.HasSuffix(p, ".yml") {
				continue
			}
			lines := strings.Split(b, "\n")
			for i, l := range lines {
				if strings.Contains(l, "image: ") {
					lines[i] += "@" + newDigest
				}
			}
			want[p] = strings.Join(lines, "\n")
		}
		if code != 0 || len(want) != 7 {
			t.Fatalf("exit %d, %d app files; want exit 0 and 7\n%s%s", code, len(want), out, stderr)
		}
		u.same(t, before, want)
		asked := u.asked(t)
		slices.Sort(asked)
		if once := slices.Compact(slices.Clone(asked)); !slices.Equal(asked, once) || len(asked) != 7 {
			t.Errorf("skopeo was asked for %q, want each of the 7 references once", asked)
		}
	})

	t.Run("Update keeps the rest of the file", func(t *testing.T) {
		text := func(forum, postgres string) string {
			return "# registry.example.com/forum:2 is the forum\r\n" +
				"network: own   # registry.example.com/forum:2\r\n" +
				"containers:\r\n" +
				"    - env: {IMAGE: registry.example.com/forum:2, WHO: 'é ü'}\r\n" +
				"      name:   app\r\n" +
				"      image:   \"" + forum + "\"   # was registry.example.com/forum:1\r\n" +
				"      memory: 256M\r\n" +
				"    - {name: db, env: {WHO: 'é ü', IMAGE: registry.example.com/postgres:16}, image: '" + postgres + "', memory: 512M}\r\n" +
				"\r\n" +
				"# the end, with no line end"
		}
		u := updateSetup(t, write(forum, text("registry.example.com/forum:2", "registry.example.com/postgres:16@"+oldDigest)), func(t *testing.T, dir string) {
			if err := os.Chmod(filepath.Join(dir, forum), 0o640); err != nil {
				t.Fatal(err)
			}
		})
		before := u.files(t)
		out, stderr, code := u.run(t, "forum")
		if code != 0 {
			t.Fatalf("exit %d\n%s%s", code, out, stderr)
		}
		u.same(t, before, map[string]string{forum: text("registry.example.com/forum:2@"+newDigest, "registry.example.com/postgres:16@"+newDigest)})
		if fi, err := os.Stat(filepath.Join(u.dir, forum)); err != nil || fi.Mode() != 0o640 {
			t.Errorf("%v, %v; want the mode 0640 as before", fi.Mode(), err)
		}
	})

	t.Run("Two images on one line", func(t *testing.T) {
		text := func(digest string) string {
			return "containers: [{name: a, image: registry.example.com/x:1" + digest + ", memory: 64M}, {name: b, image: \"registry.example.com/y:1" + digest + "\", memory: 64M}]\n"
		}
		u := updateSetup(t, write(yApp, text("")))
		before := u.files(t)
		if out, stderr, code := u.run(t, "y"); code != 0 {
			t.Errorf("exit %d\n%s%s", code, out, stderr)
		}
		u.same(t, before, map[string]string{yApp: text("@" + newDigest)})
	})

	t.Run("App file with a byte order mark", func(t *testing.T) {
		for _, text := range []string{
			"\ufeffimage: registry.example.com/y:1\nmemory: 64M\n",
			"\ufeffmemory: 64M\nimage: registry.example.com/y:1\n",
		} {
			u := updateSetup(t, write(yApp, text))
			before := u.files(t)
			if out, stderr, code := u.run(t, "y"); code != 0 {
				t.Errorf("exit %d\n%s%s", code, out, stderr)
			}
			u.same(t, before, map[string]string{yApp: strings.Replace(text, "y:1", "y:1@"+newDigest, 1)})
		}
	})

	t.Run("Old digest replaced", func(t *testing.T) {
		u := updateSetup(t, replace(yApp, "y:1", "y:1@"+oldDigest))
		before := u.files(t)
		out, stderr, code := u.run(t, "y")
		want := yApp + ": registry.example.com/y:1: sha256:111111111111 -> sha256:222222222222\n"
		if code != 0 || out != want {
			t.Errorf("exit %d, stdout %q, stderr %q; want exit 0 and stdout %q", code, out, stderr, want)
		}
		u.same(t, before, map[string]string{yApp: strings.Replace(before[yApp], oldDigest, newDigest, 1)})
	})

	t.Run("Digest without a tag stays", func(t *testing.T) {
		u := updateSetup(t, replace(yApp, "y:1", "y@"+oldDigest))
		before := u.files(t)
		out, stderr, code := u.run(t, "y")
		if code != 0 || !strings.Contains(out, yApp+": registry.example.com/y@"+oldDigest) {
			t.Errorf("exit %d, stdout %q, stderr %q; want exit 0 and a line that names the file and the image", code, out, stderr)
		}
		u.same(t, before, nil)
	})

	t.Run("Image without a tag follows latest", func(t *testing.T) {
		for _, tt := range []struct{ image, ref string }{
			{"registry.example.com:5000/app", "registry.example.com:5000/app:latest"},
			{"nginx", "docker.io/library/nginx:latest"},
		} {
			u := updateSetup(t, replace(yApp, "registry.example.com/y:1", tt.image))
			before := u.files(t)
			for _, d := range []string{oldDigest, newDigest} {
				u.tag(t, tt.ref, d)
				if out, stderr, code := u.run(t, "y"); code != 0 {
					t.Errorf("exit %d\n%s%s", code, out, stderr)
				}
				u.same(t, before, map[string]string{yApp: strings.Replace(before[yApp], tt.image, tt.image+":latest@"+d, 1)})
			}
		}
	})

	t.Run("One failed lookup writes no file", func(t *testing.T) {
		u := updateSetup(t, replace(forum, "postgres:16", "postgres:17"), replace(yApp, "y:1", "y:9"))
		before := u.files(t)
		out, stderr, code := u.run(t)
		lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
		if code != 1 || len(lines) != 2 || !strings.HasPrefix(lines[0], forum+":18: image: ") || !strings.Contains(lines[0], "registry.example.com/postgres:17") ||
			!strings.HasPrefix(lines[1], yApp+":1: image: ") || !strings.HasSuffix(lines[1], "manifest unknown") {
			t.Errorf("exit %d, stdout %q, stderr %q; want exit 1 and a line for each of the two images", code, out, stderr)
		}
		u.same(t, before, nil)
	})

	t.Run("Digest that is not a sha256", func(t *testing.T) {
		for _, bad := range []string{
			"", "sha256:", newDigest[:70], newDigest + "2", "sha256:" + strings.Repeat("A", 64),
			"sha512:" + strings.Repeat("2", 64), "warning\n" + newDigest, newDigest + "\nwarning",
		} {
			u := updateSetup(t)
			u.tag(t, "registry.example.com/y:1", bad)
			before := u.files(t)
			out, stderr, code := u.run(t)
			if code != 1 || strings.Count(out, "\n") != 1 || !strings.HasPrefix(out, yApp+":1: image: ") || !strings.Contains(out, "registry.example.com/y:1") {
				t.Errorf("%q: exit %d, stdout %q, stderr %q; want exit 1 and one line that names the file and the image", bad, code, out, stderr)
			}
			u.same(t, before, nil)
		}
	})

	t.Run("App file saved during the update", func(t *testing.T) {
		const p, text = "layers/base/apps/x.yml", "image: registry.example.com/x:10\nmemory: 64M\n"
		save := "\nprintf '" + text + "' >" + p + "\n"
		for when, fake := range map[string]struct{ name, script string }{
			"during the lookups": {"skopeo", strings.Replace(fakeSkopeo, "\n", save, 1)},
			// The check asks it about the update time of image web, after it has read the apps of the layers.
			"during the check": {"systemd-analyze", "#!/bin/sh" + save},
		} {
			u := updateSetup(t)
			write(fake.name, fake.script)(t, u.fakes)
			chmodX(t, filepath.Join(u.fakes, fake.name))
			before := u.files(t)
			out, stderr, code := u.run(t)
			if code != 1 || strings.Count(out, "\n") != 1 || !strings.HasPrefix(out, p+": ") || !strings.Contains(out, "changed while stead update ran") {
				t.Errorf("%s: exit %d, stdout %q, stderr %q; want exit 1 and one line that says %s changed", when, code, out, stderr, p)
			}
			u.same(t, before, map[string]string{p: text})
		}
	})

	t.Run("Image behind a YAML alias", func(t *testing.T) {
		for name, text := range map[string]string{
			"alias":        "env: {IMAGE: &i registry.example.com/y:1}\nimage: *i\n",
			"anchor":       "image: &i registry.example.com/y:1\nenv: {IMAGE: *i}\n",
			"block scalar": "image: >-\n  registry.example.com/y:1\n",
			"escape":       "image: \"registry.example.com/y\\x3a1\"\n",
		} {
			u := updateSetup(t, write(yApp, text+"memory: 64M\n"))
			before := u.files(t)
			out, stderr, code := u.run(t)
			if code != 1 || strings.Count(out, "\n") != 1 || !strings.HasPrefix(out, yApp+":") || !strings.Contains(out, "registry.example.com/y:1") {
				t.Errorf("%s: exit %d, stdout %q, stderr %q; want exit 1 and one line that names the file and the image", name, code, out, stderr)
			}
			u.same(t, before, nil)
		}
	})

	t.Run("Update of named apps", func(t *testing.T) {
		// Image web and layer base both have an x.
		u := updateSetup(t)
		before := u.files(t)
		if out, stderr, code := u.run(t, "x"); code != 0 {
			t.Errorf("exit %d\n%s%s", code, out, stderr)
		}
		const own, layer = "images/web/apps/x.yml", "layers/base/apps/x.yml"
		u.same(t, before, map[string]string{
			own:   strings.Replace(before[own], "x:2", "x:2@"+newDigest, 1),
			layer: strings.Replace(before[layer], "x:1", "x:1@"+newDigest, 1),
		})
	})

	t.Run("Update of an unknown app", func(t *testing.T) {
		u := updateSetup(t)
		before := u.files(t)
		if out, stderr, code := u.run(t, "y", "nope"); code != 1 || !strings.HasSuffix(stderr, "stead: no app named nope\n") {
			t.Errorf("exit %d, stdout %q, stderr %q; want exit 1 and stead: no app named nope", code, out, stderr)
		}
		u.same(t, before, nil)
	})

	t.Run("Second update changes nothing", func(t *testing.T) {
		u := updateSetup(t)
		u.run(t)
		before := u.files(t)
		if out, stderr, code := u.run(t); code != 0 || out != "nothing changed\n" {
			t.Errorf("exit %d, stdout %q, stderr %q; want exit 0 and the line nothing changed", code, out, stderr)
		}
		if !strings.Contains(before[yApp], newDigest) {
			t.Errorf("the first run wrote no digest:\n%s", before[yApp])
		}
		u.same(t, before, nil)
	})

	t.Run("App file that is a symlink", func(t *testing.T) {
		const one, two, target = "images/web/apps/one.yml", "images/db/apps/two.yml", "shared.yml"
		link := func(p string) mutation {
			return func(t *testing.T, dir string) {
				if err := os.Symlink("../../../"+target, filepath.Join(dir, p)); err != nil {
					t.Fatal(err)
				}
			}
		}
		u := updateSetup(t, write(target, "image: registry.example.com/y:1\nmemory: 64M\n"), link(one), link(two))
		out, stderr, code := u.run(t, "one", "two")
		if got, want := u.files(t)[target], "image: registry.example.com/y:1@"+newDigest+"\nmemory: 64M\n"; code != 0 || got != want || strings.Count(out, "\n") != 1 {
			t.Errorf("exit %d, stdout %q, stderr %q, the file:\n%s\nwant exit 0, one line and:\n%s", code, out, stderr, got, want)
		}
		for _, p := range []string{one, two} {
			if fi, err := os.Lstat(filepath.Join(u.dir, p)); err != nil || fi.Mode()&fs.ModeSymlink == 0 {
				t.Errorf("%s is no symlink any more: %v, %v", p, fi, err)
			}
		}
	})

	t.Run("Failing check stops the update", func(t *testing.T) {
		u := updateSetup(t, replace(yApp, "memory: 64M", "colour: red\nmemory: 64M"))
		before := u.files(t)
		out, stderr, code := u.run(t)
		if code != 1 || !strings.Contains(out, yApp+":4: colour: unknown key\n") || len(u.asked(t)) != 0 {
			t.Errorf("exit %d, stdout %q, stderr %q, skopeo asked for %q; want exit 1, the check's failure and no lookup", code, out, stderr, u.asked(t))
		}
		u.same(t, before, nil)
	})

	t.Run("Update without skopeo", func(t *testing.T) {
		u := updateSetup(t)
		before := u.files(t)
		out, stderr, code := runIn(t, devBin, u.dir, []string{"PATH=" + t.TempDir()}, "update")
		if code != 1 || !strings.Contains(stderr, "stead: skopeo is not on PATH") {
			t.Errorf("exit %d, stdout %q, stderr %q; want exit 1 and a line that says skopeo is not on PATH", code, out, stderr)
		}
		u.same(t, before, nil)
	})
}
