package render

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"text/template"

	"github.com/xeome/stead/internal/hostfiles"
	"github.com/xeome/stead/internal/repo"
)

type Entry struct {
	Data []byte
	Mode fs.FileMode
	Link string
	src  string
}

// Tree keys are paths relative to the image root, with no leading slash.
type Tree map[string]Entry

const (
	units    = "usr/share/containers/systemd/"
	keyfiles = "etc/NetworkManager/system-connections/"
)

func Write(t Tree, dir string) error {
	for _, p := range slices.Sorted(maps.Keys(t)) {
		e, dst := t[p], filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		for d := path.Dir(p); d != "."; d = path.Dir(d) { // MkdirAll's mode passes through the umask
			if err := os.Chmod(filepath.Join(dir, d), 0o755); err != nil {
				return err
			}
		}
		if e.Link != "" {
			if err := os.Symlink(e.Link, dst); err != nil {
				return err
			}
			continue
		}
		if err := os.WriteFile(dst, e.Data, e.Mode); err != nil {
			return err
		}
		if err := os.Chmod(dst, e.Mode); err != nil { // WriteFile's mode passes through the umask
			return err
		}
	}
	return nil
}

type Level struct {
	Name     string
	Tree     Tree
	Fragment string // Containerfile text that runs after the level's files; empty when the level has none
	Build    string // Containerfile text that comes before the final FROM; empty when a plugin has no build.Containerfile
}

// A later level replaces the paths of an earlier one. The image must have
// loaded OK. pin returns the digest, such as sha256:…, of a fully qualified
// image reference with its tag.
func Image(r *repo.Repo, name string, pin func(ref string) (string, error)) ([]Level, []repo.Failure) {
	img := r.Images[name]
	b := build(img, pin)
	levels := append(b.plugins, b.layers...)
	return append(levels, Level{Name: "image " + name, Tree: b.tree, Fragment: img.Fragment}), b.fails
}

// The host must have loaded OK.
func Host(r *repo.Repo, name string) (Tree, []repo.Failure) {
	h := r.Hosts[name]
	// The paths that an image generates do not depend on the digests.
	img := build(r.Images[h.Image], func(string) (string, error) { return "", nil })
	if len(img.fails) > 0 {
		return nil, img.fails
	}
	b := &builder{dir: h.Dir, tree: Tree{}, gen: img.gen}
	b.add("etc/hostname", "the hostname", []byte(h.Hostname+"\n"), 0o644)
	for _, s := range h.Secrets {
		data, err := os.ReadFile(s.Path)
		if err != nil {
			b.fail(h.Dir, "%v", err)
			continue
		}
		b.add("usr/share/stead/secrets/"+s.Name, "host "+name+"'s secrets", data, 0o644)
	}
	b.overlay(b.tree, b.folder(filepath.Join(h.Dir, "rootfs")), "host "+name)
	return b.tree, b.fails
}

func Check(r *repo.Repo) []repo.Failure {
	pin := func(string) (string, error) { return "sha256:" + strings.Repeat("0", 64), nil }
	var fails []repo.Failure
	bad := map[string]bool{}
	for _, n := range slices.Sorted(maps.Keys(r.Images)) {
		if r.Images[n].OK {
			_, f := Image(r, n, pin)
			fails = append(fails, f...)
			bad[n] = len(f) > 0
		}
	}
	for _, n := range slices.Sorted(maps.Keys(r.Hosts)) {
		if h := r.Hosts[n]; h.OK && !bad[h.Image] {
			_, f := Host(r, n)
			fails = append(fails, f...)
		}
	}
	return fails
}

type builder struct {
	dir     string
	tree    Tree
	layers  []Level
	plugins []Level
	gen     map[string]string
	names   map[string]string
	fails   []repo.Failure
}

func (b *builder) fail(path, format string, a ...any) {
	b.fails = append(b.fails, repo.Failure{Path: path, Msg: fmt.Sprintf(format, a...)})
}

func (b *builder) add(p, who string, data []byte, mode fs.FileMode) {
	b.addEntry(p, who, Entry{Data: data, Mode: mode})
}

func (b *builder) addEntry(p, who string, e Entry) {
	if prev, ok := b.gen[p]; ok {
		b.fail(b.dir, "%s: generated for both %s and %s", p, prev, who)
		return
	}
	b.gen[p], b.tree[p] = who, e
}

func (b *builder) name(n, who string) bool {
	if prev, ok := b.names[n]; ok {
		b.fail(b.dir, "%s and %s both take the name %s", prev, who, n)
		return false
	}
	b.names[n] = who
	return true
}

// Quadlet names the service x.service for x.container, and x-pod.service and
// x-network.service for the other kinds.
func (b *builder) unit(file, who, text string) {
	n, kind, _ := strings.Cut(file, ".")
	if kind != "container" {
		n += "-" + kind
	}
	if !b.name(n, who) {
		return
	}
	b.add(units+file, who, []byte(text), 0o644)
	if kind == "container" {
		b.addEntry("usr/lib/bootc/bound-images.d/"+file, who, Entry{Link: "/" + units + file})
	}
}

func (b *builder) folder(root string) Tree { return b.files(os.DirFS(root), root) }

func (b *builder) files(fsys fs.FS, root string) Tree {
	t := Tree{}
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == "." && errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if d.IsDir() {
			return nil
		}
		e := Entry{Mode: 0o644, src: filepath.Join(root, p)}
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			if e.Link, err = fs.ReadLink(fsys, p); err != nil {
				return err
			}
		case d.Type().IsRegular():
			if e.Data, err = fs.ReadFile(fsys, p); err != nil {
				return err
			}
			if info, err := d.Info(); err != nil {
				return err
			} else if info.Mode()&0o111 != 0 {
				e.Mode = 0o755
			}
		default:
			return fmt.Errorf("%s: neither a file nor a symlink", e.src)
		}
		t[p] = e
		return nil
	})
	if err != nil {
		b.fail(root, "%v", err)
	}
	return t
}

// ponytail: a file where another source has a folder is not caught here; Write fails on it.
func (b *builder) overlay(dst, files Tree, who string) {
	for _, p := range slices.Sorted(maps.Keys(files)) {
		e := files[p]
		if _, ok := b.gen[p]; ok && strings.HasPrefix(p, "usr/") {
			b.fail(e.src, "stead generates this file for %s", who)
			continue
		}
		if e.Link == "" && strings.HasPrefix(p, keyfiles) {
			e.Mode = 0o600
		}
		dst[p] = e
	}
}

type bootCheck struct {
	Units  []string
	URLs   []probe
	Wanted bool
}

// Want is a bash pattern for the HTTP status that passes.
type probe struct{ URL, Want string }

// Podman keeps a network that exists as it is, so a changed unit needs the network made again.
const netFresh = "NetworkDeleteOnStop=true"

func build(img *repo.Image, pin func(string) (string, error)) *builder {
	b := &builder{dir: img.Dir, tree: Tree{}, gen: map[string]string{}, names: map[string]string{}}
	// They go into the image beside the tree, so a rootfs/ file must not take their place.
	// With an update time, so that the timer's path is taken in every image: a
	// rootfs/ timer there would run beside a report that says the timer is off.
	for _, p := range hostfiles.Paths(hostfiles.Settings{Update: "daily"}) {
		b.gen[p] = "the host files"
	}
	shared := []string{"NetworkName=stead", "InterfaceName=stead0", netFresh}
	if img.Subnet != "" {
		shared = append(shared, "Subnet="+img.Subnet)
	}
	b.unit("stead.network", "the shared network", unitText(section{"Network", shared}))

	dataDirs := map[string]bool{}
	required, wanted := bootCheck{}, bootCheck{Wanted: true}
	var after []string
	for _, a := range img.Apps {
		who := "app " + a.Name
		if a.Pod {
			who = "pod " + a.Name
		}
		// Podman joins networks and publishes ports on the pod, not on its members.
		outside := []string{"Network=stead.network"}
		switch {
		case a.HostNetwork:
			outside[0] = "Network=host"
		case a.OwnNetwork:
			outside[0] = "Network=" + a.Name + ".network"
			// The shared network starts first, so that it always takes its subnet.
			b.unit(a.Name+".network", who+"'s network", unitText(
				section{"Unit", []string{"Wants=stead-network.service", "After=stead-network.service"}},
				section{"Network", []string{"NetworkName=" + a.Name, "Options=isolate=strict", "InterfaceName=st-" + a.Name, netFresh}}))
		}
		if a.HostPort != 0 && !a.HostNetwork {
			outside = append(outside, fmt.Sprintf("PublishPort=127.0.0.1:%d:%d", a.HostPort, a.Port))
		}
		for _, p := range a.Publish {
			outside = append(outside, "PublishPort="+p)
		}
		var install []string
		restart := "Restart=on-failure"
		if a.Autostart {
			install, restart = []string{"WantedBy=multi-user.target"}, "Restart=always"
		}
		service := []string{restart, "RestartSec=10", "LockPersonality=true", "RestrictRealtime=true", "RestrictSUIDSGID=true"}
		var services []string
		var urls []probe
		if a.Pod {
			b.name(a.Name+"-infra", who+"'s infra container")
			// The size that Podman gives a pod by itself, 1024, leaves out a user such as nobody, 65534.
			pod := append([]string{"PodName=" + a.Name, "UserNS=auto:size=65536"}, outside...)
			b.unit(a.Name+".pod", who, unitText(section{"Pod", pod},
				section{"Service", service}, section{"Install", install}))
			services, install = []string{a.Name + "-pod.service"}, nil // the pod's service starts its members
		}
		dataDirs[path.Join(img.DataRoot, a.Name)] = true
		for _, c := range a.Containers {
			name, cwho := a.Name, who
			if a.Pod {
				name, cwho = a.Name+"-"+c.Name, who+"'s member "+c.Name
			}
			ref, err := pinned(c.Image, pin)
			if _, tag, digest := repo.ParseImage(c.Image); digest != "" {
				// The digest of the app file ships, so this only asks whether the registry still has it.
				if _, err = pin(ref); err != nil && gone(err) {
					fix := "run stead update " + a.Name
					if tag == "" {
						fix = "write a tag or another digest in the app file"
					}
					err = fmt.Errorf("%w; the registry does not have this digest: %s", err, fix)
				}
			}
			if err != nil {
				b.fail(a.File, "image: cannot pin %s: %v", c.Image, err)
			}
			var unit []string
			if len(c.Secrets) > 0 {
				unit = []string{"Requires=stead-secrets.service", "After=stead-secrets.service"}
			}
			k := []string{"ContainerName=" + name, "Image=" + ref, "Pull=never",
				"GlobalArgs=--storage-opt=additionalimagestore=/usr/lib/bootc/storage"}
			switch {
			case a.Pod:
				k = append(k, "Pod="+a.Name+".pod")
			case c.HostRoot:
				k = append(k, "UserNS=host")
			default:
				k = append(k, "UserNS=auto")
			}
			k = append(k, "NoNewPrivileges=true")
			// Podman refuses to add ALL and drop ALL together.
			if !slices.Contains(c.CapAdd, "ALL") {
				k = append(k, "DropCapability=ALL")
			}
			k = append(k, "HealthCmd=none", "Memory="+c.Memory)
			if c.Cpus != 0 {
				k = append(k, "PodmanArgs=--cpus="+strconv.FormatFloat(c.Cpus, 'f', -1, 64))
			}
			// Podman reads an env file byte for byte; a unit's Environment= line needs escapes.
			if len(c.Env) > 0 {
				var env strings.Builder
				for _, key := range slices.Sorted(maps.Keys(c.Env)) {
					env.WriteString(key + "=" + c.Env[key] + "\n")
				}
				file := "usr/share/stead/env/" + name + ".env"
				b.add(file, cwho+"'s env", []byte(env.String()), 0o644)
				k = append(k, "EnvironmentFile=/"+file)
			}
			for _, s := range c.Secrets {
				if _, _, _, ok := repo.FileSecret(s); !ok {
					k = append(k, "EnvironmentFile=/run/stead/secrets/"+s+".env")
				}
			}
			for _, s := range c.Secrets {
				if file, key, target, ok := repo.FileSecret(s); ok {
					k = append(k, "Secret=stead-"+file+"_"+key+",type=mount,target="+target)
				}
			}
			for _, v := range c.Volumes {
				mount, dataDir := volume(img.DataRoot, a.Name, v)
				k = append(k, "Volume="+mount)
				if dataDir != "" {
					dataDirs[dataDir] = true
				}
			}
			if !a.Pod {
				k = append(k, outside...)
			}
			if c.Command != "" {
				k = append(k, "Exec="+literal(c.Command))
			}
			if c.User != "" {
				k = append(k, "User="+c.User)
			}
			for _, v := range c.CapAdd {
				k = append(k, "AddCapability="+v)
			}
			for _, v := range c.Tmpfs {
				k = append(k, "Tmpfs="+literal(v))
			}
			b.unit(name+".container", cwho, unitText(
				section{"Unit", append(unit, c.Quadlet.Unit...)},
				section{"Container", append(k, c.Quadlet.Container...)},
				section{"Service", append(service, c.Quadlet.Service...)},
				section{"Install", install}))
			services = append(services, name+".service")
			if c.Health != "" {
				urls = append(urls, probe{c.Health, "2??"})
			}
		}
		// The plugin answers for the app, so any answer short of a server error means the app is up.
		if len(urls) == 0 {
			for _, u := range img.Plugins {
				if u.On && u.Probe && a.Plugins[u.Name] != nil {
					urls = append(urls, probe{fmt.Sprintf("http://127.0.0.1:%d/", a.HostPort), "[1-4]??"})
				}
			}
		}
		config := b.files(a.FS, a.Dir)
		for _, p := range slices.Sorted(maps.Keys(config)) {
			b.addEntry(path.Join("usr/share/stead/apps", a.Name, p), who, config[p])
		}
		if a.Autostart {
			after = append(after, services...)
			check := &required
			if !a.Rollback {
				check = &wanted
			}
			check.Units, check.URLs = append(check.Units, services...), append(check.URLs, urls...)
		}
	}

	for _, u := range img.Plugins {
		if !u.On {
			continue
		}
		after = append(after, u.Check...)
		check := &required
		if !u.Rollback {
			check = &wanted
		}
		check.Units = append(check.Units, u.Check...)
		data := templateData(img, u)
		stage, _ := b.execute(img, u, "build.Containerfile", "build.Containerfile", u.Build, data, pin)
		if stage = strings.Trim(stage, "\n"); stage != "" {
			stage += "\n"
		}
		level := b.templates(img, u, data, pin)
		rootfs, _ := fs.Sub(u.FS, "rootfs")
		b.overlay(level, b.files(rootfs, filepath.Join(u.Dir, "rootfs")), "image "+img.Name)
		if len(level) > 0 || u.Fragment != "" || stage != "" {
			b.plugins = append(b.plugins, Level{"plugin " + u.Name, level, u.Fragment, stage})
		}
	}

	var tmpfiles strings.Builder
	for _, d := range slices.Sorted(maps.Keys(dataDirs)) {
		fmt.Fprintf(&tmpfiles, "d %s 0755 root root -\n", d)
	}
	if tmpfiles.Len() > 0 {
		b.add("usr/lib/tmpfiles.d/stead-apps.conf", "the data folders", []byte(tmpfiles.String()), 0o644)
	}
	// A script with no units would still sleep, and add 60 s to every boot.
	if len(required.Units) > 0 {
		b.add("usr/lib/greenboot/check/required.d/50-stead-apps.sh", "the boot check", required.script(), 0o755)
	}
	if len(wanted.Units) > 0 {
		b.add("usr/lib/greenboot/check/wanted.d/50-stead-apps.sh", "the boot check", wanted.script(), 0o755)
	}

	if len(after) > 0 {
		b.add("usr/lib/systemd/system/greenboot-healthcheck.service.d/50-stead-apps.conf", "the boot check",
			[]byte(unitText(section{"Unit", []string{"After=" + strings.Join(after, " ")}})), 0o644)
	}

	layerOf := map[string]string{}
	for _, l := range img.Layers {
		files := b.folder(filepath.Join(l.Dir, "rootfs"))
		for p, e := range files {
			if prev, ok := layerOf[p]; ok {
				b.fail(e.src, "image %s: layers %s and %s both hold this file", img.Name, prev, l.Name)
				delete(files, p)
				continue
			}
			layerOf[p] = l.Name
		}
		level := Tree{}
		b.overlay(level, files, "image "+img.Name)
		b.layers = append(b.layers, Level{Name: "layer " + l.Name, Tree: level, Fragment: l.Fragment})
	}
	b.overlay(b.tree, b.folder(filepath.Join(img.Dir, "rootfs")), "image "+img.Name)
	return b
}

func templateData(img *repo.Image, u *repo.PluginUse) map[string]any {
	apps := []any{}
	for _, a := range img.Apps {
		app := map[string]any{"name": a.Name, "host_port": a.HostPort}
		maps.Copy(app, a.Plugins)
		apps = append(apps, app)
	}
	return map[string]any{
		"image":    map[string]any{"name": img.Name, "address": img.Address, "data_root": img.DataRoot},
		"settings": u.Settings,
		"apps":     apps,
	}
}

type failed string

func (f failed) Error() string { return string(f) }

// A fail call gives one failure per line of its message, at
// the image, because the message is about the image's settings and apps.
func (b *builder) execute(img *repo.Image, u *repo.PluginUse, p, name, text string, data any, pin func(string) (string, error)) (string, bool) {
	t, err := template.New(name).Option("missingkey=error").Funcs(template.FuncMap{
		"json": toJSON,
		"pin":  func(ref string) (string, error) { return pinned(ref, pin) },
		"fail": func(msg string) (string, error) { return "", failed(msg) },
	}).Parse(text)
	var rendered strings.Builder
	if err == nil {
		err = t.Execute(&rendered, data)
	}
	imageFile := filepath.Join(img.Dir, "image.yml")
	var msg failed
	switch {
	case err == nil:
		return rendered.String(), true
	case errors.As(err, &msg):
		if strings.Trim(string(msg), "\n") == "" {
			b.fail(imageFile, "plugin %s: %s: fail called with no message", u.Name, p)
		}
		for _, l := range strings.Split(string(msg), "\n") {
			// One line once: two files of a plugin may make the same check.
			if f := (repo.Failure{Path: imageFile, Msg: l}); l != "" && !slices.Contains(b.fails, f) {
				b.fails = append(b.fails, f)
			}
		}
	case u.Dir == "":
		b.fail(imageFile, "plugin %s: %s: %v", u.Name, p, err)
	default:
		b.fail(filepath.Join(u.Dir, p), "image %s: %v", img.Name, err)
	}
	return "", false
}

func (b *builder) templates(img *repo.Image, u *repo.PluginUse, data any, pin func(string) (string, error)) Tree {
	who := "plugin " + u.Name
	out := Tree{}
	err := fs.WalkDir(u.FS, "templates", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == "templates" && errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if d.IsDir() {
			return nil
		}
		src, dst := filepath.Join(u.Dir, p), strings.TrimPrefix(p, "templates/")
		text, err := fs.ReadFile(u.FS, p)
		if err != nil {
			b.fail(src, "image %s: %v", img.Name, err)
			return nil
		}
		rendered, ok := b.execute(img, u, p, dst, string(text), data, pin)
		if !ok {
			return nil
		}
		e := Entry{Data: []byte(rendered), Mode: 0o644}
		if info, err := d.Info(); err == nil && info.Mode()&0o111 != 0 {
			e.Mode = 0o755
		}
		if prev, ok := b.gen[dst]; ok {
			b.fail(b.dir, "%s: generated for both %s and %s", dst, prev, who)
			return nil
		}
		b.gen[dst], out[dst] = who, e
		return nil
	})
	if err != nil {
		b.fail(filepath.Join(u.Dir, "templates"), "image %s: %v", img.Name, err)
	}
	return out
}

// YAML decodes a map with a number, boolean or null key
// as map[any]any, which encoding/json rejects, so such keys become strings.
func toJSON(v any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	v, err := stringKeys(v, "")
	if err != nil {
		return "", err
	}
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return strings.TrimSuffix(buf.String(), "\n"), nil
}

// at is the path to v, "" only for the top value; an empty key is written as "".
func stringKeys(v any, at string) (any, error) {
	rv := reflect.ValueOf(v)
	if k := rv.Kind(); k != reflect.Map && k != reflect.Slice || rv.IsNil() {
		return v, nil
	}
	var err error
	if rv.Kind() == reflect.Slice {
		s := make([]any, rv.Len())
		for i := range s {
			if s[i], err = stringKeys(rv.Index(i).Interface(), at+"["+strconv.Itoa(i)+"]"); err != nil {
				return nil, err
			}
		}
		return s, nil
	}
	type entry struct {
		key string
		val reflect.Value
	}
	entries := make([]entry, 0, rv.Len())
	for it := rv.MapRange(); it.Next(); {
		s := "null"
		if k := it.Key().Interface(); k != nil {
			s = fmt.Sprint(k)
		}
		entries = append(entries, entry{s, it.Value()})
	}
	// Sorted, so the same collision is reported on every run.
	slices.SortFunc(entries, func(a, b entry) int { return strings.Compare(a.key, b.key) })
	m := make(map[string]any, len(entries))
	for _, e := range entries {
		if _, ok := m[e.key]; ok {
			where := at
			if where == "" {
				where = "the top map"
			}
			return nil, fmt.Errorf("json: two keys in %s both read as %q", where, e.key)
		}
		name := e.key
		if name == "" {
			name = `""`
		}
		if at != "" {
			name = at + "." + name
		}
		if m[e.key], err = stringKeys(e.val.Interface(), name); err != nil {
			return nil, err
		}
	}
	return m, nil
}

type section struct {
	name  string
	lines []string
}

func unitText(sections ...section) string {
	var out []string
	for _, s := range sections {
		if len(s.lines) > 0 {
			out = append(out, "["+s.name+"]\n"+strings.Join(s.lines, "\n")+"\n")
		}
	}
	return strings.Join(out, "\n")
}

// Quadlet copies these values into ExecStart=, where systemd expands $ and %.
func literal(s string) string { return strings.NewReplacer("$", "$$", "%", "%%").Replace(s) }

func volume(dataRoot, app, v string) (mount, dataDir string) {
	src, rest, _ := strings.Cut(v, ":")
	if sub, ok := under(src, "data"); ok {
		dataDir = path.Join(dataRoot, app, sub)
		target, ro, _ := strings.Cut(rest, ":")
		if ro != "" {
			return dataDir + ":" + target + ":ro,idmap", dataDir
		}
		return dataDir + ":" + target + ":idmap", dataDir
	}
	if sub, ok := under(src, "config"); ok {
		return path.Join("/usr/share/stead/apps", app, sub) + ":" + rest + ":ro", ""
	}
	return v, ""
}

func under(src, root string) (sub string, ok bool) {
	if src == root {
		return "", true
	}
	return strings.CutPrefix(src, root+"/")
}

// What skopeo prints for a manifest that a registry does not have. Harbor and
// registry.redhat.io send no "manifest unknown", and some registries only a 404
// (isManifestUnknownError in go.podman.io/image). For a failure before it asks
// for the manifest, such as of the login, skopeo says "fetching manifest".
var notFound = regexp.MustCompile(`(?i)reading manifest \S+ in \S+: (manifest unknown|unknown: .*not found|StatusCode: 404|error parsing HTTP 404)`)

// The errors of the mirrors come first, up to "]): ". They say nothing about the registry itself.
func gone(err error) bool {
	s := err.Error()
	return notFound.MatchString(s[strings.LastIndex(s, "]): ")+1:])
}

// The tag is dropped, because bootc prunes an image named repo:tag@digest.
func pinned(ref string, pin func(string) (string, error)) (string, error) {
	name, tag, digest := repo.ParseImage(ref)
	if digest == "" {
		var err error
		if digest, err = pin(name + tag); err != nil {
			return "", err
		}
	}
	return name + "@" + digest, nil
}

//go:embed bootcheck.sh.tmpl
var bootCheckText string

var bootCheckTmpl = template.Must(template.New("").Funcs(template.FuncMap{
	"sh": func(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" },
}).Parse(bootCheckText))

func (c bootCheck) script() []byte {
	var out strings.Builder
	if err := bootCheckTmpl.Execute(&out, c); err != nil {
		panic(err) // the template and its data are fixed in this file
	}
	return []byte(out.String())
}
