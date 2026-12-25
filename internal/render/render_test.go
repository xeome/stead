package render_test

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/xeome/stead/internal/render"
	"github.com/xeome/stead/internal/repo"
)

const (
	units = "usr/share/containers/systemd/"
	site  = "images/web/apps/site.yml"
	y     = "images/web/apps/y.yml"
	forum = "images/db/apps/forum.yml"
)

var digest = "sha256:" + strings.Repeat("1", 64)

func pin(string) (string, error) { return digest, nil }

type mutation func(t *testing.T, dir string)

func write(p, content string) mutation {
	return func(t *testing.T, dir string) {
		p := filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func replace(p, old, new string) mutation {
	return func(t *testing.T, dir string) {
		b, err := os.ReadFile(filepath.Join(dir, p))
		if err != nil {
			t.Fatal(err)
		}
		if n := strings.Count(string(b), old); n != 1 {
			t.Fatalf("%s: %q found %d times", p, old, n)
		}
		write(p, strings.Replace(string(b), old, new, 1))(t, dir)
	}
}

func copyRepo(t *testing.T, fixture string, muts ...mutation) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS("../../testdata/repos/"+fixture)); err != nil {
		t.Fatal(err)
	}
	for _, m := range muts {
		m(t, dir)
	}
	return dir
}

func load(t *testing.T, muts ...mutation) *repo.Repo {
	t.Helper()
	return loadRepo(t, "valid", muts...)
}

func loadRepo(t *testing.T, fixture string, muts ...mutation) *repo.Repo {
	t.Helper()
	r, fails := repo.Load(copyRepo(t, fixture, muts...), "")
	if len(fails) > 0 {
		t.Fatalf("load: %v", fails)
	}
	return r
}

func fixture(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("../../testdata/repos/valid", p))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func image(t *testing.T, name string, muts ...mutation) render.Tree {
	t.Helper()
	return imageOf(t, load(t, muts...), name)
}

func imageOf(t *testing.T, r *repo.Repo, name string) render.Tree {
	t.Helper()
	levels, fails := render.Image(r, name, pin)
	if len(fails) > 0 {
		t.Fatalf("render: %v", fails)
	}
	return merged(levels)
}

func merged(levels []render.Level) render.Tree {
	tree := render.Tree{}
	for _, l := range levels {
		maps.Copy(tree, l.Tree)
	}
	return tree
}

func text(t *testing.T, tree render.Tree, p string) string {
	t.Helper()
	e, ok := tree[p]
	if !ok {
		t.Fatalf("no %s in the tree, which holds %v", p, slices.Sorted(maps.Keys(tree)))
	}
	return string(e.Data)
}

func lines(s string) []string { return strings.Split(s, "\n") }

// The file entry comes first, so the unit shows that its Secret= line follows every EnvironmentFile= line.
var fileEntry = replace(site, "secrets: [site]", "secrets: [site/KEY:/run/secrets/key, site]")

var siteUnit = `[Unit]
Requires=stead-secrets.service
After=stead-secrets.service
After=network-online.target

[Container]
ContainerName=site
Image=registry.example.com/site@` + digest + `
Pull=never
GlobalArgs=--storage-opt=additionalimagestore=/usr/lib/bootc/storage
UserNS=auto
NoNewPrivileges=true
DropCapability=ALL
HealthCmd=none
Memory=512M
PodmanArgs=--cpus=1.5
EnvironmentFile=/usr/share/stead/env/site.env
EnvironmentFile=/run/stead/secrets/site.env
Volume=/var/lib/appdata/site/uploads:/uploads:idmap
Volume=/usr/share/stead/apps/site/conf.txt:/etc/site/conf.txt:ro
Volume=/srv/media:/media:ro
Network=site.network
PublishPort=127.0.0.1:8080:8080
PublishPort=0.0.0.0:27015:27015/udp
AddCapability=CHOWN

[Service]
Restart=always
RestartSec=10
LockPersonality=true
RestrictRealtime=true
RestrictSUIDSGID=true
TimeoutStartSec=300

[Install]
WantedBy=multi-user.target
`

const containerKeys = `command: sh -c "echo $HOME ${X} %F" 'a  b'
user: 1000:1000
cap_add: [NET_BIND_SERVICE, CAP_KILL]
tmpfs: [/run, "/run/$app:size=50%,mode=1777"]
`

const containerKeyLines = `Exec=sh -c "echo $$HOME $${X} %%F" 'a  b'
User=1000:1000
AddCapability=NET_BIND_SERVICE
AddCapability=CAP_KILL
Tmpfs=/run
Tmpfs=/run/$$app:size=50%%,mode=1777
`

func withContainerKeys(unit string) string {
	return strings.Replace(unit, "AddCapability=CHOWN\n", containerKeyLines+"AddCapability=CHOWN\n", 1)
}

func withAllCaps(unit string) string {
	return strings.NewReplacer("DropCapability=ALL\n", "", "AddCapability=CHOWN\n", "AddCapability=ALL\nAddCapability=CHOWN\n").Replace(unit)
}

var appKeys = replace(site, "network: own\n", "network: own\n"+containerKeys)

var forumPod = `[Pod]
PodName=forum
UserNS=auto:size=65536
Network=forum.network
PublishPort=127.0.0.1:8080:3000
PublishPort=0.0.0.0:2222:22

[Service]
Restart=always
RestartSec=10
LockPersonality=true
RestrictRealtime=true
RestrictSUIDSGID=true

[Install]
WantedBy=multi-user.target
`

var forumApp = `[Unit]
Requires=stead-secrets.service
After=stead-secrets.service

[Container]
ContainerName=forum-app
Image=registry.example.com/forum@` + digest + `
Pull=never
GlobalArgs=--storage-opt=additionalimagestore=/usr/lib/bootc/storage
Pod=forum.pod
NoNewPrivileges=true
DropCapability=ALL
HealthCmd=none
Memory=256M
PodmanArgs=--cpus=0.5
EnvironmentFile=/usr/share/stead/env/forum-app.env
EnvironmentFile=/run/stead/secrets/forum.env
Volume=/var/lib/stead/forum/files:/files:idmap
Volume=/usr/share/stead/apps/forum/forum.ini:/etc/forum.ini:ro
AddCapability=CHOWN

[Service]
Restart=always
RestartSec=10
LockPersonality=true
RestrictRealtime=true
RestrictSUIDSGID=true
`

func TestImageFiles(t *testing.T) {
	tests := []struct {
		name   string
		image  string
		muts   []mutation
		files  map[string]string
		path   string
		lines  []string
		absent []string
	}{
		{name: "Single app becomes a container unit", image: "web", files: map[string]string{units + "site.container": siteUnit}},
		{name: "App with a secret file entry", image: "web", muts: []mutation{fileEntry}, files: map[string]string{units + "site.container": strings.Replace(siteUnit,
			"EnvironmentFile=/run/stead/secrets/site.env\n",
			"EnvironmentFile=/run/stead/secrets/site.env\nSecret=stead-site_KEY,type=mount,target=/run/secrets/key\n", 1)}},
		{name: "App with only a secret file entry", image: "web",
			muts: []mutation{write(y, "image: registry.example.com/y:1\nmemory: 64M\nsecrets: [site/KEY:/run/k]\n")},
			path: units + "y.container", lines: []string{"Requires=stead-secrets.service", "After=stead-secrets.service"}},
		{name: "App with command, user, cap_add and tmpfs", image: "web", muts: []mutation{appKeys},
			files: map[string]string{units + "site.container": withContainerKeys(siteUnit)}},
		{name: "Pod member with command, user, cap_add and tmpfs", image: "db",
			muts:  []mutation{replace(forum, "    memory: 256M\n", "    memory: 256M\n    "+strings.ReplaceAll(strings.TrimSpace(containerKeys), "\n", "\n    ")+"\n")},
			files: map[string]string{units + "forum-app.container": withContainerKeys(forumApp)}},
		{name: "App with every capability", image: "web", muts: []mutation{replace(site, "network: own\n", "network: own\ncap_add: [ALL]\n")},
			files: map[string]string{units + "site.container": withAllCaps(siteUnit)}},
		{name: "Pod member with every capability", image: "db",
			muts:  []mutation{replace(forum, "    memory: 256M\n", "    memory: 256M\n    cap_add: [ALL]\n")},
			files: map[string]string{units + "forum-app.container": withAllCaps(forumApp)},
			path:  units + "forum-db.container", lines: []string{"DropCapability=ALL"}},
		{name: "Raw line AddCapability=ALL", image: "web", muts: []mutation{replace(site, "AddCapability=CHOWN", "AddCapability=ALL")},
			files: map[string]string{units + "site.container": strings.Replace(siteUnit, "AddCapability=CHOWN", "AddCapability=ALL", 1)}},
		{name: "App with an unquoted user 0", image: "web",
			muts: []mutation{replace(y, "memory: 64M\n", "memory: 64M\nuser: 0\n")},
			path: units + "y.container", lines: []string{"User=0"}},
		{name: "App with autostart: false", image: "web",
			muts: []mutation{replace(y, "memory: 64M\n", "memory: 64M\nautostart: false\n")},
			path: units + "y.container", lines: []string{"Restart=on-failure"},
			absent: []string{"Restart=always", "[Install]", "WantedBy=multi-user.target"}},
		{name: "App with host_root", image: "web",
			muts: []mutation{replace(y, "memory: 64M\n", "memory: 64M\nhost_root: true\n")},
			path: units + "y.container", lines: []string{"UserNS=host"}, absent: []string{"UserNS=auto"}},
		{name: "App with neither host_port nor secrets", image: "web",
			muts: []mutation{write(y, "image: registry.example.com/y:1\nmemory: 64M\n")},
			path: units + "y.container", lines: []string{"Memory=64M"},
			absent: []string{"[Unit]", "Requires=stead-secrets.service", "PublishPort=127.0.0.1:0:0", "PodmanArgs=--cpus=0"}},

		{name: "Pod app becomes a pod unit and member units", image: "db", files: map[string]string{
			units + "forum.pod": forumPod, units + "forum-app.container": forumApp}},
		{name: "Pod app without autostart", image: "db",
			muts: []mutation{replace(forum, "autostart: true", "autostart: false")},
			path: units + "forum.pod", lines: []string{"[Service]", "Restart=on-failure", "RestartSec=10",
				"LockPersonality=true", "RestrictRealtime=true", "RestrictSUIDSGID=true"},
			absent: []string{"Restart=always", "[Install]"}},
		{name: "Pod on the shared network", image: "db",
			muts: []mutation{replace(forum, "network: own\n", "")},
			path: units + "forum.pod", lines: []string{"Network=stead.network"}},

		{name: "Data, config and host path volumes", image: "web",
			muts:  []mutation{replace(site, "  - data/uploads:/uploads\n", "  - data/uploads:/uploads\n  - data:/all:ro\n")},
			files: map[string]string{"usr/share/stead/apps/site/conf.txt": "mode=production\n"},
			path:  units + "site.container", lines: []string{
				"Volume=/var/lib/appdata/site/uploads:/uploads:idmap",
				"Volume=/var/lib/appdata/site:/all:ro,idmap",
				"Volume=/usr/share/stead/apps/site/conf.txt:/etc/site/conf.txt:ro",
				"Volume=/srv/media:/media:ro",
			}},

		{name: "App on the shared network", image: "web",
			files: map[string]string{units + "stead.network": "[Network]\nNetworkName=stead\nInterfaceName=stead0\nNetworkDeleteOnStop=true\nSubnet=10.89.0.0/24\n"},
			path:  units + "y.container", lines: []string{"Network=stead.network"}},
		{name: "Shared network without a subnet", image: "db",
			files: map[string]string{units + "stead.network": "[Network]\nNetworkName=stead\nInterfaceName=stead0\nNetworkDeleteOnStop=true\n"}},
		{name: "App on its own network", image: "web",
			files: map[string]string{units + "site.network": "[Unit]\nWants=stead-network.service\nAfter=stead-network.service\n\n" +
				"[Network]\nNetworkName=site\nOptions=isolate=strict\nInterfaceName=st-site\nNetworkDeleteOnStop=true\n"},
			path: units + "site.container", lines: []string{"Network=site.network"}, absent: []string{"Network=stead.network"}},

		{name: "Data folders of image web", image: "web", files: map[string]string{"usr/lib/tmpfiles.d/stead-apps.conf": "" +
			"d /var/lib/appdata/site 0755 root root -\n" +
			"d /var/lib/appdata/site/uploads 0755 root root -\n" +
			"d /var/lib/appdata/tunnel 0755 root root -\n" +
			"d /var/lib/appdata/x 0755 root root -\n" +
			"d /var/lib/appdata/y 0755 root root -\n"}},
		{name: "Data folders of a pod", image: "db", files: map[string]string{"usr/lib/tmpfiles.d/stead-apps.conf": "" +
			"d /var/lib/stead/forum 0755 root root -\n" +
			"d /var/lib/stead/forum/files 0755 root root -\n" +
			"d /var/lib/stead/forum/postgres 0755 root root -\n"}},

		{name: "Layer file in the image", image: "web", files: map[string]string{"etc/motd": "Welcome.\n"}},
		{name: "Image file replaces a layer file", image: "web",
			muts:  []mutation{write("images/web/rootfs/etc/motd", "Hello.\n")},
			files: map[string]string{"etc/motd": "Hello.\n"}},

		{name: "Boot check waits for the units", image: "db",
			muts:  []mutation{replace(forum, "rollback: true", "rollback: false")},
			files: map[string]string{dropIn: "[Unit]\nAfter=forum-pod.service forum-app.service forum-db.service\n"}},
		{name: "Boot check waits for every autostart app in list order", image: "web",
			files: map[string]string{dropIn: "[Unit]\nAfter=site.service tunnel.service x.service y.service\n"}},
		{name: "Boot check does not wait for an app without autostart", image: "web",
			muts:  []mutation{replace(y, "memory: 64M\n", "memory: 64M\nautostart: false\n")},
			files: map[string]string{dropIn: "[Unit]\nAfter=site.service tunnel.service x.service\n"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tree := image(t, tt.image, tt.muts...)
			for p, want := range tt.files {
				if got := text(t, tree, p); got != want {
					t.Errorf("%s:\n%s\nwant:\n%s", p, got, want)
				}
			}
			if tt.path == "" {
				return
			}
			got := lines(text(t, tree, tt.path))
			for _, l := range tt.lines {
				if !slices.Contains(got, l) {
					t.Errorf("%s has no line %q:\n%s", tt.path, l, strings.Join(got, "\n"))
				}
			}
			for _, l := range tt.absent {
				if slices.Contains(got, l) {
					t.Errorf("%s has the line %q", tt.path, l)
				}
			}
		})
	}
}

func TestHostNetwork(t *testing.T) {
	t.Run("App on the host network", func(t *testing.T) {
		tree := image(t, "web")
		unit := lines(text(t, tree, units+"tunnel.container"))
		if !slices.Contains(unit, "Network=host") || slices.Contains(unit, "Network=stead.network") {
			t.Errorf("tunnel.container wants Network=host and no Network=stead.network:\n%s", strings.Join(unit, "\n"))
		}
		if _, ok := tree[units+"tunnel.network"]; ok {
			t.Errorf("the image holds tunnel.network")
		}
	})
	t.Run("Pod on the host network", func(t *testing.T) {
		tree := image(t, "db", write(forum, "network: host\ncontainers:\n"+
			"  - {name: app, image: registry.example.com/forum:2, memory: 64M}\n"+
			"  - {name: db, image: registry.example.com/postgres:16, memory: 64M}\n"))
		if pod := lines(text(t, tree, units+"forum.pod")); !slices.Contains(pod, "Network=host") {
			t.Errorf("forum.pod has no line Network=host:\n%s", strings.Join(pod, "\n"))
		}
		for _, m := range []string{"forum-app", "forum-db"} {
			for _, l := range lines(text(t, tree, units+m+".container")) {
				if strings.HasPrefix(l, "Network=") {
					t.Errorf("%s.container has the line %q", m, l)
				}
			}
		}
	})
}

func TestPodUserRange(t *testing.T) {
	t.Run("Pod gets 65536 user IDs", func(t *testing.T) {
		userNS := func(image, unit string) (out []string) {
			for _, l := range lines(text(t, imageOf(t, load(t), image), units+unit)) {
				if strings.HasPrefix(l, "UserNS=") {
					out = append(out, l)
				}
			}
			return out
		}
		if got, want := userNS("db", "forum.pod"), []string{"UserNS=auto:size=65536"}; !slices.Equal(got, want) {
			t.Errorf("forum.pod holds %q, want %q", got, want)
		}
		if got := userNS("db", "forum-db.container"); got != nil {
			t.Errorf("forum-db.container holds %q, want no UserNS= line", got)
		}
		if got, want := userNS("web", "site.container"), []string{"UserNS=auto"}; !slices.Equal(got, want) {
			t.Errorf("site.container holds %q, want %q", got, want)
		}
	})
}

func TestBoundImages(t *testing.T) {
	t.Run("Bound image link per container", func(t *testing.T) {
		tree := image(t, "db")
		const dir = "usr/lib/bootc/bound-images.d/"
		var got []string
		for p, e := range tree {
			if strings.HasPrefix(p, dir) {
				got = append(got, p+" -> "+e.Link)
			}
		}
		slices.Sort(got)
		want := []string{
			dir + "forum-app.container -> /" + units + "forum-app.container",
			dir + "forum-db.container -> /" + units + "forum-db.container",
		}
		if !slices.Equal(got, want) {
			t.Errorf("links %q, want %q", got, want)
		}
	})
}

func TestRootfs(t *testing.T) {
	const keyfile = "etc/NetworkManager/system-connections/lan.nmconnection"
	tree := image(t, "web",
		write("layers/base/rootfs/"+keyfile, "[connection]\n"),
		write("images/web/rootfs/usr/local/bin/tool", "#!/bin/sh\n"),
		func(t *testing.T, dir string) {
			if err := os.Chmod(filepath.Join(dir, "images/web/rootfs/usr/local/bin/tool"), 0o755); err != nil {
				t.Fatal(err)
			}
			// The target does not exist in the repo: a followed link would fail.
			if err := os.Symlink("../usr/share/zoneinfo/UTC", filepath.Join(dir, "layers/base/rootfs/etc/localtime")); err != nil {
				t.Fatal(err)
			}
		})
	out := t.TempDir()
	if err := render.Write(tree, out); err != nil {
		t.Fatal(err)
	}
	mode := func(t *testing.T, p string) os.FileMode {
		t.Helper()
		fi, err := os.Lstat(filepath.Join(out, p))
		if err != nil {
			t.Fatal(err)
		}
		return fi.Mode()
	}
	t.Run("Keyfile gets mode 600", func(t *testing.T) {
		if got := mode(t, keyfile); got != 0o600 {
			t.Errorf("mode %o, want 600", got)
		}
	})
	t.Run("Other files keep 644 or 755", func(t *testing.T) {
		if a, b := mode(t, "etc/motd"), mode(t, "usr/local/bin/tool"); a != 0o644 || b != 0o755 {
			t.Errorf("modes %o and %o, want 644 and 755", a, b)
		}
	})
	t.Run("Symlink in rootfs", func(t *testing.T) {
		got, err := os.Readlink(filepath.Join(out, "etc/localtime"))
		if err != nil || got != "../usr/share/zoneinfo/UTC" {
			t.Errorf("link %q, err %v; want ../usr/share/zoneinfo/UTC", got, err)
		}
	})
}

func TestPin(t *testing.T) {
	tests := []struct{ name, ref, want string }{
		{"Image reference without a registry", "postgres:16", "docker.io/library/postgres@" + digest},
		{"Docker Hub name with a user", "grafana/grafana:10", "docker.io/grafana/grafana@" + digest},
		{"docker.io with a one-part name", "docker.io/influxdb:1.13", "docker.io/library/influxdb@" + digest},
		{"Registry with a port", "localhost:5000/x:1", "localhost:5000/x@" + digest},
		{"Registry with a two-part name and no tag", "lscr.io/a/b", "lscr.io/a/b@" + digest},
		{"Reference that already holds a digest", "registry.example.com/y:1@sha256:" + strings.Repeat("2", 64),
			"registry.example.com/y@sha256:" + strings.Repeat("2", 64)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tree := image(t, "web", replace(y, "registry.example.com/y:1", tt.ref))
			if got := lines(text(t, tree, units+"y.container")); !slices.Contains(got, "Image="+tt.want) {
				t.Errorf("no line Image=%s in:\n%s", tt.want, strings.Join(got, "\n"))
			}
		})
	}
	t.Run("Pin is asked for the full name and tag", func(t *testing.T) {
		var asked []string
		render.Image(load(t, replace(y, "registry.example.com/y:1", "postgres:16")), "web", func(ref string) (string, error) {
			asked = append(asked, ref)
			return digest, nil
		})
		if !slices.Contains(asked, "docker.io/library/postgres:16") {
			t.Errorf("pin was asked for %q, want docker.io/library/postgres:16 among them", asked)
		}
	})
	t.Run("Pin failure names the app", func(t *testing.T) {
		r := load(t)
		_, fails := render.Image(r, "web", func(ref string) (string, error) {
			if ref == "registry.example.com/y:1" {
				return "", errors.New("no such tag")
			}
			return digest, nil
		})
		if len(fails) != 1 || fails[0].Path != filepath.Join(r.Images["web"].Dir, "apps/y.yml") || !strings.Contains(fails[0].Msg, "no such tag") {
			t.Errorf("failures %v, want one at apps/y.yml that holds the pin's error", fails)
		}
	})
}

func TestHost(t *testing.T) {
	host := func(t *testing.T, muts ...mutation) render.Tree {
		t.Helper()
		tree, fails := render.Host(load(t, muts...), "web1")
		if len(fails) > 0 {
			t.Fatalf("render: %v", fails)
		}
		return tree
	}
	t.Run("Host gets its hostname and secrets", func(t *testing.T) {
		tree := host(t)
		want := map[string]string{
			"etc/hostname":                          "web1.example.com\n",
			"usr/share/stead/secrets/app.env.sops":  fixture(t, "hosts/web1/secrets/app.env.sops"),
			"usr/share/stead/secrets/site.env.sops": fixture(t, "hosts/web1/secrets/site.env.sops"),
		}
		got := map[string]string{}
		for p, e := range tree {
			got[p] = string(e.Data)
		}
		if !maps.Equal(got, want) {
			t.Errorf("host tree %q, want %q", got, want)
		}
	})
	t.Run("App named secrets beside a host's secrets", func(t *testing.T) {
		r := load(t,
			write("images/web/apps/secrets.yml", "image: registry.example.com/x:1\nmemory: 64M\n"),
			write("images/web/apps/secrets/site.env.sops", "KEY=x\n"))
		levels, fails := render.Image(r, "web", pin)
		tree, hostFails := render.Host(r, "web1")
		if len(fails) > 0 || len(hostFails) > 0 {
			t.Fatalf("render: %v %v", fails, hostFails)
		}
		if a, b := text(t, merged(levels), "usr/share/stead/apps/secrets/site.env.sops"), text(t, tree, "usr/share/stead/secrets/site.env.sops"); a != "KEY=x\n" || b != fixture(t, "hosts/web1/secrets/site.env.sops") {
			t.Errorf("the app's file is %q and the host's secret %q; want KEY=x and the host's site.env.sops", a, b)
		}
	})
	t.Run("Host rootfs replaces the hostname", func(t *testing.T) {
		tree := host(t, write("hosts/web1/rootfs/etc/hostname", "other.example.com\n"), write("hosts/web1/rootfs/etc/motd", "Host.\n"))
		if a, b := text(t, tree, "etc/hostname"), text(t, tree, "etc/motd"); a != "other.example.com\n" || b != "Host.\n" {
			t.Errorf("hostname %q and motd %q, want the host's rootfs files", a, b)
		}
	})
}

func quadlet(t *testing.T, tree render.Tree) string {
	t.Helper()
	dir := t.TempDir()
	if err := render.Write(tree, dir); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/usr/lib/systemd/system-generators/podman-system-generator", "-dryrun")
	cmd.Env = append(os.Environ(), "QUADLET_UNIT_DIRS="+filepath.Join(dir, units))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("quadlet: %v\n%s", err, out)
	}
	return string(out)
}

func TestQuadletAcceptsTheUnits(t *testing.T) {
	r := load(t, fileEntry, appKeys)
	for _, name := range slices.Sorted(maps.Keys(r.Images)) {
		t.Run(name, func(t *testing.T) {
			levels, fails := render.Image(r, name, pin)
			if len(fails) > 0 {
				t.Fatalf("render: %v", fails)
			}
			tree := merged(levels)
			out := quadlet(t, tree)
			made := 0
			for p := range tree {
				if svc, ok := strings.CutSuffix(strings.TrimPrefix(p, units), ".container"); ok && strings.HasPrefix(p, units) {
					made++
					if !strings.Contains(out, "---"+svc+".service---") {
						t.Errorf("quadlet made no %s.service:\n%s", svc, out)
					}
				}
			}
			if made == 0 {
				t.Errorf("image %s has no container unit", name)
			}
		})
	}
}

func TestQuadletKeepsTheWordsOfACommand(t *testing.T) {
	out := quadlet(t, image(t, "web", appKeys))
	// The words sh, -c, echo $HOME ${X} %F and a  b, as systemd reads them: $$ is $, %% is % and \x20 is a space.
	want := digest + ` sh -c "echo\x20$$HOME\x20$${X}\x20%%F" "a\x20\x20b"`
	if !slices.ContainsFunc(lines(out), func(l string) bool { return strings.HasPrefix(l, "ExecStart=") && strings.HasSuffix(l, want) }) {
		t.Errorf("no ExecStart= line ends with %s:\n%s", want, out)
	}
}

func TestEnvFile(t *testing.T) {
	t.Run("Environment value with special characters", func(t *testing.T) {
		const value = `"q" ${X} $ 50% \ b ` // with a trailing space
		tree := image(t, "web", write(y, "image: registry.example.com/y:1\nmemory: 64M\nenv:\n  V: '"+value+"'\n"))
		if got, want := text(t, tree, "usr/share/stead/env/y.env"), "V="+value+"\n"; got != want {
			t.Errorf("env file %q, want %q", got, want)
		}
		unit := lines(text(t, tree, units+"y.container"))
		if !slices.Contains(unit, "EnvironmentFile=/usr/share/stead/env/y.env") {
			t.Errorf("y.container has no line EnvironmentFile=/usr/share/stead/env/y.env:\n%s", strings.Join(unit, "\n"))
		}
		for _, l := range unit {
			if strings.HasPrefix(l, "Environment=") {
				t.Errorf("y.container has the line %q", l)
			}
		}
	})
}

func TestLevels(t *testing.T) {
	t.Run("One tree per layer, then the image", func(t *testing.T) {
		r := load(t,
			write("layers/base/apps/cache.yml", "image: registry.example.com/cache:1\nmemory: 64M\n"),
			write("layers/extra/rootfs/etc/extra.conf", "x\n"),
			replace("images/web/image.yml", "  - base\n", "  - base\n  - extra\n"),
			write("images/web/rootfs/etc/issue", "Web.\n"),
			write("images/web/Containerfile", "RUN useradd -r app\n"),
		)
		levels, fails := render.Image(r, "web", pin)
		if len(fails) > 0 {
			t.Fatalf("render: %v", fails)
		}
		if len(levels) != 3 {
			t.Fatalf("%d levels, want 3: base, extra and the image", len(levels))
		}
		for i, want := range [][]string{{"etc/motd"}, {"etc/extra.conf"}} {
			if got := slices.Sorted(maps.Keys(levels[i].Tree)); !slices.Equal(got, want) {
				t.Errorf("level %d holds %q, want only the layer's rootfs files %q", i, got, want)
			}
		}
		for i, want := range []render.Level{
			{Name: "layer base", Fragment: fixture(t, "layers/base/Containerfile")},
			{Name: "layer extra"},
			{Name: "image web", Fragment: "RUN useradd -r app\n"},
		} {
			if got := levels[i]; got.Name != want.Name || got.Fragment != want.Fragment {
				t.Errorf("level %d is %q with the fragment %q, want %q with %q", i, got.Name, got.Fragment, want.Name, want.Fragment)
			}
		}
		img := levels[2].Tree
		for _, p := range []string{"etc/issue", units + "cache.container", units + "site.container"} {
			if _, ok := img[p]; !ok {
				t.Errorf("the image level has no %s", p)
			}
		}
		if _, ok := img["etc/motd"]; ok {
			t.Errorf("the image level holds the layer file etc/motd")
		}
	})
}

// No t.Parallel here: the umask belongs to the whole process.
func TestWriteFolderModes(t *testing.T) {
	t.Run("Folders get mode 755", func(t *testing.T) {
		tree := image(t, "web")
		out := t.TempDir()
		defer syscall.Umask(syscall.Umask(0o077))
		if err := render.Write(tree, out); err != nil {
			t.Fatal(err)
		}
		folders := 0
		err := filepath.WalkDir(out, func(p string, d fs.DirEntry, err error) error {
			if err != nil || !d.IsDir() || p == out {
				return err
			}
			folders++
			info, err := d.Info()
			if err == nil && info.Mode().Perm() != 0o755 {
				t.Errorf("%s has mode %o, want 755", p, info.Mode().Perm())
			}
			return err
		})
		if err != nil || folders == 0 {
			t.Errorf("walked %d folders, err %v", folders, err)
		}
	})
}

// The check denies a raw quadlet key from repo.SteadQuadletKeys, so every key
// that render writes into a container unit has to be in that table. The keys of
// command, user, cap_add and tmpfs are not: a raw line may set them in an app without these.
func TestSteadQuadletKeys(t *testing.T) {
	r := load(t, fileEntry)
	own := map[string][]string{}
	for _, img := range r.Images {
		for _, a := range img.Apps {
			for _, c := range a.Containers {
				name := a.Name
				if a.Pod {
					name += "-" + c.Name
				}
				own[name+".container"] = slices.Concat(c.Quadlet.Unit, c.Quadlet.Container, c.Quadlet.Service)
			}
		}
	}
	parsed := 0
	for _, name := range slices.Sorted(maps.Keys(r.Images)) {
		tree := image(t, name, fileEntry)
		for _, p := range slices.Sorted(maps.Keys(tree)) {
			unit, ok := strings.CutPrefix(p, units)
			if !ok || !strings.HasSuffix(unit, ".container") {
				continue
			}
			parsed++
			extra := slices.Clone(own[unit])
			section := ""
			for _, l := range lines(string(tree[p].Data)) {
				if s, ok := strings.CutPrefix(l, "["); ok {
					section = strings.TrimSuffix(s, "]")
					continue
				}
				if l == "" || strings.HasPrefix(l, "#") || section != "Unit" && section != "Container" && section != "Service" {
					continue
				}
				if i := slices.Index(extra, l); i >= 0 {
					extra = slices.Delete(extra, i, i+1)
					continue
				}
				k, _, _ := strings.Cut(l, "=")
				if _, ok := repo.SteadQuadletKeys[k]; !ok {
					t.Errorf("%s: render writes [%s] %s=, which repo.SteadQuadletKeys lacks", unit, section, k)
				}
			}
		}
	}
	if parsed == 0 {
		t.Fatal("render made no container unit")
	}
}
