package repo

import (
	"cmp"
	"encoding/base64"
	"encoding/binary"
	"maps"
	"net/netip"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/xeome/stead/internal/plugins"
)

type steadFile struct {
	Version       string   `yaml:"version"`
	ReleaseBranch string   `yaml:"release_branch"`
	EditorKeys    []string `yaml:"editor_keys"`
}

type imageFile struct {
	Address  string   `yaml:"address"`
	Fedora   int      `yaml:"fedora"`
	Update   string   `yaml:"update"`
	DataRoot string   `yaml:"data_root"`
	Imports  []string `yaml:"imports"`
	Plugins  struct {
		Caddy  *plugins.Caddy `yaml:"caddy"`
		Others map[string]any `yaml:",inline"` // only the plugin's templates read them
	} `yaml:"plugins"`
	Registry string `yaml:"registry"`
	Network  string `yaml:"network"`
}

type hostFile struct {
	Image    string `yaml:"image"`
	Hostname string `yaml:"hostname"`
	SSHKey   string `yaml:"ssh_host_key"`
	TestHost bool   `yaml:"test_host"`
}

// host_root is a key of a member only so
// that its own check reports it in a pod.
type Container struct {
	Name     string            `yaml:"name"`
	Image    string            `yaml:"image"`
	Health   string            `yaml:"health"`
	Memory   string            `yaml:"memory"`
	Cpus     float64           `yaml:"cpus"`
	Volumes  []string          `yaml:"volumes"`
	Env      map[string]string `yaml:"env"`
	Secrets  []string          `yaml:"secrets"`
	Quadlet  Quadlet           `yaml:"quadlet"`
	HostRoot bool              `yaml:"host_root"`
}

type shared struct {
	HostPort  int      `yaml:"host_port"`
	Publish   []string `yaml:"publish"`
	Network   string   `yaml:"network"`
	Rollback  bool     `yaml:"rollback"`
	Autostart bool     `yaml:"autostart"`
}

type single struct {
	Container `yaml:",inline"`
	Port      int `yaml:"port"`
	shared    `yaml:",inline"`
}

type pod struct {
	shared     `yaml:",inline"`
	Port       int         `yaml:"port"`
	HostRoot   bool        `yaml:"host_root"`
	Containers []Container `yaml:"containers"`
}

type Quadlet struct {
	Unit      []string `yaml:"Unit"`
	Container []string `yaml:"Container"`
	Service   []string `yaml:"Service"`
}

const nameWant = "want lowercase letters, digits and dashes, starting with a letter or digit"

var (
	nameRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
	publishRe = regexp.MustCompile(`^(\[[0-9A-Fa-f:.]+\]|[0-9.]+):(\d+):(\d+)(?:/(tcp|udp|sctp))?$`)
	ageRe     = regexp.MustCompile(`^age1[0-9a-z]+$`)
	addressRe = regexp.MustCompile(`^[A-Za-z0-9.-]+(:[0-9]+)?(/[a-z0-9._-]+)+$`)
	volumeRe  = regexp.MustCompile(`^(?:data(?:/[^:]+)?:/[^:]*(?::ro)?|config(?:/[^:]+)?:/[^:]*|/[^:]*:/[^:]*(?::ro)?)$`)
)

func ValidName(s string) bool { return nameRe.MatchString(s) }

func (c *checker) steadFile(wantVersion string, secrets bool) (editorKeys []string) {
	const rel = "stead.yml"
	var s steadFile
	m := c.load(rel, &s)
	if m == nil {
		return nil
	}
	c.require(rel, m, 1, "version")
	// Without editor keys only the hosts could open a secret, and the recipient
	// check would call every editor recipient extra.
	if n := at(m, "editor_keys"); secrets && (n == nil || len(n.Content) == 0) {
		c.fail(rel, 0, "editor_keys: required, because hosts have secrets/")
	}
	if wantVersion != "" && has(m, "version") && s.Version != wantVersion {
		c.fail(rel, keyLine(m, "version"), "version: %s does not match stead %s", s.Version, wantVersion)
	}
	for i, k := range s.EditorKeys {
		if !ageRe.MatchString(k) {
			c.fail(rel, lineOf(at(m, "editor_keys", i), 1), "editor_keys: not an age recipient: %s", k)
		}
	}
	return s.EditorKeys
}

// RegistryHost reports whether the first part of an image address names a
// registry. By Docker's rule it does only when it holds "." or ":" or is
// localhost; otherwise the registry is docker.io.
func RegistryHost(part string) bool {
	return strings.ContainsAny(part, ".:") || part == "localhost"
}

func (c *checker) imageFile(rel string, img *imageFile) *yaml.Node {
	m := c.load(rel, img)
	if m == nil {
		return emptyMap
	}
	c.require(rel, m, 1, "address", "fedora")
	if host, _, _ := strings.Cut(img.Address, "/"); img.Address != "" && (!addressRe.MatchString(img.Address) || !RegistryHost(host)) {
		c.fail(rel, keyLine(m, "address"), "address: not registry/path: %s", img.Address)
	}
	if img.DataRoot != "" && !path.IsAbs(img.DataRoot) {
		c.fail(rel, keyLine(m, "data_root"), "data_root: not an absolute path: %s", img.DataRoot)
	}
	if img.Registry != "" && img.Registry != "public" {
		c.fail(rel, keyLine(m, "registry"), "registry: must be public, not %s", img.Registry)
	}
	if img.Network != "" {
		if p, err := netip.ParsePrefix(img.Network); err != nil || p != p.Masked() {
			c.fail(rel, keyLine(m, "network"), "network: not a subnet: %s", img.Network)
		}
	}
	return m
}

func (c *checker) hostFile(rel string, images map[string]bool, secrets bool) hostFile {
	var h hostFile
	m := c.load(rel, &h)
	if m == nil {
		return h
	}
	c.require(rel, m, 1, "image", "hostname")
	if h.Image != "" && !images[h.Image] {
		c.fail(rel, keyLine(m, "image"), "image: no image named %s", h.Image)
	}
	if secrets && !has(m, "ssh_host_key") {
		c.fail(rel, 1, "ssh_host_key: required, because the host has secrets/")
	}
	if _, ok := sshKey(h.SSHKey); h.SSHKey != "" && !ok {
		c.fail(rel, keyLine(m, "ssh_host_key"), "ssh_host_key: not an ssh-ed25519 public key: %s", h.SSHKey)
	}
	return h
}

// sshKey returns an ssh-ed25519 public key line in its normal form, the type
// and the key without the comment, because sops keeps a recipient as written.
func sshKey(line string) (string, bool) {
	f := strings.Fields(line)
	if len(f) < 2 || f[0] != "ssh-ed25519" {
		return "", false
	}
	// The SSH wire form: a length and "ssh-ed25519", then a length and the 32-byte key.
	b, err := base64.StdEncoding.DecodeString(f[1])
	if err != nil || len(b) != 51 || binary.BigEndian.Uint32(b) != 11 || string(b[4:15]) != f[0] || binary.BigEndian.Uint32(b[15:]) != 32 {
		return "", false
	}
	return f[0] + " " + f[1], true
}

func (c *checker) appFile(rel, name string) *App {
	var s single
	var p pod
	isPod := false
	m := c.loadAs(rel, func(m *yaml.Node) any {
		if key, _ := pair(m, "containers"); key != nil {
			isPod = true
			return &p
		}
		return &s
	})
	sh := &s.shared
	if isPod {
		sh = &p.shared
	}
	a := &App{
		Name: name, File: filepath.Join(c.root, rel), Dir: filepath.Join(c.root, strings.TrimSuffix(rel, ".yml")),
		Pod: isPod, Port: s.Port, HostPort: sh.HostPort, Publish: sh.Publish, OwnNetwork: sh.Network == "own", HostNetwork: sh.Network == "host",
		Rollback: !has(m, "rollback") || sh.Rollback, Autostart: !has(m, "autostart") || sh.Autostart,
		Containers: []Container{s.Container}, rel: rel, node: m,
	}
	if sh.HostPort != 0 {
		a.hostPorts = append(a.hostPorts, hostPort{sh.HostPort, "tcp"})
	}
	for i, v := range sh.Publish {
		_, hp, ok := publishPort(v)
		if !ok {
			c.fail(rel, lineOf(at(m, "publish", i), 1), "publish: want ip:host:container[/proto]")
			continue
		}
		a.hostPorts = append(a.hostPorts, hp)
	}
	if m == nil {
		return a
	}
	if sh.Network != "" && sh.Network != "own" && sh.Network != "host" {
		c.fail(rel, keyLine(m, "network"), "network: must be own or host, not %s", sh.Network)
	}
	c.appPlugins(rel, m, a)
	// host_port is then the port that the app listens on, on the host.
	if a.HostNetwork {
		for _, k := range []string{"port", "publish"} {
			if has(m, k) {
				c.fail(rel, keyLine(m, k), "%s: not allowed with network: host", k)
			}
		}
	}
	// Linux allows 15 characters in an interface name, and the network's is st-<app>.
	if a.OwnNetwork && len(name) > 12 {
		c.fail(rel, keyLine(m, "network"), "network: own needs an app name of at most 12 characters, for the name of its network interface")
	}
	if has(m, "host_port") && !has(m, "port") && !a.HostNetwork {
		c.fail(rel, keyLine(m, "host_port"), "port: required, because host_port is set")
	}
	if !isPod {
		c.require(rel, m, 1, "image", "memory")
		if key, _ := pair(m, "name"); key != nil {
			c.fail(rel, key.Line, "name: unknown key")
		}
		c.container(rel, m, a, s.Container)
		return a
	}
	a.Port, a.Containers = p.Port, nil
	if key, _ := pair(m, "host_root"); key != nil {
		c.fail(rel, key.Line, "host_root: not allowed in a pod")
	}
	if has(m, "port") && !has(m, "host_port") && !a.HostNetwork {
		c.fail(rel, keyLine(m, "port"), "host_port: required, because the pod sets port")
	}
	members := at(m, "containers")
	if !has(m, "containers") || members.Kind == yaml.SequenceNode && len(members.Content) == 0 {
		c.fail(rel, keyLine(m, "containers"), "containers: a pod needs at least one member")
	}
	if members.Kind != yaml.SequenceNode {
		return a
	}
	names := map[string]bool{}
	for _, mn := range members.Content {
		if mn.Kind == yaml.AliasNode {
			mn = mn.Alias
		}
		var mem Container
		switch {
		case mn.Kind == yaml.MappingNode:
			_ = mn.Decode(&mem) // the decode of the whole file already reported its faults
		case mn.Tag != "!!null":
			continue // already failed as not a map
		}
		if key, _ := pair(mn, "host_root"); key != nil {
			c.fail(rel, key.Line, "host_root: not allowed in a pod")
		}
		c.require(rel, mn, mn.Line, "name", "image", "memory")
		switch {
		case mem.Name == "":
		case !nameRe.MatchString(mem.Name):
			c.fail(rel, keyLine(mn, "name"), "name: %s: %s", nameWant, mem.Name)
		case names[mem.Name]:
			c.fail(rel, keyLine(mn, "name"), "name: two members are named %s", mem.Name)
		}
		names[mem.Name] = true
		c.container(rel, mn, a, mem)
		a.Containers = append(a.Containers, mem)
	}
	return a
}

func (c *checker) container(rel string, m *yaml.Node, app *App, a Container) {
	for i, v := range a.Volumes {
		line := lineOf(at(m, "volumes", i), 1)
		switch src, _, _ := strings.Cut(v, ":"); {
		case !volumeRe.MatchString(v):
			c.fail(rel, line, "volumes: bad volume %s, want data[/sub]:path[:ro], config[/file]:path or /host/path:path[:ro]", v)
		case !strings.HasPrefix(src, "/") && slices.Contains(strings.Split(src, "/"), ".."):
			c.fail(rel, line, "volumes: %s leaves the app's folder", v)
		case src == "config" || strings.HasPrefix(src, "config/"):
			sub := strings.TrimPrefix(src, "config")
			if _, err := os.Stat(filepath.Join(app.Dir, sub)); err != nil {
				c.fail(rel, line, "volumes: %s: no %s", v, path.Join("apps", app.Name, sub))
			}
		}
	}
	// Podman reads an env file line by line.
	for _, k := range slices.Sorted(maps.Keys(a.Env)) {
		if k == "" || strings.ContainsAny(k, "=\r\n") || strings.ContainsAny(k[:1], "# \t") {
			c.fail(rel, lineOf(at(m, "env", k), 1), "env: bad key %q: a key holds no = or line break, and does not start with # or a space", k)
		}
		if strings.ContainsAny(a.Env[k], "\r\n") {
			c.fail(rel, lineOf(at(m, "env", k), 1), "env: %s: the value holds a line break", k)
		}
	}
	if a.Health != "" {
		if u, err := url.Parse(a.Health); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			c.fail(rel, keyLine(m, "health"), "health: not a full URL: %s", a.Health)
		} else if !app.HostNetwork && !app.reaches(u) {
			c.fail(rel, keyLine(m, "health"), "health: the app does not publish %s", u.Host)
		}
	}
	sections := []struct {
		name  string
		lines []string
	}{{"Unit", a.Quadlet.Unit}, {"Container", a.Quadlet.Container}, {"Service", a.Quadlet.Service}}
	for _, s := range sections {
		for i, l := range s.lines {
			k, v, _ := strings.Cut(l, "=")
			k = strings.TrimSpace(k)
			line := lineOf(at(m, "quadlet", s.name, i), 1)
			if k == "Image" || k == "UserNS" || k == "Volume" || k == "PublishPort" {
				c.fail(rel, line, "quadlet: %s= is set by stead", k)
			}
			if k != "PodmanArgs" {
				continue
			}
			for _, w := range strings.Fields(v) {
				flag, _, _ := strings.Cut(strings.Trim(w, `"'`), "=")
				if strings.HasPrefix(flag, "-p") { // -p8080:80 is one word
					flag = "-p"
				}
				if flag == "-p" || flag == "-P" || flag == "--publish" || flag == "--publish-all" || flag == "--userns" {
					c.fail(rel, line, "quadlet: PodmanArgs= passes %s, which is set by stead", flag)
				}
			}
		}
	}
}

func publishPort(v string) (addr netip.Addr, hp hostPort, ok bool) {
	s := publishRe.FindStringSubmatch(v)
	if s == nil {
		return addr, hp, false
	}
	addr, err := netip.ParseAddr(strings.Trim(s[1], "[]"))
	if err != nil || addr.Is4() == (s[1][0] == '[') {
		return addr, hp, false
	}
	host, _ := strconv.Atoi(s[2])
	container, _ := strconv.Atoi(s[3])
	if host < 1 || host > 65535 || container < 1 || container > 65535 {
		return addr, hp, false
	}
	return addr, hostPort{host, cmp.Or(s[4], "tcp")}, true
}

func (a *App) reaches(u *url.URL) bool {
	port, _ := strconv.Atoi(cmp.Or(u.Port(), map[string]string{"http": "80", "https": "443"}[u.Scheme]))
	host := u.Hostname()
	if a.HostPort != 0 && port == a.HostPort && (host == "127.0.0.1" || host == "localhost") {
		return true
	}
	want, _ := netip.ParseAddr(host)
	for _, v := range a.Publish {
		addr, hp, ok := publishPort(v)
		if ok && hp.proto == "tcp" && hp.port == port && (addr.IsUnspecified() || addr == want) {
			return true
		}
	}
	return false
}
