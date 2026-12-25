// Package repo reads a stead repo and checks it against the format in openspec/specs.
package repo

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/xeome/stead/internal/plugins"
)

// Line is 0 for a layout fault that has no line.
type Failure struct {
	Path string
	Line int
	Msg  string
}

func (f Failure) String() string {
	if f.Line == 0 {
		return f.Path + ": " + f.Msg
	}
	return fmt.Sprintf("%s:%d: %s", f.Path, f.Line, f.Msg)
}

type checker struct {
	root    string
	fsys    fs.FS
	builtIn fs.FS
	fails   []Failure
	appKeys map[string]bool
	probes  map[string]bool

	warnings         []Failure
	updatesUnchecked bool
}

func (c *checker) fail(rel string, line int, format string, a ...any) {
	c.fails = append(c.fails, Failure{filepath.Join(c.root, rel), line, fmt.Sprintf(format, a...)})
}

// Load fills it even when it reports failures.
type Repo struct {
	Images     map[string]*Image
	Hosts      map[string]*Host
	Apps       []*App   // one per app file, also those that no image uses, but none of a built-in plugin
	EditorKeys []string // stead.yml's editor_keys
	Warnings   []Failure
	// True when systemd-analyze is not on PATH.
	UpdatesUnchecked bool
}

type Layer struct{ Name, Dir, Fragment string }

// OK is false when the image, one of its apps or a layer it imports failed a check.
type Image struct {
	Name, Dir string
	Address   string
	Fedora    int
	Update    string // a systemd OnCalendar value, or empty
	Fragment  string
	DataRoot  string
	Subnet    string
	Layers    []Layer // in import order
	Apps      []*App
	Plugins   []*PluginUse
	OK        bool
	Public    bool
}

func (img *Image) ListsSecret(name string) bool {
	for _, a := range img.Apps {
		for _, c := range a.Containers {
			if slices.ContainsFunc(c.Secrets, func(entry string) bool {
				file, _, _, _ := FileSecret(entry)
				return file == name
			}) {
				return true
			}
		}
	}
	return slices.ContainsFunc(img.Plugins, func(u *PluginUse) bool { return u.On && slices.Contains(u.Secrets, name) })
}

// OK is false when the host or its image failed a check.
type Host struct {
	Name, Dir, Image, Hostname string
	SSHHostKey                 string // "ssh-ed25519 <key>", without the comment; empty when host.yml has none or a bad one
	Secrets                    []*Secret
	OK                         bool
	// Of stead.yml and host.yml. While there are any, the recipient check does not run.
	Faults []Failure
}

type App struct {
	Name                    string
	File                    string
	Data                    []byte // what File held when it was parsed, so what Line and Column of its Containers point into
	Dir                     string // apps/<name>/, the source of config volumes; it need not exist
	FS                      fs.FS
	Pod                     bool
	Port, HostPort          int
	Publish                 []string
	OwnNetwork, HostNetwork bool // network: own, network: host
	Rollback, Autostart     bool
	Containers              []Container // one, unless Pod
	Plugins                 map[string]any
	hostPorts               []hostPort
	rel                     string
	pluginKeys              map[string]*yaml.Node
}

type hostPort struct {
	port  int
	proto string
}

// empty skips that check. The failures are not sorted.
func Load(root, wantVersion string) (*Repo, []Failure) {
	return LoadWith(root, wantVersion, plugins.Files)
}

func LoadWith(root, wantVersion string, builtIn fs.FS) (*Repo, []Failure) {
	if fi, err := os.Stat(root); err == nil && !fi.IsDir() {
		return &Repo{}, []Failure{{root, 0, "not a folder"}}
	}
	c := &checker{root: root, fsys: os.DirFS(cmp.Or(root, ".")), builtIn: builtIn}
	r := c.check(wantVersion)
	r.UpdatesUnchecked = c.updatesUnchecked
	r.Warnings = c.warnings
	return r, c.fails
}

func Sort(fails []Failure) {
	slices.SortStableFunc(fails, func(a, b Failure) int {
		return cmp.Or(strings.Compare(a.Path, b.Path), cmp.Compare(a.Line, b.Line))
	})
}

const (
	file = false
	dir  = true
)

func (c *checker) kind(rel string) (exists, isDir bool) {
	fi, err := fs.Stat(c.fsys, rel)
	return err == nil, err == nil && fi.IsDir()
}

func (c *checker) entries(rel string) []string {
	des, err := fs.ReadDir(c.fsys, rel)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		c.fail(rel, 0, "%v", err)
	}
	var names []string
	for _, de := range des {
		if !strings.HasPrefix(de.Name(), ".") {
			names = append(names, de.Name())
		}
	}
	return names
}

func (c *checker) only(rel string, allowed map[string]bool) {
	for _, n := range c.entries(rel) {
		p := rel + "/" + n
		wantDir, ok := allowed[n]
		_, isDir := c.kind(p)
		switch {
		case !ok:
			c.fail(p, 0, "unexpected entry")
		case wantDir && !isDir:
			c.fail(p, 0, "not a folder")
		case !wantDir && isDir:
			c.fail(p, 0, "not a file")
		}
	}
}

func (c *checker) folders(rel string) map[string]bool {
	if exists, isDir := c.kind(rel); exists && !isDir {
		c.fail(rel, 0, "not a folder")
		return nil
	}
	out := map[string]bool{}
	for _, n := range c.entries(rel) {
		if _, isDir := c.kind(rel + "/" + n); isDir {
			out[n] = true
		} else {
			c.fail(rel+"/"+n, 0, "not a folder")
		}
	}
	return out
}

func (c *checker) fragment(rel string) string {
	if exists, isDir := c.kind(rel); !exists || isDir {
		return ""
	}
	b, err := fs.ReadFile(c.fsys, rel)
	if err != nil {
		c.fail(rel, 0, "%v", err)
	}
	return string(b)
}

func (c *checker) required(rel string) bool {
	exists, isDir := c.kind(rel)
	if !exists {
		c.fail(rel, 0, "missing")
	}
	return exists && !isDir
}

func (c *checker) check(wantVersion string) *Repo {
	layers, images, hosts := c.folders("layers"), c.folders("images"), c.folders("hosts")
	secrets := slices.ContainsFunc(slices.Sorted(maps.Keys(hosts)), func(h string) bool {
		exists, _ := c.kind("hosts/" + h + "/secrets")
		return exists
	})
	var editors []string
	var steadFaults []Failure
	steadOK := false
	if c.required("stead.yml") {
		n := len(c.fails)
		editors = c.steadFile(wantVersion, secrets)
		steadFaults = slices.Clone(c.fails[n:])
		steadOK = len(steadFaults) == 0
	} else if _, isDir := c.kind("stead.yml"); isDir {
		c.fail("stead.yml", 0, "not a file")
	}
	r := &Repo{Images: map[string]*Image{}, Hosts: map[string]*Host{}, EditorKeys: editors}

	add := func(apps map[string]*App) map[string]*App {
		r.Apps = slices.AppendSeq(r.Apps, maps.Values(apps))
		return apps
	}
	all, pluginOK := c.plugins()
	for _, p := range all {
		if p.Dir != "" {
			add(p.apps)
		}
	}
	layerApps := map[string]map[string]*App{}
	layerOK := map[string]bool{}
	for _, l := range slices.Sorted(maps.Keys(layers)) {
		n := len(c.fails)
		rel := "layers/" + l
		c.only(rel, map[string]bool{"apps": dir, "rootfs": dir, "Containerfile": file})
		layerApps[l] = add(c.apps(rel + "/apps"))
		layerOK[l] = len(c.fails) == n
	}
	for _, i := range slices.Sorted(maps.Keys(images)) {
		n := len(c.fails)
		rel := "images/" + i
		if !imageDirRe.MatchString(i) {
			c.fail(rel, 0, "image folder name: want lowercase letters and digits, with only ., _, __ or dashes between them")
		}
		c.only(rel, map[string]bool{"image.yml": file, "apps": dir, "rootfs": dir, "Containerfile": file})
		var f imageFile
		m := emptyMap
		if c.required(rel + "/image.yml") {
			m = c.imageFile(rel+"/image.yml", &f)
		}
		img := &Image{Name: i, Dir: filepath.Join(c.root, rel), Address: f.Address, Fedora: f.Fedora, Update: f.Update,
			Fragment: c.fragment(rel + "/Containerfile"), DataRoot: cmp.Or(f.DataRoot, "/var/lib/stead"), Subnet: f.Subnet, Public: f.Public}
		c.compose(img, rel+"/image.yml", m, &f, layers, layerApps, add(c.apps(rel+"/apps")), all)
		img.OK = len(c.fails) == n
		for _, l := range img.Layers {
			img.OK = img.OK && layerOK[l.Name]
		}
		for _, u := range img.Plugins {
			img.OK = img.OK && pluginOK[u.Name]
		}
		r.Images[i] = img
	}
	for _, h := range slices.Sorted(maps.Keys(hosts)) {
		n := len(c.fails)
		rel := "hosts/" + h
		if !hostDirRe.MatchString(h) {
			c.fail(rel, 0, "host folder name: want letters, digits, _, . and -, starting with a letter, digit or _, at most 128 characters")
		}
		c.only(rel, map[string]bool{"host.yml": file, "rootfs": dir, "secrets": dir})
		host := &Host{Name: h, Dir: filepath.Join(c.root, rel)}
		secrets, secretsDir := c.kind(rel + "/secrets")
		hostOK := false
		host.Faults = steadFaults
		if c.required(rel + "/host.yml") {
			m := len(c.fails)
			f := c.hostFile(rel+"/host.yml", images, secrets)
			host.Image, host.Hostname = f.Image, f.Hostname
			host.SSHHostKey, _ = sshKey(f.SSHKey)
			host.Faults = append(slices.Clone(steadFaults), c.fails[m:]...)
			hostOK = len(c.fails) == m
		}
		// A plaintext secret is reported even beside other faults.
		if secretsDir {
			host.Secrets = c.secrets(rel + "/secrets")
		}
		if hostOK && steadOK {
			c.recipients(host, editors)
		}
		img := r.Images[host.Image]
		host.OK = len(c.fails) == n && img != nil && img.OK
		if host.OK {
			c.hostSecrets(host, img, rel+"/host.yml")
			host.OK = len(c.fails) == n
		}
		r.Hosts[h] = host
	}
	return r
}

func (c *checker) apps(rel string) map[string]*App {
	if _, isDir := c.kind(rel); !isDir {
		return nil // a file here already failed as not a folder
	}
	names := c.entries(rel)
	files := map[string]bool{}
	for _, n := range names {
		if name, ok := strings.CutSuffix(n, ".yml"); ok {
			if _, isDir := c.kind(rel + "/" + n); !isDir {
				files[name] = true
			}
		}
	}
	apps := map[string]*App{}
	for _, n := range names {
		p := rel + "/" + n
		_, isDir := c.kind(p)
		switch name, isYml := strings.CutSuffix(n, ".yml"); {
		case isDir && files[n]:
		case isDir && isYml:
			c.fail(p, 0, "not a file")
		case isDir:
			c.fail(p, 0, "no %s.yml beside it", n)
		case isYml:
			if !nameRe.MatchString(name) {
				c.fail(p, 0, "app name: %s", nameWant)
			}
			apps[name] = c.appFile(p, name)
		default:
			c.fail(p, 0, "unexpected entry")
		}
	}
	return apps
}

func (c *checker) compose(img *Image, rel string, m *yaml.Node, f *imageFile, layers map[string]bool, layerApps map[string]map[string]*App, own map[string]*App, all map[string]*Plugin) {
	imports := f.Imports
	line := keyLine(m, "imports")
	apps := map[string]*App{}
	from := map[string]string{}
	seen := map[string]bool{}
	for i, l := range imports {
		at := lineOf(at(m, "imports", i), line)
		switch {
		case seen[l]:
			c.fail(rel, at, "imports: %s is named twice", l)
			continue
		case !layers[l]:
			c.fail(rel, at, "imports: no layer named %s", l)
			continue
		}
		seen[l] = true
		img.Layers = append(img.Layers, Layer{l, filepath.Join(c.root, "layers", l), c.fragment("layers/" + l + "/Containerfile")})
		for _, a := range slices.Sorted(maps.Keys(layerApps[l])) {
			if prev, ok := from[a]; ok {
				c.fail(rel, line, "image %s: layers %s and %s both hold app %s", img.Name, prev, l, a)
				continue
			}
			from[a] = l
			apps[a] = layerApps[l][a]
		}
	}
	maps.Copy(apps, own)
	apps = c.listed(img, rel, m, all, apps)
	used := map[hostPort]string{}
	told := map[string]bool{}
	for _, n := range slices.Sorted(maps.Keys(apps)) {
		a := apps[n]
		img.Apps = append(img.Apps, a)
		for _, hp := range a.hostPorts {
			prev, ok := used[hp]
			if !ok {
				used[hp] = n
				continue
			}
			if told[prev+" "+n] {
				continue
			}
			told[prev+" "+n] = true
			if prev == n {
				c.fail(rel, line, "image %s: app %s uses host port %d/%s twice", img.Name, n, hp.port, hp.proto)
			} else {
				c.fail(rel, line, "image %s: apps %s and %s both use host port %d/%s", img.Name, prev, n, hp.port, hp.proto)
			}
		}
	}
	c.appsListed(img)
}

// emptyMap stands in for a file with no keys, so every key is missing at line 1.
var emptyMap = &yaml.Node{Kind: yaml.MappingNode, Line: 1}

func (c *checker) load(rel string, v any) *yaml.Node {
	return c.loadAs(rel, func(*yaml.Node, []byte) any { return v })
}

func empty(doc *yaml.Node) bool {
	return len(doc.Content) == 0 || doc.Content[0].Kind == yaml.ScalarNode && doc.Content[0].Tag == "!!null"
}

func (c *checker) loadAs(rel string, pick func(m *yaml.Node, data []byte) any) *yaml.Node {
	b, err := fs.ReadFile(c.fsys, rel)
	if err != nil {
		c.fail(rel, 0, "%v", err)
		return nil
	}
	docs := yaml.NewDecoder(bytes.NewReader(b))
	var doc, next yaml.Node
	if err := docs.Decode(&doc); err != nil && !errors.Is(err, io.EOF) {
		c.yamlFail(rel, nil, nil, strings.TrimPrefix(err.Error(), "yaml: "))
		return nil
	}
	switch err := docs.Decode(&next); {
	case errors.Is(err, io.EOF):
	case err != nil:
		c.yamlFail(rel, nil, nil, strings.TrimPrefix(err.Error(), "yaml: "))
		return nil
	case !empty(&next):
		c.fail(rel, next.Line, "more than one document")
	}
	if empty(&doc) {
		return emptyMap
	}
	m := doc.Content[0]
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	var te *yaml.TypeError
	used := map[*yaml.Node]bool{}
	switch err := dec.Decode(pick(m, b)); {
	case err == nil, errors.Is(err, io.EOF):
	case errors.As(err, &te):
		for _, e := range te.Errors {
			if !c.pluginKey(e) {
				c.yamlFail(rel, m, used, e)
			}
		}
	default:
		c.yamlFail(rel, m, used, err.Error())
	}
	if m.Kind != yaml.MappingNode {
		return nil
	}
	return m
}

var (
	lineRe    = regexp.MustCompile(`^line (\d+): (.*)$`)
	unknownRe = regexp.MustCompile(`^field (\S+) not found in type (\S+)$`)
	typeRe    = regexp.MustCompile(`^cannot unmarshal !!(\w+) (?:\x60(.*)\x60 )?into (\S+)$`)
)

// elsewhere maps the pod and member types, as a decoder error names them.
var elsewhere = map[string]struct {
	keys map[string]bool
	msg  string
}{
	reflect.TypeFor[pod]().String():       {tags(reflect.TypeFor[Container]()), "set on each member, not on the pod"},
	reflect.TypeFor[Container]().String(): {tags(reflect.TypeFor[pod]()), "set on the pod, not on a member"},
}

func tags(t reflect.Type) map[string]bool {
	out := map[string]bool{}
	for i := range t.NumField() {
		name, opt, _ := strings.Cut(t.Field(i).Tag.Get("yaml"), ",")
		if opt == "inline" {
			maps.Copy(out, tags(t.Field(i).Type))
		} else {
			out[name] = true
		}
	}
	return out
}

func (c *checker) yamlFail(rel string, m *yaml.Node, used map[*yaml.Node]bool, e string) {
	line := 1
	if s := lineRe.FindStringSubmatch(e); s != nil {
		line, _ = strconv.Atoi(s[1])
		e = s[2]
	}
	if s := unknownRe.FindStringSubmatch(e); s != nil {
		msg := "unknown key"
		if other := elsewhere[s[2]]; other.keys[s[1]] {
			msg = other.msg
		}
		e = s[1] + ": " + msg
	} else if s := typeRe.FindStringSubmatch(e); s != nil {
		got := map[string]string{"seq": "a list", "map": "a map"}[s[1]]
		if got == "" {
			got = strconv.Quote(s[2])
		}
		kind := map[string]yaml.Kind{"seq": yaml.SequenceNode, "map": yaml.MappingNode}[s[1]]
		if kind == 0 {
			kind = yaml.ScalarNode
		}
		e = fmt.Sprintf("%s: want %s, got %s", keyAtLine(m, line, kind, s[2], used), wantType(s[3]), got)
	}
	c.fail(rel, line, "%s", e)
}

func wantType(goType string) string {
	switch {
	case goType == "string":
		return "a string"
	case goType == "int":
		return "a whole number"
	case goType == "float64":
		return "a number"
	case goType == "bool":
		return "true or false"
	case strings.HasPrefix(goType, "[]"):
		return "a list"
	}
	return "a map"
}

func keyAtLine(n *yaml.Node, line int, kind yaml.Kind, value string, used map[*yaml.Node]bool) string {
	var walk func(n *yaml.Node, key string) string
	walk = func(n *yaml.Node, key string) string {
		for i, ch := range n.Content {
			k := key
			if n.Kind == yaml.MappingNode {
				if i%2 == 0 {
					continue
				}
				k = n.Content[i-1].Value
			}
			if found := walk(ch, k); found != "" {
				return found
			}
		}
		if n.Line == line && n.Kind == kind && key != "" && !used[n] && (value == "" || shown(n.Value) == value) {
			used[n] = true
			return key
		}
		return ""
	}
	if n != nil {
		if found := walk(n, ""); found != "" {
			return found
		}
	}
	return "value"
}

// As the decoder's type error shows it.
func shown(v string) string {
	if len(v) > 10 {
		return v[:7] + "..."
	}
	return v
}

func at(n *yaml.Node, path ...any) *yaml.Node {
	for _, p := range path {
		if n == nil {
			return nil
		}
		switch p := p.(type) {
		case string:
			k, v := pair(n, p)
			if k == nil {
				return nil
			}
			n = v
		case int:
			if n.Kind != yaml.SequenceNode || p >= len(n.Content) {
				return nil
			}
			n = n.Content[p]
		}
	}
	return n
}

func pair(m *yaml.Node, k string) (key, val *yaml.Node) {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil, nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == k {
			return m.Content[i], m.Content[i+1]
		}
	}
	return nil, nil
}

func lineOf(n *yaml.Node, fallback int) int {
	if n == nil {
		return fallback
	}
	return n.Line
}

func keyLine(m *yaml.Node, k string) int {
	key, _ := pair(m, k)
	return lineOf(key, 1)
}

func has(m *yaml.Node, k string) bool {
	_, v := pair(m, k)
	return v != nil && v.Tag != "!!null"
}

func (c *checker) require(rel string, m *yaml.Node, line int, keys ...string) {
	for _, k := range keys {
		if !has(m, k) {
			c.fail(rel, line, "%s: required", k)
		}
	}
}
