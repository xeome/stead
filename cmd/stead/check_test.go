package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

var devBin, relBin string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "stead-test")
	if err != nil {
		panic(err)
	}
	devBin, relBin = filepath.Join(dir, "stead-dev"), filepath.Join(dir, "stead-rel")
	for _, args := range [][]string{
		{"build", "-o", devBin, "."},
		{"build", "-ldflags", "-X main.version=9.9.9", "-o", relBin, "."},
	} {
		if out, err := exec.Command("go", args...).CombinedOutput(); err != nil {
			panic(string(out))
		}
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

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

func remove(p string) mutation {
	return func(t *testing.T, dir string) {
		if err := os.RemoveAll(filepath.Join(dir, p)); err != nil {
			t.Fatal(err)
		}
	}
}

func replace(p, old, new string) mutation {
	return func(t *testing.T, dir string) {
		p := filepath.Join(dir, p)
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if n := strings.Count(string(b), old); n != 1 {
			t.Fatalf("%s: %q found %d times", p, old, n)
		}
		write(p, strings.Replace(string(b), old, new, 1))(t, "/")
	}
}

func run(t *testing.T, bin string, muts ...mutation) (stdout []string, stderr string, code int) {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS("../../testdata/repos/valid")); err != nil {
		t.Fatal(err)
	}
	for _, m := range muts {
		m(t, dir)
	}
	cmd := exec.Command(bin, "check")
	cmd.Dir = dir
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	var ee *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &ee):
		code = ee.ExitCode()
	default:
		t.Fatal(err)
	}
	if s := strings.TrimRight(out.String(), "\n"); s != "" {
		stdout = strings.Split(s, "\n")
	}
	return stdout, errb.String(), code
}

func TestCheck(t *testing.T) {
	const (
		web   = "images/web/image.yml"
		site  = "images/web/apps/site.yml"
		forum = "images/db/apps/forum.yml"
		db1   = "hosts/db1/host.yml"
	)
	tests := []struct {
		name string
		muts []mutation
		want []string
	}{
		// stead-check
		{"Valid repo passes", nil, nil},
		{"Second document in host.yml", []mutation{write(db1, "image: db\nhostname: db1.example.com\n---\nimage: web\n")},
			[]string{"hosts/db1/host.yml:3: more than one document"}},
		{"Empty trailing document is ignored", []mutation{write(db1, "image: db\nhostname: db1.example.com\n---\n")}, nil},
		{"Second document after an empty one", []mutation{write(db1, "---\n---\nimage: db\n")}, []string{
			"hosts/db1/host.yml:1: image: required",
			"hosts/db1/host.yml:1: hostname: required",
			"hosts/db1/host.yml:2: more than one document",
		}},
		{"Broken second document", []mutation{write(db1, "image: db\nhostname: db1.example.com\n---\nimage: [web\n")},
			[]string{"hosts/db1/host.yml:3: did not find expected ',' or ']'"}},
		{"Wrong value in a flow mapping", []mutation{write("images/web/apps/y.yml", "{image: registry.example.com/y:1, port: eighty, host_port: 9000, memory: 64M}\n")},
			[]string{`images/web/apps/y.yml:1: port: want a whole number, got "eighty"`}},
		{"Faults in two files", []mutation{
			write("stead.yml", "version: 0.1.0\ncolour: blue\neditor_keys: [ssh-rsa AAAA]\n"),
			write(db1, "image: db\n"),
		}, []string{
			"hosts/db1/host.yml:1: hostname: required",
			"stead.yml:2: colour: unknown key",
			"stead.yml:3: editor_keys: not an age recipient: ssh-rsa AAAA",
		}},
		{"Unknown key", []mutation{replace(db1, "db1.example.com\n", "db1.example.com\ncolour: blue\n")},
			[]string{"hosts/db1/host.yml:3: colour: unknown key"}},
		{"Empty host.yml", []mutation{write(db1, "")},
			[]string{"hosts/db1/host.yml:1: image: required", "hosts/db1/host.yml:1: hostname: required"}},
		{"Comment-only host.yml", []mutation{write(db1, "# nothing yet\n")},
			[]string{"hosts/db1/host.yml:1: image: required", "hosts/db1/host.yml:1: hostname: required"}},
		{"Null host.yml", []mutation{write(db1, "~\n")},
			[]string{"hosts/db1/host.yml:1: image: required", "hosts/db1/host.yml:1: hostname: required"}},
		{"host.yml that is only a document marker", []mutation{write(db1, "---\n")},
			[]string{"hosts/db1/host.yml:1: image: required", "hosts/db1/host.yml:1: hostname: required"}},
		{"image.yml that is null", []mutation{write("images/db/image.yml", "null\n")},
			[]string{"images/db/image.yml:1: address: required", "images/db/image.yml:1: fedora: required"}},
		{"Broken YAML", []mutation{write(db1, "image: [db\nhostname: db1.example.com\n")},
			[]string{"hosts/db1/host.yml:1: did not find expected ',' or ']'"}},

		// repo-layout
		{"Missing stead.yml", []mutation{remove("stead.yml")}, []string{"stead.yml: missing"}},
		{"Other root entries are ignored", []mutation{
			write("README.md", "A stead repo.\n"),
			write("tests/smoke.sh", "#!/bin/sh\n"),
			write("plugins/ntfy/plugin.yml", "anything: [goes, here]\n"),
		}, nil},
		{"A file under hosts", []mutation{write("hosts/web.yml", "image: web\n")}, []string{"hosts/web.yml: not a folder"}},
		{"Image without image.yml", []mutation{remove("images/db/image.yml")}, []string{"images/db/image.yml: missing"}},
		{"Host without host.yml", []mutation{remove(db1)}, []string{"hosts/db1/host.yml: missing"}},
		{"Unexpected entry in an image folder", []mutation{write("images/web/notes.txt", "hi\n")},
			[]string{"images/web/notes.txt: unexpected entry"}},
		{"Unexpected entry in a host folder", []mutation{write("hosts/db1/apps/x.yml", "memory: 1G\n")},
			[]string{"hosts/db1/apps: unexpected entry"}},
		{"Containerfile that is a folder", []mutation{remove("layers/base/Containerfile"), write("layers/base/Containerfile/x", "")},
			[]string{"layers/base/Containerfile: not a file"}},
		{"Dot entries and nested files are ignored", []mutation{
			write("images/web/.editorconfig", "root = true\n"),
			write("images/web/apps/.keep", ""),
			write("layers/base/rootfs/etc/motd", "Welcome.\n"),
			write("hosts/web1/secrets/app.env.sops", "TOKEN=ENC[placeholder]\n"),
		}, nil},
		{"App folder without its file", []mutation{write("layers/base/apps/orphan/conf.txt", "x\n")},
			[]string{"layers/base/apps/orphan: no orphan.yml beside it"}},
		{"An apps entry that is a file", []mutation{remove("images/db/apps"), write("images/db/apps", "x\n")},
			[]string{"images/db/apps: not a folder"}},
		{"App file that is a folder", []mutation{write("images/web/apps/z.yml/conf.txt", "x\n")},
			[]string{"images/web/apps/z.yml: not a file"}},
		{"Unexpected entry in apps", []mutation{write("images/web/apps/notes.txt", "hi\n")},
			[]string{"images/web/apps/notes.txt: unexpected entry"}},
		{"Image app replaces a layer app", []mutation{
			write("layers/base/apps/x.yml", "image: registry.example.com/x:1\nport: 80\nhost_port: 9000\nmemory: 64M\n"),
			write("images/web/apps/x.yml", "image: registry.example.com/x:2\nport: 80\nhost_port: 9001\nmemory: 64M\n"),
			write("images/web/apps/y.yml", "image: registry.example.com/y:1\nport: 80\nhost_port: 9000\nmemory: 64M\n"),
		}, nil},
		{"Two layers hold the same app", []mutation{
			write("layers/extra/apps/x.yml", "image: registry.example.com/x:3\nmemory: 1G\n"),
			replace(web, "  - base\n", "  - base\n  - extra\n"),
		}, []string{"images/web/image.yml:5: image web: layers base and extra both hold app x"}},
		{"Two layers hold the same app and the image has none", []mutation{
			write("layers/extra/apps/x.yml", "image: registry.example.com/x:3\nmemory: 1G\n"),
			replace(web, "  - base\n", "  - base\n  - extra\n"),
			remove("images/web/apps/x.yml"),
			remove("images/web/apps/y.yml"),
		}, []string{
			"images/web/image.yml:5: image web: layers base and extra both hold app x",
		}},
		{"A layer imported twice", []mutation{replace(web, "  - base\n", "  - base\n  - base\n")},
			[]string{"images/web/image.yml:7: imports: base is named twice"}},
		{"Duplicate host_port across a layer and an image", []mutation{
			write("layers/base/apps/cache.yml", "image: registry.example.com/cache:1\nport: 80\nhost_port: 8080\nmemory: 1G\n"),
		}, []string{"images/web/image.yml:5: image web: apps cache and site both use host_port 8080"}},
		{"Same host_port in two images", []mutation{
			write("images/web/apps/cache.yml", "image: registry.example.com/cache:1\nport: 80\nhost_port: 9500\nmemory: 64M\n"),
			write("images/db/apps/cache.yml", "image: registry.example.com/cache:1\nport: 80\nhost_port: 9500\nmemory: 64M\n"),
		}, nil},
		{"Pod host_port collides with another app", []mutation{
			write("images/db/apps/other.yml", "image: registry.example.com/other:1\nport: 80\nhost_port: 8080\nmemory: 1G\n"),
		}, []string{"images/db/image.yml:1: image db: apps forum and other both use host_port 8080"}},

		// stead-yml
		{"stead.yml without version", []mutation{write("stead.yml", "release_branch: main\n")},
			[]string{"stead.yml:1: version: required"}},
		{"Editor key that is not an age recipient", []mutation{
			replace("stead.yml", "age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p", "ssh-ed25519 AAAAC3Nza"),
		}, []string{"stead.yml:4: editor_keys: not an age recipient: ssh-ed25519 AAAAC3Nza"}},
		{"Hardware key accepted", []mutation{
			write("stead.yml", "version: 0.1.0\neditor_keys:\n  - age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p\n  - age1yubikey1qwt50d05nh5vutpdzmlg5wn80xq5negm4uj9ghv0snvdd3yysf5yw3rhl3t\n"),
		}, nil},
		{"Editor key that is a map", []mutation{write("stead.yml", "version: 0.1.0\neditor_keys: [{a: b}]\n")},
			[]string{"stead.yml:2: editor_keys: want a string, got a map"}},
		{"release_branch is a list", []mutation{replace("stead.yml", "release_branch: main", "release_branch: [main]")},
			[]string{"stead.yml:2: release_branch: want a string, got a list"}},

		// image-yml
		{"image.yml without fedora", []mutation{write("images/db/image.yml", "address: registry.example.com/stead/db\n")},
			[]string{"images/db/image.yml:1: fedora: required"}},
		{"fedora is not a number", []mutation{replace(web, "fedora: 44", "fedora: forty")},
			[]string{`images/web/image.yml:2: fedora: want a whole number, got "forty"`}},
		{"Plugin settings are not checked", []mutation{
			write("images/db/image.yml", "address: registry.example.com/stead/db\nfedora: 44\nplugins:\n  ntfy: {topic: example, priority: [high, 5]}\n"),
		}, nil},
		{"Address without a path", []mutation{replace(web, "address: registry.example.com/stead/web", "address: web")},
			[]string{"images/web/image.yml:1: address: not registry/path: web"}},
		{"Relative data_root", []mutation{replace(web, "data_root: /var/lib/appdata", "data_root: var/lib/appdata")},
			[]string{"images/web/image.yml:4: data_root: not an absolute path: var/lib/appdata"}},
		{"Import of a missing layer", []mutation{replace(web, "  - base\n", "  - nope\n")},
			[]string{"images/web/image.yml:6: imports: no layer named nope"}},
		{"Registry other than public", []mutation{replace(web, "registry: public", "registry: private")},
			[]string{"images/web/image.yml:9: registry: must be public, not private"}},
		{"Network that is not a subnet", []mutation{replace(web, "10.89.0.0/24", "10.89.0.1/24")},
			[]string{"images/web/image.yml:10: network: not a subnet: 10.89.0.1/24"}},

		// host-yml
		{"host.yml without hostname", []mutation{write(db1, "image: db\n")},
			[]string{"hosts/db1/host.yml:1: hostname: required"}},
		{"test_host is not true or false", []mutation{replace("hosts/web1-test/host.yml", "test_host: true", "test_host: maybe")},
			[]string{`hosts/web1-test/host.yml:3: test_host: want true or false, got "maybe"`}},
		{"Host names a missing image", []mutation{replace(db1, "image: db", "image: nope")},
			[]string{"hosts/db1/host.yml:1: image: no image named nope"}},
		{"Host with secrets and no age_key", []mutation{
			replace("hosts/web1/host.yml", "age_key: age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p\n", ""),
		}, []string{"hosts/web1/host.yml:1: age_key: required, because the host has secrets/"}},

		{"Host age_key that is not an age recipient", []mutation{
			replace("hosts/web1/host.yml", "age_key: age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p", "age_key: hello"),
		}, []string{"hosts/web1/host.yml:3: age_key: not an age recipient: hello"}},

		// app-format
		{"App without image", []mutation{replace("images/web/apps/y.yml", "image: registry.example.com/y:1\n", "")},
			[]string{"images/web/apps/y.yml:1: image: required"}},
		{"Single app with host_port and no port", []mutation{replace("images/web/apps/y.yml", "port: 80\n", "")},
			[]string{"images/web/apps/y.yml:2: port: required, because host_port is set"}},
		{"Data volume that leaves its folder", []mutation{replace(site, "data/uploads:/uploads", "data/../../etc:/etc")},
			[]string{"images/web/apps/site.yml:6: volumes: data/../../etc:/etc leaves the app's folder"}},
		{"Config volume that leaves its folder", []mutation{replace(site, "config/conf.txt:/etc/site/conf.txt", "config/../../../hosts:/h")},
			[]string{"images/web/apps/site.yml:7: volumes: config/../../../hosts:/h leaves the app's folder"}},
		{"Quadlet key with spaces around =", []mutation{replace(site, "AddCapability=CHOWN", " Image = evil")},
			[]string{"images/web/apps/site.yml:21: quadlet: Image= is set by stead"}},
		{"Quadlet faults in three sections on one line", []mutation{
			replace(site, "quadlet:\n  Unit: [\"After=network-online.target\"]\n  Container:\n    - AddCapability=CHOWN\n  Service: [\"TimeoutStartSec=300\"]\n",
				"quadlet: {Service: [Image=x], Container: [Volume=/a:/a], Unit: [UserNS=keep-id]}\n"),
		}, []string{
			"images/web/apps/site.yml:18: quadlet: UserNS= is set by stead",
			"images/web/apps/site.yml:18: quadlet: Volume= is set by stead",
			"images/web/apps/site.yml:18: quadlet: Image= is set by stead",
		}},
		{"App without memory", []mutation{replace("images/web/apps/y.yml", "memory: 64M\n", "")},
			[]string{"images/web/apps/y.yml:1: memory: required"}},
		{"Unknown app key", []mutation{replace("images/web/apps/y.yml", "image: registry.example.com/y:1\n", "image: registry.example.com/y:1\ncaddy: {domain: files.example.com}\n")},
			[]string{"images/web/apps/y.yml:2: caddy: unknown key"}},
		{"Volume with an unknown source", []mutation{replace(site, "data/uploads:/uploads", "cache:/cache")},
			[]string{"images/web/apps/site.yml:6: volumes: bad volume cache:/cache, want data[/sub]:path[:ro], config[/file]:path or /host/path:path[:ro]"}},
		{"Config volume marked read-only", []mutation{replace(site, "config/conf.txt:/etc/site/conf.txt", "config/conf.txt:/etc/site/conf.txt:ro")},
			[]string{"images/web/apps/site.yml:7: volumes: bad volume config/conf.txt:/etc/site/conf.txt:ro, want data[/sub]:path[:ro], config[/file]:path or /host/path:path[:ro]"}},
		{"Volume with a relative container path", []mutation{replace(site, "data/uploads:/uploads", "data/uploads:uploads")},
			[]string{"images/web/apps/site.yml:6: volumes: bad volume data/uploads:uploads, want data[/sub]:path[:ro], config[/file]:path or /host/path:path[:ro]"}},
		{"Health without a scheme", []mutation{replace(site, "health: http://127.0.0.1:8080/health", "health: 127.0.0.1:8080/health")},
			[]string{"images/web/apps/site.yml:12: health: not a full URL: 127.0.0.1:8080/health"}},
		{"App network other than own", []mutation{replace(site, "network: own", "network: host")},
			[]string{"images/web/apps/site.yml:16: network: must be own, not host"}},
		{"Raw Volume= line", []mutation{replace(site, "AddCapability=CHOWN", "Volume=/srv:/srv")},
			[]string{"images/web/apps/site.yml:21: quadlet: Volume= is set by stead"}},
		{"Raw quadlet section that does not exist", []mutation{replace(site, "  Service:", "  Install:")},
			[]string{"images/web/apps/site.yml:22: Install: unknown key"}},
		{"Pod with every key", []mutation{write(forum, "host_port: 8080\nport: 3000\npublish: [\"2222:22\"]\nnetwork: own\nrollback: true\nautostart: true\ncontainers:\n  - image: registry.example.com/forum:2\n    health: http://127.0.0.1:3000/health\n    memory: 256M\n    cpus: 0.5\n    volumes: [data/files:/files, config/forum.ini:/etc/forum.ini]\n    env: {FORUM_DB: postgres}\n    secrets: [forum.env]\n    quadlet:\n      Container: [\"AddCapability=CHOWN\"]\n  - image: registry.example.com/postgres:16\n    port: 5432\n    memory: 512M\n    volumes: [data/postgres:/var/lib/postgresql/data]\n    secrets: [forum.env]\n")}, nil},
		{"Unknown key at pod level", []mutation{replace(forum, "host_port: 8080\n", "host_port: 8080\ncolour: blue\n")},
			[]string{"images/db/apps/forum.yml:2: colour: unknown key"}},
		{"Unknown key on a member", []mutation{replace(forum, "  - image: registry.example.com/forum:2\n", "  - image: registry.example.com/forum:2\n    colour: blue\n")},
			[]string{"images/db/apps/forum.yml:9: colour: unknown key"}},
		{"Member that is not a map", []mutation{write(forum, "host_port: 8080\nport: 3000\ncontainers: [foo]\n")},
			[]string{`images/db/apps/forum.yml:3: containers: want a map, got "foo"`}},
		{"Member key at pod level", []mutation{replace(forum, "host_port: 8080\n", "host_port: 8080\nmemory: 1G\n")},
			[]string{"images/db/apps/forum.yml:2: memory: set on each member, not on the pod"}},
		{"Member sets host_port", []mutation{replace(forum, "  - image: registry.example.com/forum:2\n", "  - image: registry.example.com/forum:2\n    host_port: 8081\n")},
			[]string{"images/db/apps/forum.yml:9: host_port: set on the pod, not on a member"}},
		{"Pod member without memory", []mutation{replace(forum, "    memory: 512M\n", "")},
			[]string{"images/db/apps/forum.yml:17: memory: required"}},
		{"host_root on a pod", []mutation{replace(forum, "host_port: 8080\n", "host_port: 8080\nhost_root: true\n")},
			[]string{"images/db/apps/forum.yml:2: host_root: not allowed in a pod"}},
		{"Pod with host_port and no port", []mutation{replace(forum, "host_port: 8080\nport: 3000\n", "host_port: 8080\n")},
			[]string{"images/db/apps/forum.yml:1: port: required, because host_port is set"}},
		{"Pod with port and no host_port", []mutation{replace(forum, "host_port: 8080\n", "")},
			[]string{"images/db/apps/forum.yml:1: host_port: required, because the pod sets port"}},
		{"Member without image", []mutation{replace(forum, "  - image: registry.example.com/postgres:16\n    port: 5432\n", "  - port: 5432\n")},
			[]string{"images/db/apps/forum.yml:17: image: required"}},
		{"Pod with no members", []mutation{write(forum, "host_port: 7000\nport: 3000\ncontainers: []\n")},
			[]string{"images/db/apps/forum.yml:3: containers: a pod needs at least one member"}},
		{"host_root on a member", []mutation{replace(forum, "  - image: registry.example.com/forum:2\n", "  - image: registry.example.com/forum:2\n    host_root: false\n")},
			[]string{"images/db/apps/forum.yml:9: host_root: not allowed in a pod"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, _, code := run(t, devBin, tt.muts...)
			wantCode := 0
			if tt.want != nil {
				wantCode = 1
			}
			if code != wantCode || !slices.Equal(got, tt.want) {
				t.Errorf("exit %d, stdout:\n%s\nwant exit %d, stdout:\n%s", code, strings.Join(got, "\n"), wantCode, strings.Join(tt.want, "\n"))
			}
		})
	}
}

func TestCheckVersion(t *testing.T) {
	tests := []struct {
		name       string
		bin        string
		muts       []mutation
		want       []string
		wantCode   int
		wantStderr bool
	}{
		{"Release CLI with the matching version", relBin,
			[]mutation{replace("stead.yml", "version: 0.1.0", "version: 9.9.9")}, nil, 0, false},
		{"Release CLI with another version", relBin, []mutation{write("stead.yml", "version: 0.1.0\n")},
			[]string{"stead.yml:1: version: 0.1.0 does not match stead 9.9.9"}, 1, false},
		{"Dev CLI warns", devBin, nil, nil, 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, stderr, code := run(t, tt.bin, tt.muts...)
			if code != tt.wantCode || !slices.Equal(got, tt.want) || (stderr != "") != tt.wantStderr {
				t.Errorf("exit %d, stdout %q, stderr %q; want exit %d, stdout %q, stderr set %v",
					code, got, stderr, tt.wantCode, tt.want, tt.wantStderr)
			}
		})
	}
}

func TestCheckRepoPathNotAFolder(t *testing.T) {
	p := filepath.Join(t.TempDir(), "stead.yml")
	write(p, "version: 0.1.0\n")(t, "/")
	out, err := exec.Command(devBin, "check", p).Output()
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 1 || string(out) != p+": not a folder\n" {
		t.Errorf("err %v, stdout %q; want exit 1, stdout %q", err, out, p+": not a folder\n")
	}
}
