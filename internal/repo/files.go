package repo

import (
	"cmp"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io/fs"
	"maps"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

type steadFile struct {
	Version       string `yaml:"version"`
	releaseBranch `yaml:",inline"`
	EditorKeys    []string `yaml:"editor_keys"`
}

// push decodes this alone and not strictly, because it reads stead.yml from origin, which may be newer or older than this CLI.
type releaseBranch struct {
	ReleaseBranch string `yaml:"release_branch"`
}

type testHost struct {
	TestHost bool `yaml:"test_host"`
}

type imageFile struct {
	Address  string         `yaml:"address"`
	Fedora   int            `yaml:"fedora"`
	Update   string         `yaml:"update"`
	DataRoot string         `yaml:"data_root"`
	Imports  []string       `yaml:"imports"`
	Plugins  map[string]any `yaml:"plugins"` // stead reads only their secrets key, the plugin's templates the rest
	Public   bool           `yaml:"public"`
	Subnet   string         `yaml:"subnet"`
}

type hostFile struct {
	Image    string `yaml:"image"`
	Hostname string `yaml:"hostname"`
	SSHKey   string `yaml:"ssh_host_key"`
	testHost `yaml:",inline"`
}

// host_root is a key of a member only so
// that its own check reports it in a pod.
type Container struct {
	Name     string            `yaml:"name"`
	Image    string            `yaml:"image"`
	Health   string            `yaml:"health"`
	Memory   string            `yaml:"memory"`
	Cpus     float64           `yaml:"cpus"`
	Command  string            `yaml:"command"`
	User     string            `yaml:"user"`
	CapAdd   []string          `yaml:"cap_add"`
	Tmpfs    []string          `yaml:"tmpfs"`
	Volumes  []string          `yaml:"volumes"`
	Env      map[string]string `yaml:"env"`
	Secrets  []string          `yaml:"secrets"`
	Quadlet  Quadlet           `yaml:"quadlet"`
	HostRoot bool              `yaml:"host_root"`
	// Where the YAML parser found the value of image, both from 1; the column counts characters.
	Line   int `yaml:"-"`
	Column int `yaml:"-"`
}

func (c *Container) locate(m *yaml.Node) {
	if n := at(m, "image"); n != nil {
		c.Line, c.Column = n.Line, n.Column
	}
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
	nameRe       = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
	publishRe    = regexp.MustCompile(`^(\[[0-9A-Fa-f:.]+\]|[0-9.]+):(\d+):(\d+)(?:/(tcp|udp|sctp))?$`)
	ageRe        = regexp.MustCompile(`^age1[0-9a-z]+$`)
	addressRe    = regexp.MustCompile(`^[A-Za-z0-9.-]+(:[0-9]+)?(/[a-z0-9._-]+)+$`)
	secretKeyRe  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	secretPathRe = regexp.MustCompile(`^(/[A-Za-z0-9._-]+)+$`)
	volumeRe     = regexp.MustCompile(`^(?:data(?:/[^:]+)?:/[^:]*(?::ro)?|config(?:/[^:]+)?:/[^:]*|/[^:]*:/[^:]*(?::ro)?)$`)
	memoryUnitRe = regexp.MustCompile(`^(b|[kmgtp](i?b)?)?$`)
	hostnameRe   = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?)*$`)
	neverRe      = regexp.MustCompile(`(?m)^\s*Next elapse:\s*never\s*$`)
	userRe       = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*(:[A-Za-z0-9_][A-Za-z0-9_.-]*)?$`)
	tmpfsRe      = regexp.MustCompile(`^/[^\s\v\pZ\pC:\\]*(:[^\s\v\pZ\pC:\\]+)?$`)
	// A host's folder name becomes an image tag, and an image's a part of an image name:
	// tag and path-component in https://github.com/distribution/reference/blob/main/regexp.go.
	hostDirRe  = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
	imageDirRe = regexp.MustCompile(`^[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*$`)
	// The names in capabilities(7).
	capRe = regexp.MustCompile(`^(ALL|(CAP_)?(AUDIT_CONTROL|AUDIT_READ|AUDIT_WRITE|BLOCK_SUSPEND|BPF|CHECKPOINT_RESTORE|CHOWN|` +
		`DAC_OVERRIDE|DAC_READ_SEARCH|FOWNER|FSETID|IPC_LOCK|IPC_OWNER|KILL|LEASE|LINUX_IMMUTABLE|MAC_ADMIN|MAC_OVERRIDE|MKNOD|` +
		`NET_ADMIN|NET_BIND_SERVICE|NET_BROADCAST|NET_RAW|PERFMON|SETFCAP|SETGID|SETPCAP|SETUID|SYS_ADMIN|SYS_BOOT|SYS_CHROOT|` +
		`SYS_MODULE|SYS_NICE|SYS_PACCT|SYS_PTRACE|SYS_RAWIO|SYS_RESOURCE|SYS_TIME|SYS_TTY_CONFIG|SYSLOG|WAKE_ALARM))$`)
)

func ValidName(s string) bool { return nameRe.MatchString(s) }

func plainPath(p string) bool {
	return secretPathRe.MatchString(p) && !slices.ContainsFunc(strings.Split(p, "/"), func(s string) bool { return s == "." || s == ".." })
}

func FileSecret(entry string) (file, key, target string, ok bool) {
	file, rest, ok := strings.Cut(entry, "/")
	if !ok {
		return entry, "", "", false
	}
	key, target, _ = strings.Cut(rest, ":")
	return file, key, target, true
}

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

// Registry splits an image address into its registry and the rest. The registry has its
// port kept, which is the key bootc looks up in auth.json.
func Registry(ref string) (registry, rest string) {
	if first, rest, ok := strings.Cut(ref, "/"); ok && RegistryHost(first) {
		return first, rest
	}
	return "docker.io", ref
}

// ParseImage splits an app image reference. name is fully qualified, and tag
// keeps its colon, so name+tag and name+"@"+digest are references too.
func ParseImage(ref string) (name, tag, digest string) {
	ref, digest, _ = strings.Cut(ref, "@")
	registry, rest := Registry(ref)
	if i := strings.Index(rest, ":"); i >= 0 {
		rest, tag = rest[:i], rest[i:]
	}
	if registry == "docker.io" && !strings.Contains(rest, "/") {
		rest = "library/" + rest
	}
	return registry + "/" + rest, tag, digest
}

func ReleaseBranch(data []byte) (string, error) {
	var r releaseBranch
	err := yaml.Unmarshal(data, &r)
	return r.ReleaseBranch, err
}

func TestHost(data []byte) bool {
	var h testHost
	return yaml.Unmarshal(data, &h) == nil && h.TestHost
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
	if img.DataRoot != "" && !plainPath(img.DataRoot) {
		c.fail(rel, keyLine(m, "data_root"), "data_root: bad path %s, want an absolute path of letters, digits, ., _ and -, with no . or .. segment and no / at the end", img.DataRoot)
	}
	if img.Subnet != "" {
		if p, err := netip.ParsePrefix(img.Subnet); err != nil || p != p.Masked() {
			c.fail(rel, keyLine(m, "subnet"), "subnet: not a subnet: %s", img.Subnet)
		}
	}
	if img.Update != "" {
		if _, err := exec.LookPath("systemd-analyze"); err != nil {
			c.updatesUnchecked = true
		} else if msg := badCalendar(img.Update); msg != "" {
			c.fail(rel, keyLine(m, "update"), "update: %s", msg)
		}
	}
	return m
}

func badCalendar(v string) string {
	// -- keeps a value such as -h from being read as an option.
	cmd := exec.Command("systemd-analyze", "calendar", "--", v)
	cmd.Env = append(os.Environ(), "LC_ALL=C", "SYSTEMD_COLORS=0")
	out, err := cmd.CombinedOutput()
	switch {
	case err == nil && neverRe.Match(out):
		return v + " never comes again, so the hosts would never update"
	case err == nil:
		return ""
	}
	if first, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n"); first != "" {
		return first
	}
	return err.Error()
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
	if has(m, "hostname") && written(m, "hostname", h.Hostname) && (len(h.Hostname) > 64 || !hostnameRe.MatchString(h.Hostname)) {
		c.fail(rel, keyLine(m, "hostname"), "hostname: want labels of letters, digits and dashes, joined by dots, with no dash at either end of a label and at most 64 characters in all, not %q", h.Hostname)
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
	var data []byte
	m := c.loadAs(rel, func(m *yaml.Node, b []byte) any {
		data = b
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
	config, _ := fs.Sub(c.fsys, strings.TrimSuffix(rel, ".yml"))
	a := &App{
		Name: name, File: filepath.Join(c.root, rel), Data: data, Dir: filepath.Join(c.root, strings.TrimSuffix(rel, ".yml")), FS: config,
		Pod: isPod, Port: s.Port, HostPort: sh.HostPort, Publish: sh.Publish, OwnNetwork: sh.Network == "own", HostNetwork: sh.Network == "host",
		Rollback: !has(m, "rollback") || sh.Rollback, Autostart: !has(m, "autostart") || sh.Autostart,
		Containers: []Container{s.Container}, rel: rel,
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
		a.Containers[0].locate(m)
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
		mem.locate(mn)
		c.container(rel, mn, a, mem)
		a.Containers = append(a.Containers, mem)
	}
	return a
}

// systemd joins a line that ends in a backslash to the next one.
func breaksLine(l string) bool {
	return strings.ContainsAny(l, "\r\n") || strings.HasSuffix(strings.TrimRight(l, " \t"), `\`)
}

// written is also true for an empty value, but not for a list or a map, which
// the decode already reported.
func written(m *yaml.Node, k, value string) bool {
	_, n := pair(m, k)
	return value != "" || n != nil && n.Kind != yaml.SequenceNode && n.Kind != yaml.MappingNode
}

// badWord follows the quotes as quadlet does: it cuts the command off at an
// empty word, and drops all of it for an escape it does not know. It also turns
// \x24, \044 and \u0024 into a $ that systemd expands. An open quote passes.
func badWord(command string) string {
	var quote byte
	quoted, filled := false, false
	command += " " // ends the last word
	for i := 0; i < len(command); i++ {
		switch ch := command[i]; {
		case ch == '\\':
			i++
			if !strings.Contains(`abfnrtvs\"'`, command[i:i+1]) {
				return `want a backslash only before a, b, f, n, r, t, v, s, \, " or '`
			}
			filled = true
		case ch == quote:
			quote = 0
		case quote != 0:
			filled = true
		case ch == '"' || ch == '\'':
			quote, quoted = ch, true
		case ch != ' ' && ch != '\t':
			filled = true
		case quoted && !filled:
			return `want no empty word such as "", because quadlet cuts the command off there`
		default:
			quoted, filled = false, false
		}
	}
	// Quadlet trims all Unicode white space at the end and \v and \f at the start,
	// cuts the value off at a NUL and turns U+0080 into the single byte 0x80.
	if strings.TrimSpace(command) != strings.Trim(command, " \t") || strings.ContainsAny(command, "\x00\u0080") {
		return "want no NUL or U+0080, and no white space other than a space or tab, such as a no-break space, at the start or end"
	}
	return ""
}

// memoryBytes reads a size as podman does (parseSize of github.com/docker/go-units), after
// quadlet cut white space and quotes off its ends. quadlet passes no limit for an empty one.
func memoryBytes(v string) (bytes float64, ok bool) {
	v = strings.Trim(strings.TrimSpace(v), `"`)
	if v == "" {
		return 0, true
	}
	unit := strings.LastIndexAny(v, "0123456789. ") + 1
	bytes, err := strconv.ParseFloat(strings.TrimSuffix(v[:unit], " "), 64)
	suffix := strings.ToLower(v[unit:])
	if err != nil || bytes < 0 || !memoryUnitRe.MatchString(suffix) {
		return 0, false
	}
	if suffix != "" {
		bytes *= map[byte]float64{'b': 1, 'k': 1 << 10, 'm': 1 << 20, 'g': 1 << 30, 't': 1 << 40, 'p': 1 << 50}[suffix[0]]
	}
	return bytes, true
}

// ParseUint alone reports a name such as 70000a as out of range too.
func overLastID(id string) bool {
	_, err := strconv.ParseUint(id, 10, 16)
	return errors.Is(err, strconv.ErrRange) && strings.Trim(id, "0123456789") == ""
}

// writtenEntries returns the entries that the decoder kept of the list k, each at
// its index in the decoded list. The decoder skips a null entry without an error.
func (c *checker) writtenEntries(rel string, m *yaml.Node, k string) *yaml.Node {
	kept := &yaml.Node{Kind: yaml.SequenceNode}
	list := at(m, k)
	if list != nil && list.Kind == yaml.AliasNode {
		list = list.Alias
	}
	if list == nil || list.Kind != yaml.SequenceNode {
		return kept
	}
	for _, e := range list.Content {
		v := e
		if v.Kind == yaml.AliasNode {
			v = v.Alias
		}
		if v.Tag == "!!null" {
			c.fail(rel, e.Line, "%s: the entry is empty", k)
		} else if v.Kind == yaml.ScalarNode {
			kept.Content = append(kept.Content, e)
		}
	}
	return kept
}

func (c *checker) container(rel string, m *yaml.Node, app *App, a Container) {
	if written(m, "command", a.Command) {
		if strings.TrimSpace(a.Command) == "" || breaksLine(a.Command) {
			c.fail(rel, keyLine(m, "command"), "command: want one line that is not empty and does not end in a backslash")
		} else if msg := badWord(a.Command); msg != "" {
			c.fail(rel, keyLine(m, "command"), "command: %s", msg)
		}
	}
	if bytes, ok := memoryBytes(a.Memory); !ok {
		c.fail(rel, keyLine(m, "memory"), "memory: want a size such as 256M, not %q", a.Memory)
	} else if bytes >= 1 && bytes < 1<<20 {
		c.fail(rel, keyLine(m, "memory"), "memory: %q is under 1 MiB; a number without a unit is in bytes, so write 256M for 256 MiB", a.Memory)
	}
	if written(m, "user", a.User) && !userRe.MatchString(a.User) {
		c.fail(rel, keyLine(m, "user"), "user: want a name or number, with an optional :group, not %q", a.User)
	} else if !a.HostRoot && slices.ContainsFunc(strings.Split(a.User, ":"), overLastID) {
		c.fail(rel, keyLine(m, "user"), "user: want a number of at most 65535, because podman gives a container at most 65536 IDs, not %q", a.User)
	}
	caps := c.writtenEntries(rel, m, "cap_add")
	for i, v := range a.CapAdd {
		if !capRe.MatchString(v) {
			c.fail(rel, lineOf(at(caps, i), 1), "cap_add: not ALL or a capability such as CHOWN or CAP_CHOWN: %q", v)
		}
	}
	if i := slices.Index(a.CapAdd, "ALL"); i >= 0 {
		who := "app " + app.Name
		if app.Pod {
			who += "'s member " + a.Name
		}
		c.warnings = append(c.warnings, Failure{filepath.Join(c.root, rel), lineOf(at(caps, i), 1),
			"warning: cap_add: ALL gives the container of " + who + " every capability"})
	}
	tmpfs := c.writtenEntries(rel, m, "tmpfs")
	for i, v := range a.Tmpfs {
		if !tmpfsRe.MatchString(v) {
			c.fail(rel, lineOf(at(tmpfs, i), 1), "tmpfs: want /path[:options] with no white space or backslash, not %q", v)
		}
	}
	for i, v := range a.Volumes {
		line := lineOf(at(m, "volumes", i), 1)
		switch src, _, _ := strings.Cut(v, ":"); {
		case !volumeRe.MatchString(v):
			c.fail(rel, line, "volumes: bad volume %s, want data[/sub]:path[:ro], config[/file]:path or /host/path:path[:ro]", v)
		case !strings.HasPrefix(src, "/") && slices.Contains(strings.Split(src, "/"), ".."):
			c.fail(rel, line, "volumes: %s leaves the app's folder", v)
		case src == "config" || strings.HasPrefix(src, "config/"):
			sub := strings.TrimPrefix(src, "config")
			if _, err := fs.Stat(app.FS, path.Join(".", sub)); err != nil {
				c.fail(rel, line, "volumes: %s: no %s", v, path.Join("apps", app.Name, sub))
			}
		}
	}
	targets := map[string]string{}
	for _, v := range a.Volumes {
		if f := strings.Split(v, ":"); len(f) > 1 {
			targets[path.Clean(f[1])] = v
		}
	}
	for i, v := range a.Secrets {
		file, key, target, ok := FileSecret(v)
		if !ok {
			continue
		}
		line := lineOf(at(m, "secrets", i), 1)
		switch {
		case file == "" || key == "" || target == "":
			c.fail(rel, line, "secrets: bad secret %s, want <name> or <file>/<KEY>:<path>", v)
		case !secretKeyRe.MatchString(key):
			c.fail(rel, line, "secrets: %s: bad KEY %s, want letters, digits and _, not starting with a digit", v, key)
		case !plainPath(target):
			c.fail(rel, line, "secrets: %s: bad path %s, want an absolute path of letters, digits, ., _ and -, with no . or .. segment", v, target)
		case targets[target] != "":
			c.fail(rel, line, "secrets: %s: %s is also the target of %s", v, target, targets[target])
		case len("stead-"+file+"_"+key) > 253:
			c.fail(rel, line, "secrets: %s: the podman secret name stead-%s_%s is over 253 characters", v, file, key)
		default:
			targets[target] = v
		}
	}
	for i, v := range a.Tmpfs {
		p, _, _ := strings.Cut(v, ":")
		if p = path.Clean(p); targets[p] != "" {
			c.fail(rel, lineOf(at(tmpfs, i), 1), "tmpfs: %s is also the target of %s", p, targets[p])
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
	// The app key that sets each quadlet key: a raw line that replaces the value,
	// and a raw line that clears the list when it is empty.
	replaces, clears := map[string]string{}, map[string]string{}
	if a.Command != "" {
		replaces["Exec"] = "command"
	}
	if a.User != "" {
		replaces["User"], replaces["Group"] = "user", "user"
	}
	if len(a.CapAdd) > 0 {
		clears["AddCapability"] = "cap_add"
	}
	if len(a.Tmpfs) > 0 {
		clears["Tmpfs"] = "tmpfs"
	}
	sections := []struct {
		name  string
		lines []string
	}{{"Unit", a.Quadlet.Unit}, {"Container", a.Quadlet.Container}, {"Service", a.Quadlet.Service}}
	for _, s := range sections {
		for i, l := range s.lines {
			line := lineOf(at(m, "quadlet", s.name, i), 1)
			if breaksLine(l) {
				c.fail(rel, line, "quadlet: the line holds a line break or ends in a backslash")
				continue
			}
			k, v, _ := strings.Cut(l, "=")
			k, v = strings.TrimSpace(k), strings.TrimSpace(v)
			if k == "Network" {
				if name, _, _ := strings.Cut(v, ":"); !strings.HasSuffix(name, ".network") {
					c.fail(rel, line, "quadlet: Network= must name a .network unit")
				}
			} else if _, ok := SteadQuadletKeys[k]; ok && !listQuadletKeys[k] && !hardeningQuadletKeys[k] {
				c.fail(rel, line, "quadlet: %s= is set by stead", k)
			} else if listQuadletKeys[k] && v == "" {
				// Quadlet reads an empty value as: clear the list so far.
				c.fail(rel, line, "quadlet: an empty %s= clears what stead sets", k)
			}
			// User= and Group= are also keys of a systemd service, where they do not touch the container.
			if s.name == "Container" {
				if key := replaces[k]; key != "" {
					c.fail(rel, line, "quadlet: %s= is set by the key %s", k, key)
				}
				if key := clears[k]; key != "" && v == "" {
					c.fail(rel, line, "quadlet: an empty %s= clears what %s sets", k, key)
				}
			}
			if k == "PodmanArgs" {
				if f := steadFlag(strings.Fields(v)); f != "" {
					c.fail(rel, line, "quadlet: PodmanArgs= passes %s, which is set by stead", f)
				}
			}
		}
	}
}

// A flag with when counts only for a value when accepts; the value follows = or,
// with next, is the next word.
type podmanFlag struct {
	name string
	next bool
	when func(value string) bool
}

var SteadQuadletKeys = map[string][]podmanFlag{
	"ContainerName":   {{name: "--name"}},
	"Pod":             {{name: "--pod"}},
	"UserNS":          {{name: "--userns"}},
	"NoNewPrivileges": {{name: "--security-opt", next: true, when: func(v string) bool { return strings.HasPrefix(v, "no-new-privileges") }}, privileged},
	"DropCapability":  {privileged},
	"Memory":          {{name: "--memory"}, {name: "-m"}},
	"Network":         {{name: "--network"}, {name: "--net"}},
	"PublishPort":     {{name: "-p"}, {name: "-P"}, {name: "--publish"}, {name: "--publish-all"}},
	"Volume": {{name: "-v"}, {name: "--volume"}, {name: "--mount", next: true, when: func(v string) bool {
		return slices.Contains(strings.Split(v, ","), "type=bind")
	}}},
	"HealthCmd":        {{name: "--health-cmd"}},
	"Pull":             {{name: "--pull"}},
	"PodmanArgs":       {{name: "--cpus"}},
	"Image":            nil,
	"GlobalArgs":       nil,
	"EnvironmentFile":  nil,
	"Secret":           nil,
	"Requires":         nil,
	"After":            nil,
	"Restart":          nil,
	"RestartSec":       nil,
	"LockPersonality":  nil,
	"RestrictRealtime": nil,
	"RestrictSUIDSGID": nil,
}

var privileged = podmanFlag{name: "--privileged", when: func(v string) bool { return v != "false" }}

// The list keys only add to what stead writes.
var listQuadletKeys = map[string]bool{"After": true, "Requires": true, "EnvironmentFile": true, "DropCapability": true, "PodmanArgs": true, "Secret": true}

// The hardening keys are defaults an app may turn off.
var hardeningQuadletKeys = map[string]bool{"LockPersonality": true, "RestrictRealtime": true, "RestrictSUIDSGID": true, "NoNewPrivileges": true}

// It does not read quoting, escapes or bundled short flags.
func steadFlag(words []string) string {
	for i, w := range words {
		w = strings.Trim(w, `"'`)
		name, value, eq := strings.Cut(w, "=")
		for _, flags := range SteadQuadletKeys {
			for _, f := range flags {
				short := len(f.name) == 2 && len(w) > 2 && w[1] != '-' && w[:2] == f.name
				if name != f.name && !short {
					continue
				}
				if f.when == nil {
					return f.name
				}
				if !eq && f.next && i+1 < len(words) {
					value = words[i+1]
				}
				if f.when(value) {
					return f.name
				}
			}
		}
	}
	return ""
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
