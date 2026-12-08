package repo

import (
	"net/netip"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

type steadFile struct {
	Version       string   `yaml:"version"`
	ReleaseBranch string   `yaml:"release_branch"`
	EditorKeys    []string `yaml:"editor_keys"`
}

type imageFile struct {
	Address  string         `yaml:"address"`
	Fedora   int            `yaml:"fedora"`
	Update   string         `yaml:"update"`
	DataRoot string         `yaml:"data_root"`
	Imports  []string       `yaml:"imports"`
	Plugins  map[string]any `yaml:"plugins"`
	Registry string         `yaml:"registry"`
	Network  string         `yaml:"network"`
}

type hostFile struct {
	Image    string `yaml:"image"`
	Hostname string `yaml:"hostname"`
	AgeKey   string `yaml:"age_key"`
	TestHost bool   `yaml:"test_host"`
}

// host_root is a field only so that its own check reports it in a pod.
type member struct {
	Image    string            `yaml:"image"`
	Port     int               `yaml:"port"`
	Health   string            `yaml:"health"`
	Memory   string            `yaml:"memory"`
	Cpus     float64           `yaml:"cpus"`
	Volumes  []string          `yaml:"volumes"`
	Env      map[string]string `yaml:"env"`
	Secrets  []string          `yaml:"secrets"`
	Quadlet  quadlet           `yaml:"quadlet"`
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
	member `yaml:",inline"`
	shared `yaml:",inline"`
}

type pod struct {
	shared     `yaml:",inline"`
	Port       int      `yaml:"port"`
	HostRoot   bool     `yaml:"host_root"`
	Containers []member `yaml:"containers"`
}

type quadlet struct {
	Unit      []string `yaml:"Unit"`
	Container []string `yaml:"Container"`
	Service   []string `yaml:"Service"`
}

var (
	ageRe     = regexp.MustCompile(`^age1[0-9a-z]+$`)
	addressRe = regexp.MustCompile(`^[A-Za-z0-9.-]+(:[0-9]+)?(/[a-z0-9._-]+)+$`)
	volumeRe  = regexp.MustCompile(`^(?:data(?:/[^:]+)?:/[^:]*(?::ro)?|config(?:/[^:]+)?:/[^:]*|/[^:]*:/[^:]*(?::ro)?)$`)
)

func (c *checker) steadFile(wantVersion string) {
	const rel = "stead.yml"
	var s steadFile
	m := c.load(rel, &s)
	if m == nil {
		return
	}
	c.require(rel, m, 1, "version")
	if wantVersion != "" && has(m, "version") && s.Version != wantVersion {
		c.fail(rel, keyLine(m, "version"), "version: %s does not match stead %s", s.Version, wantVersion)
	}
	for i, k := range s.EditorKeys {
		if !ageRe.MatchString(k) {
			c.fail(rel, lineOf(at(m, "editor_keys", i), 1), "editor_keys: not an age recipient: %s", k)
		}
	}
}

func (c *checker) imageFile(rel string, img *imageFile) *yaml.Node {
	m := c.load(rel, img)
	if m == nil {
		return emptyMap
	}
	c.require(rel, m, 1, "address", "fedora")
	if img.Address != "" && !addressRe.MatchString(img.Address) {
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

func (c *checker) hostFile(rel string, images map[string]bool, secrets bool) {
	var h hostFile
	m := c.load(rel, &h)
	if m == nil {
		return
	}
	c.require(rel, m, 1, "image", "hostname")
	if h.Image != "" && !images[h.Image] {
		c.fail(rel, keyLine(m, "image"), "image: no image named %s", h.Image)
	}
	if secrets && !has(m, "age_key") {
		c.fail(rel, 1, "age_key: required, because the host has secrets/")
	}
	if h.AgeKey != "" && !ageRe.MatchString(h.AgeKey) {
		c.fail(rel, keyLine(m, "age_key"), "age_key: not an age recipient: %s", h.AgeKey)
	}
}

func (c *checker) appFile(rel string) int {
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
	if m == nil {
		return sh.HostPort
	}
	if sh.Network != "" && sh.Network != "own" {
		c.fail(rel, keyLine(m, "network"), "network: must be own, not %s", sh.Network)
	}
	if has(m, "host_port") && !has(m, "port") {
		c.fail(rel, keyLine(m, "host_port"), "port: required, because host_port is set")
	}
	if !isPod {
		c.require(rel, m, 1, "image", "memory")
		c.container(rel, m, s.member)
		return sh.HostPort
	}
	if key, _ := pair(m, "host_root"); key != nil {
		c.fail(rel, key.Line, "host_root: not allowed in a pod")
	}
	if has(m, "port") && !has(m, "host_port") {
		c.fail(rel, keyLine(m, "port"), "host_port: required, because the pod sets port")
	}
	members := at(m, "containers")
	if !has(m, "containers") || members.Kind == yaml.SequenceNode && len(members.Content) == 0 {
		c.fail(rel, keyLine(m, "containers"), "containers: a pod needs at least one member")
	}
	if members.Kind != yaml.SequenceNode {
		return sh.HostPort
	}
	// The decoder drops a member that is neither a map nor null, after failing it.
	decoded := p.Containers
	for _, mn := range members.Content {
		if mn.Kind == yaml.AliasNode {
			mn = mn.Alias
		}
		if mn.Kind != yaml.MappingNode && mn.Tag != "!!null" || len(decoded) == 0 {
			continue
		}
		mem := decoded[0]
		decoded = decoded[1:]
		if key, _ := pair(mn, "host_root"); key != nil {
			c.fail(rel, key.Line, "host_root: not allowed in a pod")
		}
		c.require(rel, mn, mn.Line, "image", "memory")
		c.container(rel, mn, mem)
	}
	return sh.HostPort
}

func (c *checker) container(rel string, m *yaml.Node, a member) {
	for i, v := range a.Volumes {
		line := lineOf(at(m, "volumes", i), 1)
		switch src, _, _ := strings.Cut(v, ":"); {
		case !volumeRe.MatchString(v):
			c.fail(rel, line, "volumes: bad volume %s, want data[/sub]:path[:ro], config[/file]:path or /host/path:path[:ro]", v)
		case !strings.HasPrefix(src, "/") && slices.Contains(strings.Split(src, "/"), ".."):
			c.fail(rel, line, "volumes: %s leaves the app's folder", v)
		}
	}
	if a.Health != "" {
		if u, err := url.Parse(a.Health); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			c.fail(rel, keyLine(m, "health"), "health: not a full URL: %s", a.Health)
		}
	}
	sections := []struct {
		name  string
		lines []string
	}{{"Unit", a.Quadlet.Unit}, {"Container", a.Quadlet.Container}, {"Service", a.Quadlet.Service}}
	for _, s := range sections {
		for i, l := range s.lines {
			k, _, _ := strings.Cut(l, "=")
			if k = strings.TrimSpace(k); k == "Image" || k == "UserNS" || k == "Volume" {
				c.fail(rel, lineOf(at(m, "quadlet", s.name, i), 1), "quadlet: %s= is set by stead", k)
			}
		}
	}
}
