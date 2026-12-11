package repo

import (
	"errors"
	"io/fs"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

type Plugin struct {
	Name        string
	Dir         string // empty for a plugin built into stead, whose files are in no repo
	FS          fs.FS
	Fragment    string
	Build       string
	AppSettings bool
	Secrets     []string
	Check       []string // units the boot check requires, or only wants without rollback
	Rollback    bool
	Packages    []string
	BuildChecks []string
	Probe       bool // the boot check polls the host_port of an app that sets the plugin's key
	apps        map[string]*App
}

type PluginUse struct {
	*Plugin
	On       bool
	Reason   string
	Settings any      // its value in image.yml's plugins, as YAML decodes it
	Secrets  []string // those of plugin.yml, then those of the settings' secrets key
}

type pluginFile struct {
	AppSettings bool     `yaml:"app_settings"`
	Secrets     []string `yaml:"secrets"`
	Check       []string `yaml:"check"`
	Rollback    *bool    `yaml:"rollback"`
	Packages    []string `yaml:"packages"`
	BuildChecks []string `yaml:"build_checks"`
	Probe       bool     `yaml:"probe"`
}

const builtInRoot = "built-in"

func (c *checker) plugin(name, rel string) *Plugin {
	c.only(rel, map[string]bool{"plugin.yml": file, "apps": dir, "templates": dir, "rootfs": dir, "Containerfile": file, "build.Containerfile": file})
	var f pluginFile
	if c.required(rel + "/plugin.yml") {
		c.load(rel+"/plugin.yml", &f)
	}
	fsys, _ := fs.Sub(c.fsys, rel)
	return &Plugin{Name: name, Dir: filepath.Join(c.root, rel), FS: fsys, Fragment: c.fragment(rel + "/Containerfile"), Build: c.fragment(rel + "/build.Containerfile"),
		AppSettings: f.AppSettings, Secrets: f.Secrets, Check: f.Check, Rollback: f.Rollback == nil || *f.Rollback,
		Packages: f.Packages, BuildChecks: f.BuildChecks, Probe: f.Probe}
}

func (c *checker) plugins() (all map[string]*Plugin, ok map[string]bool) {
	all, ok = map[string]*Plugin{}, map[string]bool{}
	appKeys := tags(reflect.TypeFor[single]())
	maps.Copy(appKeys, tags(reflect.TypeFor[pod]()))
	local := slices.Sorted(maps.Keys(c.folders("plugins")))
	// ponytail: a failure found after this in a built-in plugin's app names a path under the repo root; no built-in plugin holds an app.
	each := func(f func(n, rel string, builtIn bool)) {
		fsys, root := c.fsys, c.root
		c.fsys, c.root = c.builtIn, builtInRoot
		for _, n := range c.entries(".") {
			f(n, n, true)
		}
		c.fsys, c.root = fsys, root
		for _, n := range local {
			f(n, "plugins/"+n, false)
		}
	}
	each(func(n, rel string, builtIn bool) {
		before := len(c.fails)
		p := c.plugin(n, rel)
		switch {
		case builtIn:
			p.Dir = ""
		case all[n] != nil:
			c.fail(rel, 0, "a built-in plugin has this name")
			return
		}
		if appKeys[n] {
			c.fail(rel, 0, "an app key has this name")
		}
		all[n], ok[n] = p, len(c.fails) == before
	})
	c.appKeys, c.probes = map[string]bool{}, map[string]bool{}
	for n, p := range all {
		c.appKeys[n], c.probes[n] = p.AppSettings, p.Probe
	}
	// After the app keys are known, because a plugin's app may set them.
	each(func(n, rel string, builtIn bool) {
		if p := all[n]; builtIn == (p.Dir == "") {
			before := len(c.fails)
			p.apps = c.apps(rel + "/apps")
			ok[n] = ok[n] && len(c.fails) == before
		}
	})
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
		// A key with no value would neither turn the plugin on nor fail.
		if val.ShortTag() == "!!null" {
			c.fail(rel, key.Line, "%s: settings required", n)
		}
		// The probe is on host_port, which an app need not set.
		if c.probes[n] && !has(m, "host_port") {
			c.fail(rel, key.Line, "host_port: required, because %s is set", n)
		}
		var v any
		_ = val.Decode(&v) // a map or not, only the plugin's templates read it
		if a.Plugins == nil {
			a.Plugins, a.pluginKeys = map[string]any{}, map[string]*yaml.Node{}
		}
		a.Plugins[n], a.pluginKeys[n] = v, key
	}
}

func (c *checker) listed(img *Image, rel string, m *yaml.Node, all map[string]*Plugin, apps map[string]*App) map[string]*App {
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
		u := &PluginUse{Plugin: p, Settings: v, Secrets: p.Secrets}
		// The one settings key that stead reads: the secrets a host holds depend on the image.
		if s := at(val, "secrets"); s != nil {
			var more []string
			var te *yaml.TypeError
			if err := s.Decode(&more); errors.As(err, &te) {
				used := map[*yaml.Node]bool{}
				for _, e := range te.Errors {
					c.yamlFail(rel, m, used, e)
				}
			}
			u.Secrets = append(slices.Clone(p.Secrets), more...)
		}
		img.Plugins = append(img.Plugins, u)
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
	}
	maps.Copy(out, apps)
	return out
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
	}
}
