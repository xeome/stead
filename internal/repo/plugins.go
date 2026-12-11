package repo

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/xeome/stead/internal/plugins"
)

type Plugin struct {
	Name        string
	Dir         string
	FS          fs.FS
	Fragment    string
	AppSettings bool // an app may set a key named after the plugin
	Secrets     []string
	Check       []string // units the boot check requires, or only wants without rollback
	Rollback    bool
	apps        map[string]*App
}

type PluginUse struct {
	*Plugin
	On       bool
	Reason   string
	Settings any // its value in image.yml's plugins, as YAML decodes it
}

type pluginFile struct {
	AppSettings bool     `yaml:"app_settings"`
	Secrets     []string `yaml:"secrets"`
	Check       []string `yaml:"check"`
	Rollback    *bool    `yaml:"rollback"`
}

func newPlugin(name, dir string, fsys fs.FS, f pluginFile) *Plugin {
	return &Plugin{Name: name, Dir: dir, FS: fsys, AppSettings: f.AppSettings, Secrets: f.Secrets, Check: f.Check,
		Rollback: f.Rollback == nil || *f.Rollback}
}

var builtIn = func() map[string]*Plugin {
	out := map[string]*Plugin{}
	des, err := fs.ReadDir(plugins.Files, ".")
	if err != nil {
		panic(err)
	}
	for _, de := range des {
		sub, _ := fs.Sub(plugins.Files, de.Name())
		b, err := fs.ReadFile(sub, "plugin.yml")
		if err != nil {
			panic(err)
		}
		var f pluginFile
		dec := yaml.NewDecoder(bytes.NewReader(b))
		dec.KnownFields(true)
		if err := dec.Decode(&f); err != nil {
			panic(fmt.Sprintf("built-in plugin %s: %v", de.Name(), err))
		}
		out[de.Name()] = newPlugin(de.Name(), "", sub, f)
	}
	return out
}()

func (c *checker) plugins() (all map[string]*Plugin, ok map[string]bool) {
	all, ok = maps.Clone(builtIn), map[string]bool{}
	for n := range all {
		ok[n] = true
	}
	appKeys := tags(reflect.TypeFor[single]())
	maps.Copy(appKeys, tags(reflect.TypeFor[pod]()))
	local := slices.Sorted(maps.Keys(c.folders("plugins")))
	for _, n := range local {
		rel := "plugins/" + n
		before := len(c.fails)
		c.only(rel, map[string]bool{"plugin.yml": file, "apps": dir, "templates": dir, "rootfs": dir, "Containerfile": file})
		var f pluginFile
		if c.required(rel + "/plugin.yml") {
			c.load(rel+"/plugin.yml", &f)
		}
		switch {
		case builtIn[n] != nil:
			c.fail(rel, 0, "a built-in plugin has this name")
			continue
		case appKeys[n]:
			c.fail(rel, 0, "an app key has this name")
		}
		dir := filepath.Join(c.root, rel)
		all[n] = newPlugin(n, dir, os.DirFS(dir), f)
		all[n].Fragment = c.fragment(rel)
		ok[n] = len(c.fails) == before
	}
	c.appKeys = map[string]bool{}
	for n, p := range all {
		c.appKeys[n] = p.AppSettings
	}
	// After the app keys are known, because a plugin's app may set them.
	for _, n := range local {
		if p := all[n]; p.Dir != "" {
			before := len(c.fails)
			p.apps = c.apps("plugins/" + n + "/apps")
			ok[n] = ok[n] && len(c.fails) == before
		}
	}
	return all, ok
}

func (c *checker) pluginKey(e string) bool {
	if s := lineRe.FindStringSubmatch(e); s != nil {
		e = s[2]
	}
	s := unknownRe.FindStringSubmatch(e)
	return s != nil && c.appKeys[s[1]] && (s[2] == reflect.TypeFor[single]().String() || s[2] == reflect.TypeFor[pod]().String())
}

func (c *checker) appPlugins(rel string, m *yaml.Node, a *App) {
	for _, n := range slices.Sorted(maps.Keys(c.appKeys)) {
		key, val := pair(m, n)
		if key == nil || !c.appKeys[n] {
			continue
		}
		// A key with no value would neither turn the plugin on nor fail; caddy reports its domain below.
		if val.ShortTag() == "!!null" && n != "caddy" {
			c.fail(rel, key.Line, "%s: settings required", n)
		}
		var v any
		_ = val.Decode(&v) // a map or not, the plugin's own checks or templates read it
		if a.Plugins == nil {
			a.Plugins, a.pluginKeys = map[string]any{}, map[string]*yaml.Node{}
		}
		a.Plugins[n], a.pluginKeys[n] = v, key
	}
	key, val := pair(m, "caddy")
	if key == nil {
		return
	}
	// The strict decode of the whole file skipped the key; a second one checks only it.
	var site struct {
		Caddy *plugins.Site  `yaml:"caddy"`
		Rest  map[string]any `yaml:",inline"`
	}
	c.strict(rel, m, &site)
	a.caddy = site.Caddy
	if val.ShortTag() == "!!null" || site.Caddy != nil && site.Caddy.Domain == "" {
		c.fail(rel, key.Line, "caddy: domain: required")
	}
	if !has(m, "host_port") {
		c.fail(rel, key.Line, "host_port: required, because caddy is set")
	}
}

func (c *checker) strict(rel string, m *yaml.Node, v any) {
	b, err := os.ReadFile(filepath.Join(c.root, rel))
	if err != nil {
		return // loadAs already reported it
	}
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	var te *yaml.TypeError
	if err := dec.Decode(v); errors.As(err, &te) {
		used := map[*yaml.Node]bool{}
		for _, e := range te.Errors {
			c.yamlFail(rel, m, used, e)
		}
	}
}

var (
	versionRe = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)
	pinnedRe  = regexp.MustCompile(`^(v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?|[0-9a-f]{7,40})$`)
)

func (c *checker) listed(img *Image, rel string, m *yaml.Node, caddy *plugins.Caddy, all map[string]*Plugin, apps map[string]*App) map[string]*App {
	node := at(m, "plugins")
	if node == nil || node.Kind != yaml.MappingNode {
		return apps
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, val := node.Content[i], node.Content[i+1]
		p := all[key.Value]
		if p == nil {
			c.fail(rel, key.Line, "plugins: no plugin named %s", key.Value)
			continue
		}
		var v any
		_ = val.Decode(&v)
		img.Plugins = append(img.Plugins, &PluginUse{Plugin: p, Settings: v})
		if p.Name == "caddy" {
			c.caddySettings(rel, key, val, caddy)
		}
	}
	slices.SortFunc(img.Plugins, func(a, b *PluginUse) int { return strings.Compare(a.Name, b.Name) })
	// ponytail: a plugin that takes app settings ships when an app of the layers, of the image or of a plugin
	// without app settings sets its key; the apps of such plugins do not turn on one another.
	candidates := map[string]*App{}
	for _, u := range img.Plugins {
		if !u.AppSettings {
			u.On, u.Reason = true, "listed in image.yml"
			maps.Copy(candidates, u.apps)
		}
	}
	maps.Copy(candidates, apps)
	for _, u := range img.Plugins {
		if u.AppSettings {
			u.On = slices.ContainsFunc(slices.Collect(maps.Values(candidates)), func(a *App) bool { return a.Plugins[u.Name] != nil })
			u.Reason = map[bool]string{true: "an app sets ", false: "no app sets "}[u.On] + u.Name
		}
	}
	out := map[string]*App{}
	from := map[string]string{}
	for _, u := range img.Plugins {
		if !u.On {
			continue
		}
		for _, a := range slices.Sorted(maps.Keys(u.apps)) {
			if prev, ok := from[a]; ok {
				c.fail(rel, keyLine(m, "plugins"), "image %s: plugins %s and %s both hold app %s", img.Name, prev, u.Name, a)
				continue
			}
			from[a], out[a] = u.Name, u.apps[a]
		}
		if u.Name == "caddy" {
			img.Caddy = caddy
		}
	}
	maps.Copy(out, apps)
	return out
}

func (c *checker) caddySettings(rel string, key, val *yaml.Node, s *plugins.Caddy) {
	if s == nil || s.Version == "" {
		c.fail(rel, key.Line, "caddy: version: required")
		return
	}
	if !versionRe.MatchString(s.Version) {
		c.fail(rel, lineOf(at(val, "version"), key.Line), "caddy: version: want a release such as 2.10.2, got %s", s.Version)
	}
	for i, mod := range s.Modules {
		line := lineOf(at(val, "modules", i), key.Line)
		if path, version, ok := strings.Cut(mod, "@"); !ok || path == "" || version == "" {
			c.fail(rel, line, "caddy: modules: want path@version, got %s", mod)
		} else if !pinnedRe.MatchString(version) {
			c.fail(rel, line, "caddy: modules: want a pinned version (a vX.Y.Z tag or a commit hash), got %s", mod)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(s.AddressSets)) {
		for i, r := range s.AddressSets[name] {
			if _, err := netip.ParsePrefix(r); err != nil {
				c.fail(rel, lineOf(at(val, "address_sets", name, i), key.Line), "caddy: address_sets: %s: not a CIDR range: %s", name, r)
			}
		}
	}
}

func (c *checker) appsListed(img *Image) {
	on := map[string]bool{}
	for _, u := range img.Plugins {
		on[u.Name] = true
	}
	for _, a := range img.Apps {
		for _, n := range slices.Sorted(maps.Keys(a.pluginKeys)) {
			if !on[n] {
				c.fail(a.rel, a.pluginKeys[n].Line, "%s: image %s does not list plugin %s", n, img.Name, n)
			}
		}
		if a.caddy == nil || a.caddy.AllowFrom == "" || img.Caddy == nil {
			continue
		}
		if _, ok := img.Caddy.AddressSets[a.caddy.AllowFrom]; !ok {
			_, site := pair(a.node, "caddy")
			c.fail(a.rel, lineOf(at(site, "allow_from"), a.pluginKeys["caddy"].Line), "caddy: allow_from: image %s has no address set %s", img.Name, a.caddy.AllowFrom)
		}
		c.beforeAllowFrom(a)
	}
}

// Caddy runs these directives before handle, so before the abort of an
// outside request, unless they sit inside a handle or route block.
var beforeHandle = map[string]bool{"redir": true, "forward_auth": true, "basic_auth": true, "basicauth": true, "invoke": true}

func (c *checker) beforeAllowFrom(a *App) {
	_, site := pair(a.node, "caddy")
	depth := 0
	for i, l := range a.caddy.Lines {
		item := at(site, "lines", i)
		// ponytail: counts braces, so a { or } inside a quoted string or a heredoc throws the depth off.
		for j, l := range strings.Split(l, "\n") {
			f := strings.Fields(l)
			// Caddy starts a comment only at the start of a token.
			if k := slices.IndexFunc(f, func(s string) bool { return strings.HasPrefix(s, "#") }); k >= 0 {
				f = f[:k]
			}
			if depth == 0 && len(f) > 0 && beforeHandle[f[0]] {
				line := lineOf(item, a.pluginKeys["caddy"].Line)
				// Only a literal block keeps one value line per source line; its text starts below the |.
				if item != nil && item.Style&yaml.LiteralStyle != 0 {
					line += 1 + j
				}
				w := Failure{filepath.Join(c.root, a.rel), line,
					fmt.Sprintf("caddy: lines: %s runs before allow_from, so outside requests reach it; put it inside a handle block to keep them out", f[0])}
				// A layer's app is checked once per image.
				if !slices.Contains(c.warns, w) {
					c.warns = append(c.warns, w)
				}
			}
			code := strings.Join(f, " ")
			depth += strings.Count(code, "{") - strings.Count(code, "}")
		}
	}
}
