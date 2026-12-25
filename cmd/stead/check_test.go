package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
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
		{"build", "-ldflags", "-X main.version=" + strings.TrimSuffix(version, "-dev") + "-dev", "-o", devBin, "."},
		{"build", "-ldflags", "-X main.version=9.9.9 -X main.commit=abc123", "-o", relBin, "."},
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
	return runEnv(t, bin, nil, muts...)
}

func runEnv(t *testing.T, bin string, env []string, muts ...mutation) (stdout []string, stderr string, code int) {
	t.Helper()
	return runRepo(t, bin, "valid", env, muts...)
}

func runRepo(t *testing.T, bin, fixture string, env []string, muts ...mutation) (stdout []string, stderr string, code int) {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS("../../testdata/repos/"+fixture)); err != nil {
		t.Fatal(err)
	}
	for _, m := range muts {
		m(t, dir)
	}
	cmd := exec.Command(bin, "check")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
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
		y     = "images/web/apps/y.yml"

		web1Host     = "hosts/web1/host.yml"
		siteSecret   = "hosts/web1/secrets/site.env.sops"
		appSecret    = "hosts/web1/secrets/app.env.sops"
		web1KeyShort = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOF85hyu/XRV//HL7LRji1wEWTgC8uDU0xhYe7N7IjEX"
		web1Key      = web1KeyShort + " root@web1"
		testKeyShort = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAINp8Jz1r7jLIsZtY/ive/ybo82Kj0IhBGcUrYPjFBF3j"
		testKey      = testKeyShort + " root@web1-test"
		yubikey      = "age1yubikey1qwt50d05nh5vutpdzmlg5wn80xq5negm4uj9ghv0snvdd3yysf5yw3rhl3t"
		otherAge     = "age1lggyhqrw2nlhcxprm67z43rta597azn8gknawjehu9d9dl0jq3yqqvfafg"
	)
	const badCommand = "command: want one line that is not empty and does not end in a backslash"
	const emptyWord = `command: want no empty word such as "", because quadlet cuts the command off there`
	const badEscape = `command: want a backslash only before a, b, f, n, r, t, v, s, \, " or '`
	const badEdge = "command: want no NUL or U+0080, and no white space other than a space or tab, such as a no-break space, at the start or end"
	// lines start at line 3 of the app file.
	app := func(name, lines string) mutation {
		return write("images/web/apps/"+name+".yml", "image: registry.example.com/x:1\nmemory: 64M\n"+lines)
	}
	long := strings.Repeat("K", 243) // stead-site_ and 243 make 254 characters
	tests := []struct {
		name string
		muts []mutation
		want []string
	}{
		// stead-check
		{"Valid repo passes", nil, nil},
		{"Second document in host.yml", []mutation{remove("hosts/db1/secrets"), write(db1, "image: db\nhostname: db1.example.com\n---\nimage: web\n")},
			[]string{"hosts/db1/host.yml:3: more than one document"}},
		{"Empty trailing document is ignored", []mutation{write(db1, "image: db\nhostname: db1.example.com\nssh_host_key: ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIFwntfzq/fuebz6OYBwyjFlkfQV6xYyz6dd2Zpu4on0F\n---\n")}, nil},
		{"Second document after an empty one", []mutation{remove("hosts/db1/secrets"), write(db1, "---\n---\nimage: db\n")}, []string{
			"hosts/db1/host.yml:1: image: required",
			"hosts/db1/host.yml:1: hostname: required",
			"hosts/db1/host.yml:2: more than one document",
		}},
		{"Broken second document", []mutation{write(db1, "image: db\nhostname: db1.example.com\n---\nimage: [web\n")},
			[]string{"hosts/db1/host.yml:3: did not find expected ',' or ']'"}},
		{"Wrong value in a flow mapping", []mutation{write("images/web/apps/y.yml", "{image: registry.example.com/y:1, port: eighty, host_port: 9000, memory: 64M}\n")},
			[]string{`images/web/apps/y.yml:1: port: want a whole number, got "eighty"`}},
		{"Faults in two files", []mutation{
			remove("hosts/db1/secrets"),
			write("stead.yml", "version: 0.1.0\ncolour: blue\neditor_keys: [ssh-rsa AAAA]\n"),
			write(db1, "image: db\n"),
		}, []string{
			"hosts/db1/host.yml:1: hostname: required",
			"stead.yml:2: colour: unknown key",
			"stead.yml:3: editor_keys: not an age recipient: ssh-rsa AAAA",
		}},
		{"Unknown key", []mutation{replace(db1, "db1.example.com\n", "db1.example.com\ncolour: blue\n")},
			[]string{"hosts/db1/host.yml:3: colour: unknown key"}},
		{"Empty host.yml", []mutation{remove("hosts/db1/secrets"), write(db1, "")},
			[]string{"hosts/db1/host.yml:1: image: required", "hosts/db1/host.yml:1: hostname: required"}},
		{"Comment-only host.yml", []mutation{remove("hosts/db1/secrets"), write(db1, "# nothing yet\n")},
			[]string{"hosts/db1/host.yml:1: image: required", "hosts/db1/host.yml:1: hostname: required"}},
		{"Null host.yml", []mutation{remove("hosts/db1/secrets"), write(db1, "~\n")},
			[]string{"hosts/db1/host.yml:1: image: required", "hosts/db1/host.yml:1: hostname: required"}},
		{"host.yml that is only a document marker", []mutation{remove("hosts/db1/secrets"), write(db1, "---\n")},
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
			write("hosts/web1/secrets/.keep", ""),
		}, nil},
		{"age.key.age in a host folder", []mutation{write("hosts/web1/age.key.age", "x\n")},
			[]string{"hosts/web1/age.key.age: unexpected entry"}},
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
		}, []string{"images/web/image.yml:5: image web: apps cache and site both use host port 8080/tcp"}},
		{"Same host_port in two images", []mutation{
			write("images/web/apps/cache.yml", "image: registry.example.com/cache:1\nport: 80\nhost_port: 9500\nmemory: 64M\n"),
			write("images/db/apps/cache.yml", "image: registry.example.com/cache:1\nport: 80\nhost_port: 9500\nmemory: 64M\n"),
		}, nil},
		{"Pod host_port collides with another app", []mutation{
			write("images/db/apps/other.yml", "image: registry.example.com/other:1\nport: 80\nhost_port: 8080\nmemory: 1G\n"),
		}, []string{"images/db/image.yml:1: image db: apps forum and other both use host port 8080/tcp"}},
		{"Publish port collides with a host_port", []mutation{
			write("images/web/apps/cache.yml", "image: registry.example.com/cache:1\nmemory: 64M\npublish: [\"0.0.0.0:8080:80\"]\n"),
		}, []string{"images/web/image.yml:5: image web: apps cache and site both use host port 8080/tcp"}},
		{"Same port number on tcp and udp", []mutation{
			write("images/web/apps/cache.yml", "image: registry.example.com/cache:1\nmemory: 64M\npublish: [\"0.0.0.0:8080:80/udp\", \"[::1]:2222:22\", \"127.0.0.1:2222:22/udp\"]\n"),
		}, nil},
		{"One app uses a host port twice", []mutation{replace(site, "0.0.0.0:27015:27015/udp", "0.0.0.0:8080:8081")},
			[]string{"images/web/image.yml:5: image web: app site uses host port 8080/tcp twice"}},
		{"Bad publish value", []mutation{replace(site, "0.0.0.0:27015:27015/udp", "0.0.0.0:8080:http")},
			[]string{"images/web/apps/site.yml:4: publish: want ip:host:container[/proto]"}},
		{"Publish without an address", []mutation{replace(site, "0.0.0.0:27015:27015/udp", "2222:22")},
			[]string{"images/web/apps/site.yml:4: publish: want ip:host:container[/proto]"}},
		{"Publish with only a container port", []mutation{replace(site, "\"0.0.0.0:27015:27015/udp\"", "\"53\"")},
			[]string{"images/web/apps/site.yml:4: publish: want ip:host:container[/proto]"}},
		{"Publish with a port range", []mutation{replace(site, "0.0.0.0:27015:27015/udp", "127.0.0.1:7000-7001:7000-7001")},
			[]string{"images/web/apps/site.yml:4: publish: want ip:host:container[/proto]"}},
		{"Publish with an IPv6 address without brackets", []mutation{replace(site, "0.0.0.0:27015:27015/udp", "::1:2222:22")},
			[]string{"images/web/apps/site.yml:4: publish: want ip:host:container[/proto]"}},
		{"Config volume source that does not exist", []mutation{replace(site, "config/conf.txt:/etc/site/conf.txt", "config/nope.txt:/etc/site/conf.txt")},
			[]string{"images/web/apps/site.yml:7: volumes: config/nope.txt:/etc/site/conf.txt: no apps/site/nope.txt"}},
		{"Config volume of an app with no folder", []mutation{replace("images/web/apps/y.yml", "memory: 64M\n", "memory: 64M\nvolumes: [\"config:/etc/y\"]\n")},
			[]string{"images/web/apps/y.yml:5: volumes: config:/etc/y: no apps/y"}},

		{"Two layers hold the same file", []mutation{
			write("layers/extra/rootfs/etc/motd", "Extra.\n"),
			replace(web, "  - base\n", "  - base\n  - extra\n"),
		}, []string{"layers/extra/rootfs/etc/motd: image web: layers base and extra both hold this file"}},
		{"rootfs file at a generated path", []mutation{write("layers/base/rootfs/usr/lib/tmpfiles.d/stead-apps.conf", "d /srv 0755 root root -\n")},
			[]string{"layers/base/rootfs/usr/lib/tmpfiles.d/stead-apps.conf: stead generates this file for image web"}},
		{"Host rootfs file at a generated path", []mutation{
			write("hosts/web1/rootfs/usr/share/containers/systemd/site.container", "[Container]\n"),
			write("hosts/web1/rootfs/usr/share/stead/secrets/site.env.sops", "KEY=x\n"),
			write("hosts/web1/rootfs/etc/hostname", "other.example.com\n"),
		}, []string{
			"hosts/web1/rootfs/usr/share/containers/systemd/site.container: stead generates this file for host web1",
			"hosts/web1/rootfs/usr/share/stead/secrets/site.env.sops: stead generates this file for host web1",
		}},
		{"rootfs file at the path of a host file", []mutation{
			write("layers/base/rootfs/usr/libexec/stead/update", "#!/bin/sh\n"),
			write("hosts/db1/rootfs/usr/lib/stead/registry", "other.example.com\n"),
		}, []string{
			"hosts/db1/rootfs/usr/lib/stead/registry: stead generates this file for host db1",
			"layers/base/rootfs/usr/libexec/stead/update: stead generates this file for image web",
		}},
		{"rootfs file at the secret-files path", []mutation{write("hosts/db1/rootfs/usr/lib/stead/secret-files", "x K\n")},
			[]string{"hosts/db1/rootfs/usr/lib/stead/secret-files: stead generates this file for host db1"}},
		{"rootfs timer in an image without an update time", []mutation{
			write("images/db/rootfs/usr/lib/systemd/system/stead-update.timer", "[Timer]\nOnCalendar=daily\n"),
		}, []string{"images/db/rootfs/usr/lib/systemd/system/stead-update.timer: stead generates this file for image db"}},
		{"Pod member with the name of another app", []mutation{
			write("images/db/apps/forum-db.yml", "image: registry.example.com/postgres:16\nmemory: 64M\n"),
		}, []string{"images/db: pod forum's member db and app forum-db both take the name forum-db"}},
		{"Pod member named infra", []mutation{replace(forum, "name: db", "name: infra")},
			[]string{"images/db: pod forum's infra container and pod forum's member infra both take the name forum-infra"}},
		{"App with the name of a pod's unit", []mutation{
			write("images/db/apps/forum-pod.yml", "image: registry.example.com/x:1\nmemory: 64M\n"),
		}, []string{"images/db: pod forum and app forum-pod both take the name forum-pod"}},
		{"App with the name of a network's unit", []mutation{
			write("images/web/apps/site-network.yml", "image: registry.example.com/x:1\nmemory: 64M\n"),
		}, []string{"images/web: app site's network and app site-network both take the name site-network"}},
		{"App named stead on its own network", []mutation{
			write("images/db/apps/stead.yml", "image: registry.example.com/x:1\nmemory: 64M\nnetwork: own\n"),
		}, []string{"images/db: the shared network and app stead's network both take the name stead-network"}},
		{"App folder with the name of a host secret", []mutation{
			write("images/web/apps/secrets.yml", "image: registry.example.com/x:1\nmemory: 64M\n"),
			write("images/web/apps/secrets/site.env.sops", "KEY=x\n"),
		}, nil},
		{"Render failure beside a format failure", []mutation{
			remove("hosts/db1/secrets"),
			write(db1, "image: db\n"),
			write("layers/extra/rootfs/etc/motd", "Extra.\n"),
			replace(web, "  - base\n", "  - base\n  - extra\n"),
		}, []string{
			"hosts/db1/host.yml:1: hostname: required",
			"layers/extra/rootfs/etc/motd: image web: layers base and extra both hold this file",
		}},
		{"A broken image is not rendered", []mutation{
			write("layers/extra/rootfs/etc/motd", "Extra.\n"),
			replace(web, "  - base\n", "  - base\n  - extra\n  - nope\n"),
		}, []string{"images/web/image.yml:8: imports: no layer named nope"}},

		// stead-yml
		{"stead.yml without version", []mutation{write("stead.yml", "release_branch: main\neditor_keys: [age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p]\n")},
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
		{"Address without a registry host", []mutation{replace(web, "address: registry.example.com/stead/web", "address: user/img")},
			[]string{"images/web/image.yml:1: address: not registry/path: user/img"}},
		{"Relative data_root", []mutation{replace(web, "data_root: /var/lib/appdata", "data_root: var/lib/appdata")},
			[]string{"images/web/image.yml:4: data_root: bad path var/lib/appdata, want an absolute path of letters, digits, ., _ and -, with no . or .. segment and no / at the end"}},
		{"Import of a missing layer", []mutation{replace(web, "  - base\n", "  - nope\n")},
			[]string{"images/web/image.yml:6: imports: no layer named nope"}},
		{"public is not true or false", []mutation{replace(web, "public: true", "public: maybe")},
			[]string{`images/web/image.yml:9: public: want true or false, got "maybe"`}},
		{"Subnet with host bits set", []mutation{replace(web, "10.89.0.0/24", "10.89.0.1/24")},
			[]string{"images/web/image.yml:10: subnet: not a subnet: 10.89.0.1/24"}},
		{"image.yml network key", []mutation{replace(web, "subnet:", "network:")},
			[]string{"images/web/image.yml:10: network: unknown key"}},

		// host-yml
		{"host.yml without hostname", []mutation{remove("hosts/db1/secrets"), write(db1, "image: db\n")},
			[]string{"hosts/db1/host.yml:1: hostname: required"}},
		{"test_host is not true or false", []mutation{replace("hosts/web1-test/host.yml", "test_host: true", "test_host: maybe")},
			[]string{`hosts/web1-test/host.yml:3: test_host: want true or false, got "maybe"`}},
		{"Host names a missing image", []mutation{replace(db1, "image: db", "image: nope")},
			[]string{"hosts/db1/host.yml:1: image: no image named nope"}},
		{"Host with secrets and no ssh_host_key", []mutation{replace(web1Host, "ssh_host_key: "+web1Key+"\n", "")},
			[]string{"hosts/web1/host.yml:1: ssh_host_key: required, because the host has secrets/"}},
		{"Host ssh_host_key that is not an ssh-ed25519 key", []mutation{replace(web1Host, web1Key, "hello")},
			[]string{"hosts/web1/host.yml:3: ssh_host_key: not an ssh-ed25519 public key: hello"}},
		{"ssh_host_key that is an RSA key", []mutation{replace(web1Host, web1Key, "ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABAQC7")},
			[]string{"hosts/web1/host.yml:3: ssh_host_key: not an ssh-ed25519 public key: ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABAQC7"}},
		{"ssh_host_key with a cut key", []mutation{replace(web1Host, web1Key, "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOF85hyu")},
			[]string{"hosts/web1/host.yml:3: ssh_host_key: not an ssh-ed25519 public key: ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOF85hyu"}},
		{"Host without secrets needs no ssh_host_key", []mutation{
			remove("hosts/web1/secrets"), replace(web1Host, "ssh_host_key: "+web1Key+"\n", ""), replace(site, "secrets: [site]\n", ""),
		}, nil},

		// stead-check: secrets
		{"Secret file missing an editor key", []mutation{replace(siteSecret, "sops_age__list_2__map_enc=placeholder\nsops_age__list_2__map_recipient="+yubikey+"\n", "")},
			[]string{"hosts/web1/secrets/site.env.sops: missing recipient " + yubikey}},
		{"Secret file with an extra recipient", []mutation{replace(siteSecret, "sops_unencrypted_suffix=", "sops_age__list_3__map_recipient="+otherAge+"\nsops_unencrypted_suffix=")},
			[]string{"hosts/web1/secrets/site.env.sops:8: extra recipient " + otherAge}},
		{"Secret files encrypted to an old host key", []mutation{replace(web1Host, web1Key, testKey)}, []string{
			"hosts/web1/secrets/app.env.sops: missing recipient " + testKeyShort,
			"hosts/web1/secrets/app.env.sops:3: extra recipient " + web1KeyShort,
			"hosts/web1/secrets/site.env.sops: missing recipient " + testKeyShort,
			"hosts/web1/secrets/site.env.sops:3: extra recipient " + web1KeyShort,
		}},
		{"Secret file with a recipient of another kind", []mutation{replace(siteSecret, "sops_unencrypted_suffix=", "sops_pgp__list_0__map_enc=placeholder\nsops_pgp__list_0__map_fp=85D77543B3D624B63CEA9E6DBC17301B491B3F21\n"+
			"sops_kms__list_0__map_arn=arn:aws:kms:us-east-1:111122223333:key/placeholder\nsops_kms__list_0__map_context__map_Foo=bar\nsops_kms__list_0__map_enc=placeholder\nsops_unencrypted_suffix=")},
			[]string{"hosts/web1/secrets/site.env.sops:8: extra recipient of type pgp", "hosts/web1/secrets/site.env.sops:10: extra recipient of type kms"}},
		{"Secret files without editor keys", []mutation{write("stead.yml", "version: 0.1.0\n")},
			[]string{"stead.yml: editor_keys: required, because hosts have secrets/"}},
		{"Plaintext value in a sops file", []mutation{replace(appSecret, "type:str]\n", "type:str]\nEMPTY=\nX_unencrypted=v\nPASSWORD=hunter2\n")},
			[]string{"hosts/web1/secrets/app.env.sops:4: PASSWORD: plaintext value"}},
		{"Plaintext value in a sops file with another selector", []mutation{
			replace(appSecret, "type:str]\n", "type:str]\nPASSWORD=hunter2\n"),
			replace(appSecret, "sops_unencrypted_suffix=_unencrypted", "sops_encrypted_regex=^TOKEN$"),
		}, []string{
			"hosts/web1/secrets/app.env.sops:2: PASSWORD: plaintext value",
			"hosts/web1/secrets/app.env.sops:9: sops_encrypted_regex: set outside stead; copy its values (sops decrypt --input-type dotenv --output-type dotenv hosts/web1/secrets/app.env.sops), delete it and run stead secret edit web1 app",
		}},
		{"Unencrypted suffix set outside stead", []mutation{
			replace(appSecret, "type:str]\n", "type:str]\nPASSWORD=hunter2\n"),
			replace(appSecret, "sops_unencrypted_suffix=_unencrypted", "sops_unencrypted_suffix=RD"),
		}, []string{
			"hosts/web1/secrets/app.env.sops:2: PASSWORD: plaintext value",
			"hosts/web1/secrets/app.env.sops:9: sops_unencrypted_suffix: set outside stead; copy its values (sops decrypt --input-type dotenv --output-type dotenv hosts/web1/secrets/app.env.sops), delete it and run stead secret edit web1 app",
		}},
		{"Plaintext secret file", []mutation{write(appSecret, "TOKEN=hunter2\n")},
			[]string{"hosts/web1/secrets/app.env.sops: plaintext: no sops metadata"}},
		{"Plaintext secret beside a host.yml fault", []mutation{write(appSecret, "TOKEN=hunter2\n"), write(web1Host, "image: web\n")}, []string{
			"hosts/web1/host.yml:1: hostname: required",
			"hosts/web1/host.yml:1: ssh_host_key: required, because the host has secrets/",
			"hosts/web1/secrets/app.env.sops: plaintext: no sops metadata",
		}},
		{"Secret file with another name", []mutation{write("hosts/web1/secrets/notes.txt", "x\n")},
			[]string{"hosts/web1/secrets/notes.txt: not a secret file: want <name>.env.sops"}},
		{"Secret file with an uppercase name", []mutation{write("hosts/web1/secrets/Site.env.sops", "x\n")},
			[]string{"hosts/web1/secrets/Site.env.sops: not a secret file: want <name>.env.sops"}},
		{"Key name in two secret files", []mutation{replace(appSecret, "TOKEN=", "KEY=")},
			[]string{"hosts/web1/secrets/site.env.sops:1: KEY: also in app.env.sops"}},
		{"App secret missing on a host", []mutation{remove("hosts/web1-test/secrets/site.env.sops")},
			[]string{"hosts/web1-test/host.yml: secrets/site.env.sops: missing, app site lists secret site"}},
		{"Secret file entry with a KEY that every host holds", []mutation{replace(site, "secrets: [site]", "secrets: [site/KEY:/run/secrets/key, site]")}, nil},
		{"App secret KEY missing on a host", []mutation{replace(site, "secrets: [site]", "secrets: [site/KEY:/run/secrets/key, site/URL:/run/secrets/url, site/URL:/run/url]")}, []string{
			"hosts/web1-test/host.yml: secrets/site.env.sops: URL: missing, app site lists secret site/URL",
			"hosts/web1/host.yml: secrets/site.env.sops: URL: missing, app site lists secret site/URL",
		}},
		{"Secret file missing for a file entry", []mutation{replace(site, "secrets: [site]", "secrets: [site/KEY:/run/secrets/key, site/URL:/run/secrets/url]"), remove("hosts/web1-test/secrets/site.env.sops")}, []string{
			"hosts/web1-test/host.yml: secrets/site.env.sops: missing, app site lists secret site",
			"hosts/web1/host.yml: secrets/site.env.sops: URL: missing, app site lists secret site/URL",
		}},
		{"Pod secret missing on a host", []mutation{remove("hosts/db1/secrets/forum.env.sops")},
			[]string{"hosts/db1/host.yml: secrets/forum.env.sops: missing, app forum lists secret forum"}},
		{"Private registry without its login", []mutation{remove("hosts/db1/secrets/registry.env.sops")},
			[]string{"hosts/db1/host.yml: secrets/registry.env.sops: missing, because image db does not set public: true"}},
		{"Registry login without REGISTRY_TOKEN", []mutation{replace("hosts/db1/secrets/registry.env.sops", "REGISTRY_TOKEN=", "REGISTRY_TOKN=")},
			[]string{"hosts/db1/host.yml: secrets/registry.env.sops: REGISTRY_TOKEN: missing"}},
		{"A host missing a secret is not rendered", []mutation{
			remove("hosts/db1/secrets/registry.env.sops"),
			write("hosts/db1/rootfs/usr/lib/stead/registry", "other.example.com\n"),
		}, []string{"hosts/db1/host.yml: secrets/registry.env.sops: missing, because image db does not set public: true"}},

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
		{"Unknown app key", []mutation{bell, replace("images/web/apps/y.yml", "image: registry.example.com/y:1\n", "image: registry.example.com/y:1\nbell: {sound: ding}\n")},
			[]string{"images/web/apps/y.yml:2: bell: image web does not list plugin bell"}},
		{"an app key of a plugin that the image lists", []mutation{bell, plugin(web, "  bell: {}\n"),
			replace("images/web/apps/y.yml", "image: registry.example.com/y:1\n", "image: registry.example.com/y:1\nbell: {sound: ding}\n")}, nil},
		{"App key that no plugin defines", []mutation{replace("images/web/apps/y.yml", "image: registry.example.com/y:1\n", "image: registry.example.com/y:1\ncolour: red\n")},
			[]string{"images/web/apps/y.yml:2: colour: unknown key"}},
		{"Volume with an unknown source", []mutation{replace(site, "data/uploads:/uploads", "cache:/cache")},
			[]string{"images/web/apps/site.yml:6: volumes: bad volume cache:/cache, want data[/sub]:path[:ro], config[/file]:path or /host/path:path[:ro]"}},
		{"Config volume marked read-only", []mutation{replace(site, "config/conf.txt:/etc/site/conf.txt", "config/conf.txt:/etc/site/conf.txt:ro")},
			[]string{"images/web/apps/site.yml:7: volumes: bad volume config/conf.txt:/etc/site/conf.txt:ro, want data[/sub]:path[:ro], config[/file]:path or /host/path:path[:ro]"}},
		{"Volume with a relative container path", []mutation{replace(site, "data/uploads:/uploads", "data/uploads:uploads")},
			[]string{"images/web/apps/site.yml:6: volumes: bad volume data/uploads:uploads, want data[/sub]:path[:ro], config[/file]:path or /host/path:path[:ro]"}},
		{"Health without a scheme", []mutation{replace(site, "health: http://127.0.0.1:8080/health", "health: 127.0.0.1:8080/health")},
			[]string{"images/web/apps/site.yml:12: health: not a full URL: 127.0.0.1:8080/health"}},
		{"App network other than own or host", []mutation{replace(site, "network: own", "network: bridge")},
			[]string{"images/web/apps/site.yml:16: network: must be own or host, not bridge"}},
		{"Host network with host_port", []mutation{replace("images/web/apps/y.yml", "port: 80\n", ""), replace("images/web/apps/y.yml", "memory: 64M\n", "memory: 64M\nnetwork: host\n")}, nil},
		{"Host network with port", []mutation{replace("images/web/apps/y.yml", "memory: 64M\n", "memory: 64M\nnetwork: host\n")},
			[]string{"images/web/apps/y.yml:2: port: not allowed with network: host"}},
		{"Host network with publish", []mutation{
			write("images/web/apps/cache.yml", "image: registry.example.com/cache:1\nmemory: 64M\nnetwork: host\npublish: [\"0.0.0.0:53:53/udp\"]\n"),
		}, []string{"images/web/apps/cache.yml:4: publish: not allowed with network: host"}},
		{"Health URL of a host network app", []mutation{
			write("images/web/apps/cache.yml", "image: registry.example.com/cache:1\nmemory: 64M\nnetwork: host\nhealth: http://127.0.0.1:7000/\n"),
		}, nil},
		{"Raw Volume= line", []mutation{replace(site, "AddCapability=CHOWN", "Volume=/srv:/srv")},
			[]string{"images/web/apps/site.yml:21: quadlet: Volume= is set by stead"}},
		{"Raw Secret= line", []mutation{replace(site, "AddCapability=CHOWN", "Secret=tok,type=env,target=TOK")}, nil},
		{"Empty raw Secret= line", []mutation{replace(site, "AddCapability=CHOWN", "Secret=")},
			[]string{"images/web/apps/site.yml:21: quadlet: an empty Secret= clears what stead sets"}},
		{"Secret entry with a bad KEY", []mutation{replace(site, "secrets: [site]", "secrets: [site/1KEY:/run/secrets/k]")},
			[]string{"images/web/apps/site.yml:17: secrets: site/1KEY:/run/secrets/k: bad KEY 1KEY, want letters, digits and _, not starting with a digit"}},
		{"Malformed secret entries", []mutation{replace(site, "secrets: [site]", "secrets:\n  - site/KEY\n  - /KEY:/k\n  - site/:/k\n  - site/KEY:/run/k\n  - site:x/KEY\n")}, []string{
			"images/web/apps/site.yml:18: secrets: bad secret site/KEY, want <name> or <file>/<KEY>:<path>",
			"images/web/apps/site.yml:19: secrets: bad secret /KEY:/k, want <name> or <file>/<KEY>:<path>",
			"images/web/apps/site.yml:20: secrets: bad secret site/:/k, want <name> or <file>/<KEY>:<path>",
			"images/web/apps/site.yml:22: secrets: bad secret site:x/KEY, want <name> or <file>/<KEY>:<path>",
		}},
		{"Secret entries with bad paths", []mutation{replace(site, "secrets: [site]", "secrets:\n  - site/KEY:run/k\n  - site/KEY:/run/../k\n  - site/KEY:/run/./k\n  - site/KEY:/run/k/\n")}, []string{
			"images/web/apps/site.yml:18: secrets: site/KEY:run/k: bad path run/k, want an absolute path of letters, digits, ., _ and -, with no . or .. segment",
			"images/web/apps/site.yml:19: secrets: site/KEY:/run/../k: bad path /run/../k, want an absolute path of letters, digits, ., _ and -, with no . or .. segment",
			"images/web/apps/site.yml:20: secrets: site/KEY:/run/./k: bad path /run/./k, want an absolute path of letters, digits, ., _ and -, with no . or .. segment",
			"images/web/apps/site.yml:21: secrets: site/KEY:/run/k/: bad path /run/k/, want an absolute path of letters, digits, ., _ and -, with no . or .. segment",
		}},
		{"Secret target shared with a volume", []mutation{replace(site, "secrets: [site]", "secrets: [site/KEY:/uploads]"), replace(site, "data/uploads:/uploads", "data/uploads:/uploads/")},
			[]string{"images/web/apps/site.yml:17: secrets: site/KEY:/uploads: /uploads is also the target of data/uploads:/uploads/"}},
		{"Two secret entries with one target", []mutation{replace(site, "secrets: [site]", "secrets:\n  - site/KEY:/run/k\n  - site/OTHER:/run/k\n")},
			[]string{"images/web/apps/site.yml:19: secrets: site/OTHER:/run/k: /run/k is also the target of site/KEY:/run/k"}},
		{"Secret entry with a long podman name", []mutation{replace(site, "secrets: [site]", "secrets: [site/"+long+":/k]")},
			[]string{"images/web/apps/site.yml:17: secrets: site/" + long + ":/k: the podman secret name stead-site_" + long + " is over 253 characters"}},
		{"Raw quadlet section that does not exist", []mutation{replace(site, "  Service:", "  Install:")},
			[]string{"images/web/apps/site.yml:22: Install: unknown key"}},
		{"Pod with every key", []mutation{write(forum, "host_port: 8080\nport: 3000\npublish: [\"0.0.0.0:2222:22\"]\nnetwork: own\nrollback: true\nautostart: true\ncontainers:\n  - image: registry.example.com/forum:2\n    name: app\n    health: http://127.0.0.1:8080/health\n    memory: 256M\n    cpus: 0.5\n    command: server --port 3000\n    user: 1000:1000\n    cap_add: [CHOWN]\n    tmpfs: [/run]\n    volumes: [data/files:/files, config/forum.ini:/etc/forum.ini]\n    env: {FORUM_DB: postgres}\n    secrets: [forum]\n    quadlet:\n      Container: [\"AddCapability=CHOWN\"]\n  - image: registry.example.com/postgres:16\n    name: db\n    memory: 512M\n    volumes: [data/postgres:/var/lib/postgresql/data]\n    secrets: [forum]\n")}, nil},
		{"Bad command values", []mutation{
			app("a", "command:\n"), app("b", "command: ' '\n"), app("c", "command: |\n  run\n"), app("d", "command: 'run \\ '\n"),
			app("e", "command: [run]\n"),
		}, []string{
			"images/web/apps/a.yml:3: " + badCommand,
			"images/web/apps/b.yml:3: " + badCommand,
			"images/web/apps/c.yml:3: " + badCommand,
			"images/web/apps/d.yml:3: " + badCommand,
			"images/web/apps/e.yml:3: command: want a string, got a list",
		}},
		{"Command with a line break", []mutation{app("a", "command: \"run\\nnow\"\n")}, []string{"images/web/apps/a.yml:3: " + badCommand}},
		{"Command with an empty word", []mutation{app("a", "command: redis-server --save \"\" --appendonly no\n")},
			[]string{"images/web/apps/a.yml:3: " + emptyWord}},
		{"Other commands with an empty word", []mutation{
			app("a", "command: run ''\n"), app("b", "command: '\"\" run'\n"), app("c", "command: run a\t''\"\" b\n"), app("d", "command: run \"it's\" '' b\n"),
		}, []string{
			"images/web/apps/a.yml:3: " + emptyWord,
			"images/web/apps/b.yml:3: " + emptyWord,
			"images/web/apps/c.yml:3: " + emptyWord,
			"images/web/apps/d.yml:3: " + emptyWord,
		}},
		{"Command with an escape that quadlet does not know", []mutation{app("a", "command: echo \\$HOME\n")},
			[]string{"images/web/apps/a.yml:3: " + badEscape}},
		{"Other commands with a bad escape", []mutation{
			app("a", "command: echo \\x24HOME\n"), app("b", "command: echo \\044HOME\n"), app("c", "command: echo \\u0024HOME\n"),
			app("d", "command: echo '\\q'\n"), app("e", "command: echo a\\ b\n"),
		}, []string{
			"images/web/apps/a.yml:3: " + badEscape,
			"images/web/apps/b.yml:3: " + badEscape,
			"images/web/apps/c.yml:3: " + badEscape,
			"images/web/apps/d.yml:3: " + badEscape,
			"images/web/apps/e.yml:3: " + badEscape,
		}},
		{"Command that ends in a no-break space", []mutation{app("a", "command: \"run a \\_\"\n")},
			[]string{"images/web/apps/a.yml:3: " + badEdge}},
		{"Other commands with characters that quadlet loses", []mutation{
			app("a", "command: \"run a\\v\"\n"), app("b", "command: \"\\vrun a\"\n"), app("c", "command: \" \\frun a\"\n"), app("d", "command: \"run \\\"\\\"\\_ \"\n"),
			app("e", "command: \"sh -c a\\0b c\"\n"), app("f", "command: \"run a\\x80b\"\n"),
			app("g", "command: \"run a\\_\\n\"\n"), app("h", "command: \"run '' a\\_\"\n"), app("i", "command: \"run \\\\\\_\"\n"),
		}, []string{
			"images/web/apps/a.yml:3: " + badEdge,
			"images/web/apps/b.yml:3: " + badEdge,
			"images/web/apps/c.yml:3: " + badEdge,
			"images/web/apps/d.yml:3: " + badEdge,
			"images/web/apps/e.yml:3: " + badEdge,
			"images/web/apps/f.yml:3: " + badEdge,
			"images/web/apps/g.yml:3: " + badCommand,
			"images/web/apps/h.yml:3: " + emptyWord,
			"images/web/apps/i.yml:3: " + badEscape,
		}},
		{"Commands with quotes and escapes that pass", []mutation{
			app("a", "command: sh -c \"echo '' x\"\n"), app("b", "command: run a\"\"b --x=\"\" \"\"c\n"), app("c", "command: run \" \" \\\"\\\" b\n"),
			app("d", `command: run \a\b\f\n\r\t\v\s\\\"\' b`+"\n"), app("e", "command: run \"a b\n"), app("f", "command: run \"\n"),
			app("g", `command: run "\n" b`+"\n"), app("h", "command: \" \\trun a\\_b \\_ a\\vb\\t \"\n"),
		}, nil},
		{"Raw Exec= line with an empty word and a bad escape", []mutation{app("a", "quadlet:\n  Container: ['Exec=run \"\" \\$HOME']\n")}, nil},
		{"User that is not a name or number", []mutation{app("a", "user: 1000 1000\n")},
			[]string{`images/web/apps/a.yml:3: user: want a name or number, with an optional :group, not "1000 1000"`}},
		{"Other bad user values", []mutation{
			app("a", "user:\n"), app("b", "user: '1000:'\n"), app("c", "user: 1:2:3\n"), app("d", "user: -x\n"), app("e", "user: '%u'\n"),
		}, []string{
			`images/web/apps/a.yml:3: user: want a name or number, with an optional :group, not ""`,
			`images/web/apps/b.yml:3: user: want a name or number, with an optional :group, not "1000:"`,
			`images/web/apps/c.yml:3: user: want a name or number, with an optional :group, not "1:2:3"`,
			`images/web/apps/d.yml:3: user: want a name or number, with an optional :group, not "-x"`,
			`images/web/apps/e.yml:3: user: want a name or number, with an optional :group, not "%u"`,
		}},
		{"Users that pass", []mutation{
			app("a", "user: 0\n"), app("b", "user: 1000:1000\n"), app("c", "user: postgres\n"), app("d", "user: www-data:_app.x\n"),
		}, nil},
		{"Capability that does not exist", []mutation{app("a", "cap_add:\n  - CHOWN\n  - NET_ADMINS\n")},
			[]string{`images/web/apps/a.yml:5: cap_add: not ALL or a capability such as CHOWN or CAP_CHOWN: "NET_ADMINS"`}},
		{"Other capabilities", []mutation{app("a", "cap_add:\n  - ALL\n  - CAP_SYS_ADMIN\n  - CHECKPOINT_RESTORE\n  - chown\n  - CAP_ALL\n  - CHOWN KILL\n  - ''\n")}, []string{
			`images/web/apps/a.yml:7: cap_add: not ALL or a capability such as CHOWN or CAP_CHOWN: "chown"`,
			`images/web/apps/a.yml:8: cap_add: not ALL or a capability such as CHOWN or CAP_CHOWN: "CAP_ALL"`,
			`images/web/apps/a.yml:9: cap_add: not ALL or a capability such as CHOWN or CAP_CHOWN: "CHOWN KILL"`,
			`images/web/apps/a.yml:10: cap_add: not ALL or a capability such as CHOWN or CAP_CHOWN: ""`,
		}},
		{"Empty cap_add entry", []mutation{app("a", "cap_add:\n  -\n  - CHOWN\n  - ~\n  - NET_ADMINS\n")}, []string{
			"images/web/apps/a.yml:4: cap_add: the entry is empty",
			"images/web/apps/a.yml:6: cap_add: the entry is empty",
			`images/web/apps/a.yml:7: cap_add: not ALL or a capability such as CHOWN or CAP_CHOWN: "NET_ADMINS"`,
		}},
		{"Empty tmpfs entry", []mutation{replace(forum, "    name: db\n", "    name: db\n    tmpfs:\n      -\n      - /run\n      - run\n")}, []string{
			"images/db/apps/forum.yml:21: tmpfs: the entry is empty",
			`images/db/apps/forum.yml:23: tmpfs: want /path[:options] with no white space or backslash, not "run"`,
		}},
		{"Lists with an alias", []mutation{app("a", "tmpfs: &t\n  -\n  - &r run\n  - *r\ncap_add: *t\n"), app("b", "tmpfs:\n  - &n\n  - *n\n")}, []string{
			"images/web/apps/a.yml:4: cap_add: the entry is empty",
			"images/web/apps/a.yml:4: tmpfs: the entry is empty",
			`images/web/apps/a.yml:5: cap_add: not ALL or a capability such as CHOWN or CAP_CHOWN: "run"`,
			`images/web/apps/a.yml:5: tmpfs: want /path[:options] with no white space or backslash, not "run"`,
			`images/web/apps/a.yml:6: cap_add: not ALL or a capability such as CHOWN or CAP_CHOWN: "run"`,
			`images/web/apps/a.yml:6: tmpfs: want /path[:options] with no white space or backslash, not "run"`,
			"images/web/apps/b.yml:4: tmpfs: the entry is empty",
			"images/web/apps/b.yml:5: tmpfs: the entry is empty",
		}},
		{"Bad cap_add entry after a list", []mutation{app("a", "cap_add:\n  - [CHOWN]\n  - NET_ADMINS\n")}, []string{
			"images/web/apps/a.yml:4: cap_add: want a string, got a list",
			`images/web/apps/a.yml:5: cap_add: not ALL or a capability such as CHOWN or CAP_CHOWN: "NET_ADMINS"`,
		}},
		{"Tmpfs with white space", []mutation{app("a", "tmpfs:\n  - /run\n  - /run/my app\n")},
			[]string{`images/web/apps/a.yml:5: tmpfs: want /path[:options] with no white space or backslash, not "/run/my app"`}},
		{"Other tmpfs entries", []mutation{app("a", "tmpfs:\n  - /run/app:size=50%,mode=1777\n  - run\n  - '/run:'\n  - /a:/b:rw\n  - '/run\\'\n  - \"/run\\n\"\n")}, []string{
			`images/web/apps/a.yml:5: tmpfs: want /path[:options] with no white space or backslash, not "run"`,
			`images/web/apps/a.yml:6: tmpfs: want /path[:options] with no white space or backslash, not "/run:"`,
			`images/web/apps/a.yml:7: tmpfs: want /path[:options] with no white space or backslash, not "/a:/b:rw"`,
			`images/web/apps/a.yml:8: tmpfs: want /path[:options] with no white space or backslash, not "/run\\"`,
			`images/web/apps/a.yml:9: tmpfs: want /path[:options] with no white space or backslash, not "/run\n"`,
		}},
		{"Bad user on a pod member", []mutation{replace(forum, "    name: db\n", "    name: db\n    user: a b\n")},
			[]string{`images/db/apps/forum.yml:20: user: want a name or number, with an optional :group, not "a b"`}},
		{"user at pod level", []mutation{replace(forum, "host_port: 8080\n", "host_port: 8080\nuser: postgres\n")},
			[]string{"images/db/apps/forum.yml:2: user: set on each member, not on the pod"}},
		{"Raw Exec= line beside command", []mutation{app("a", "command: run\nquadlet:\n  Container:\n    - Exec=other\n")},
			[]string{"images/web/apps/a.yml:6: quadlet: Exec= is set by the key command"}},
		{"Raw User= and Group= lines beside user", []mutation{app("a", "user: 0\nquadlet:\n  Container:\n    - User = 5\n    - Group=5\n    - Exec=run\n  Service: [User=root, Group=root]\n")}, []string{
			"images/web/apps/a.yml:6: quadlet: User= is set by the key user",
			"images/web/apps/a.yml:7: quadlet: Group= is set by the key user",
		}},
		{"Raw AddCapability= and Tmpfs= lines beside cap_add and tmpfs", []mutation{
			app("a", "cap_add: [CHOWN]\ntmpfs: [/run]\nquadlet:\n  Container: [AddCapability=KILL, Tmpfs=/tmp, User=5, Group=5]\n"),
		}, nil},
		{"Empty raw AddCapability= and Tmpfs= lines beside cap_add and tmpfs", []mutation{
			app("a", "cap_add: [CHOWN]\ntmpfs: [/run]\nquadlet:\n  Container:\n    - AddCapability=\n    - Tmpfs =\n"),
		}, []string{
			"images/web/apps/a.yml:7: quadlet: an empty AddCapability= clears what cap_add sets",
			"images/web/apps/a.yml:8: quadlet: an empty Tmpfs= clears what tmpfs sets",
		}},
		{"Raw lines without command, user, cap_add and tmpfs", []mutation{
			app("a", "quadlet:\n  Container: [Exec=run $HOME, User=0, Group=0, AddCapability=, AddCapability=x, Tmpfs=, Tmpfs=x]\n"),
		}, nil},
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
		{"Member sets port", []mutation{replace(forum, "    name: db\n", "    name: db\n    port: 5432\n")},
			[]string{"images/db/apps/forum.yml:20: port: set on the pod, not on a member"}},
		{"Pod member without memory", []mutation{replace(forum, "    memory: 512M\n", "")},
			[]string{"images/db/apps/forum.yml:18: memory: required"}},
		{"host_root on a pod", []mutation{replace(forum, "host_port: 8080\n", "host_port: 8080\nhost_root: true\n")},
			[]string{"images/db/apps/forum.yml:2: host_root: not allowed in a pod"}},
		{"Pod with host_port and no port", []mutation{replace(forum, "host_port: 8080\nport: 3000\n", "host_port: 8080\n")},
			[]string{"images/db/apps/forum.yml:1: port: required, because host_port is set"}},
		{"Pod with port and no host_port", []mutation{replace(forum, "host_port: 8080\n", ""), replace(forum, "127.0.0.1:8080/health", "127.0.0.1:2222/health")},
			[]string{"images/db/apps/forum.yml:1: host_port: required, because the pod sets port"}},
		{"Member without image", []mutation{replace(forum, "  - image: registry.example.com/postgres:16\n    name: db\n", "  - name: db\n")},
			[]string{"images/db/apps/forum.yml:18: image: required"}},
		{"Pod with no members", []mutation{write(forum, "host_port: 7000\nport: 3000\ncontainers: []\n")},
			[]string{"images/db/apps/forum.yml:3: containers: a pod needs at least one member"}},
		{"host_root on a member", []mutation{replace(forum, "  - image: registry.example.com/forum:2\n", "  - image: registry.example.com/forum:2\n    host_root: false\n")},
			[]string{"images/db/apps/forum.yml:9: host_root: not allowed in a pod"}},
		{"Raw PublishPort= line", []mutation{replace(site, "AddCapability=CHOWN", "PublishPort=9999:99")},
			[]string{"images/web/apps/site.yml:21: quadlet: PublishPort= is set by stead"}},
		{"Raw PodmanArgs= line with --userns", []mutation{replace(site, "AddCapability=CHOWN", "PodmanArgs=--init --userns=keep-id")},
			[]string{"images/web/apps/site.yml:21: quadlet: PodmanArgs= passes --userns, which is set by stead"}},
		{"Raw PodmanArgs= line with --publish", []mutation{replace(site, "AddCapability=CHOWN", "PodmanArgs = --publish 9999:99")},
			[]string{"images/web/apps/site.yml:21: quadlet: PodmanArgs= passes --publish, which is set by stead"}},
		{"Raw PodmanArgs= line with -p", []mutation{replace(site, "AddCapability=CHOWN", "PodmanArgs=\"-p9999:99\"")},
			[]string{"images/web/apps/site.yml:21: quadlet: PodmanArgs= passes -p, which is set by stead"}},
		{"Raw PodmanArgs= line with -P", []mutation{replace(site, "AddCapability=CHOWN", "PodmanArgs=-P")},
			[]string{"images/web/apps/site.yml:21: quadlet: PodmanArgs= passes -P, which is set by stead"}},
		{"Raw PodmanArgs= line with --publish-all", []mutation{replace(site, "AddCapability=CHOWN", "PodmanArgs=--init --publish-all=true")},
			[]string{"images/web/apps/site.yml:21: quadlet: PodmanArgs= passes --publish-all, which is set by stead"}},
		{"Raw PodmanArgs= line with other flags", []mutation{replace(site, "AddCapability=CHOWN", "PodmanArgs=--pids-limit=100 --privileged=false")}, nil},
		{"Raw line that turns off a stead setting", []mutation{replace(site, "TimeoutStartSec=300", "RestrictSUIDSGID=false")}, nil},
		{"Raw quadlet line NoNewPrivileges=false", []mutation{replace(site, "AddCapability=CHOWN", "NoNewPrivileges=false")}, nil},
		{"Raw quadlet Service line RestrictSUIDSGID= with no value", []mutation{replace(site, "TimeoutStartSec=300", "RestrictSUIDSGID=")}, nil},
		{"Raw quadlet Unit line After= with no value", []mutation{replace(site, "After=network-online.target", "After=")},
			[]string{"images/web/apps/site.yml:19: quadlet: an empty After= clears what stead sets"}},
		{"PodmanArgs flag that sets a stead key", []mutation{replace(site, "AddCapability=CHOWN", "PodmanArgs=--network=host")},
			[]string{"images/web/apps/site.yml:21: quadlet: PodmanArgs= passes --network, which is set by stead"}},
		{"Raw quadlet line ContainerName=x", []mutation{replace(site, "AddCapability=CHOWN", "ContainerName=x")},
			[]string{"images/web/apps/site.yml:21: quadlet: ContainerName= is set by stead"}},
		{"Raw quadlet line Memory=64G", []mutation{replace(site, "AddCapability=CHOWN", "Memory=64G")},
			[]string{"images/web/apps/site.yml:21: quadlet: Memory= is set by stead"}},
		{"Raw quadlet line HealthCmd=x", []mutation{replace(site, "AddCapability=CHOWN", "HealthCmd=x")},
			[]string{"images/web/apps/site.yml:21: quadlet: HealthCmd= is set by stead"}},
		{"Raw Network= line that is not a .network unit", []mutation{replace(site, "AddCapability=CHOWN", "Network=host")},
			[]string{"images/web/apps/site.yml:21: quadlet: Network= must name a .network unit"}},
		{"Raw line that adds a network", []mutation{replace(site, "AddCapability=CHOWN", "Network=db.network")}, nil},
		{"Raw quadlet line Network = db.network", []mutation{replace(site, "AddCapability=CHOWN", "Network = db.network")}, nil},
		{"Raw quadlet line Network=db.network:ip=10.89.0.5", []mutation{replace(site, "AddCapability=CHOWN", "Network=db.network:ip=10.89.0.5")}, nil},
		{"Raw quadlet line Network= with no value", []mutation{replace(site, "AddCapability=CHOWN", "Network=")},
			[]string{"images/web/apps/site.yml:21: quadlet: Network= must name a .network unit"}},
		{"Raw quadlet line Network=other.container", []mutation{replace(site, "AddCapability=CHOWN", "Network=other.container")},
			[]string{"images/web/apps/site.yml:21: quadlet: Network= must name a .network unit"}},
		{"Raw quadlet line Network=container:x", []mutation{replace(site, "AddCapability=CHOWN", "Network=container:x")},
			[]string{"images/web/apps/site.yml:21: quadlet: Network= must name a .network unit"}},
		{"Raw quadlet line Pull=always", []mutation{replace(site, "AddCapability=CHOWN", "Pull=always")},
			[]string{"images/web/apps/site.yml:21: quadlet: Pull= is set by stead"}},
		{"Raw quadlet line Pod=x.pod", []mutation{replace(site, "AddCapability=CHOWN", "Pod=x.pod")},
			[]string{"images/web/apps/site.yml:21: quadlet: Pod= is set by stead"}},
		{"Raw quadlet line GlobalArgs=--log-level=debug", []mutation{replace(site, "AddCapability=CHOWN", "GlobalArgs=--log-level=debug")},
			[]string{"images/web/apps/site.yml:21: quadlet: GlobalArgs= is set by stead"}},
		{"Raw quadlet Service line Restart=no", []mutation{replace(site, "TimeoutStartSec=300", "Restart=no")},
			[]string{"images/web/apps/site.yml:22: quadlet: Restart= is set by stead"}},
		{"Raw quadlet Service line RestartSec=1", []mutation{replace(site, "TimeoutStartSec=300", "RestartSec=1")},
			[]string{"images/web/apps/site.yml:22: quadlet: RestartSec= is set by stead"}},
		{"Raw quadlet Service line LockPersonality=no", []mutation{replace(site, "TimeoutStartSec=300", "LockPersonality=no")}, nil},
		{"Raw quadlet Service line RestrictRealtime=no", []mutation{replace(site, "TimeoutStartSec=300", "RestrictRealtime=no")}, nil},
		{"Raw quadlet Service line RestrictSUIDSGID=no", []mutation{replace(site, "TimeoutStartSec=300", "RestrictSUIDSGID=no")}, nil},
		{"Raw quadlet line PodmanArgs=--net=host", []mutation{replace(site, "AddCapability=CHOWN", "PodmanArgs=--net=host")},
			[]string{"images/web/apps/site.yml:21: quadlet: PodmanArgs= passes --net, which is set by stead"}},
		{"Raw quadlet line PodmanArgs=--name=x", []mutation{replace(site, "AddCapability=CHOWN", "PodmanArgs=--name=x")},
			[]string{"images/web/apps/site.yml:21: quadlet: PodmanArgs= passes --name, which is set by stead"}},
		{"Raw quadlet line PodmanArgs=--pod=x", []mutation{replace(site, "AddCapability=CHOWN", "PodmanArgs=--pod=x")},
			[]string{"images/web/apps/site.yml:21: quadlet: PodmanArgs= passes --pod, which is set by stead"}},
		{"Raw quadlet line PodmanArgs=--memory=1G", []mutation{replace(site, "AddCapability=CHOWN", "PodmanArgs=--memory=1G")},
			[]string{"images/web/apps/site.yml:21: quadlet: PodmanArgs= passes --memory, which is set by stead"}},
		{"Raw quadlet line PodmanArgs=-m64G", []mutation{replace(site, "AddCapability=CHOWN", "PodmanArgs=-m64G")},
			[]string{"images/web/apps/site.yml:21: quadlet: PodmanArgs= passes -m, which is set by stead"}},
		{"Raw quadlet line PodmanArgs=--volume=/x:/y", []mutation{replace(site, "AddCapability=CHOWN", "PodmanArgs=--volume=/x:/y")},
			[]string{"images/web/apps/site.yml:21: quadlet: PodmanArgs= passes --volume, which is set by stead"}},
		{"Raw quadlet line PodmanArgs=-v /x:/y", []mutation{replace(site, "AddCapability=CHOWN", "PodmanArgs=-v /x:/y")},
			[]string{"images/web/apps/site.yml:21: quadlet: PodmanArgs= passes -v, which is set by stead"}},
		{"Raw quadlet line PodmanArgs=--pull=always", []mutation{replace(site, "AddCapability=CHOWN", "PodmanArgs=--pull=always")},
			[]string{"images/web/apps/site.yml:21: quadlet: PodmanArgs= passes --pull, which is set by stead"}},
		{"Raw quadlet line PodmanArgs=--cpus=64", []mutation{replace(site, "AddCapability=CHOWN", "PodmanArgs=--cpus=64")},
			[]string{"images/web/apps/site.yml:21: quadlet: PodmanArgs= passes --cpus, which is set by stead"}},
		{"Raw quadlet line PodmanArgs=--health-cmd=x", []mutation{replace(site, "AddCapability=CHOWN", "PodmanArgs=--health-cmd=x")},
			[]string{"images/web/apps/site.yml:21: quadlet: PodmanArgs= passes --health-cmd, which is set by stead"}},
		{"Raw quadlet line PodmanArgs=--security-opt no-new-privileges=false", []mutation{replace(site, "AddCapability=CHOWN", "PodmanArgs=--security-opt no-new-privileges=false")},
			[]string{"images/web/apps/site.yml:21: quadlet: PodmanArgs= passes --security-opt, which is set by stead"}},
		{"Raw quadlet line PodmanArgs=--privileged", []mutation{replace(site, "AddCapability=CHOWN", "PodmanArgs=--privileged")},
			[]string{"images/web/apps/site.yml:21: quadlet: PodmanArgs= passes --privileged, which is set by stead"}},
		{"Raw quadlet line PodmanArgs=--mount type=bind,src=/x,dst=/y", []mutation{replace(site, "AddCapability=CHOWN", "PodmanArgs=--mount type=bind,src=/x,dst=/y")},
			[]string{"images/web/apps/site.yml:21: quadlet: PodmanArgs= passes --mount, which is set by stead"}},
		{"Raw quadlet line with a line break", []mutation{replace(site, "AddCapability=CHOWN", "\"After=x\\nNetwork=host\"")},
			[]string{"images/web/apps/site.yml:21: quadlet: the line holds a line break or ends in a backslash"}},
		{"Raw quadlet line that ends in a backslash", []mutation{replace(site, "AddCapability=CHOWN", "'PodmanArgs=--pids-limit=1 \\'")},
			[]string{"images/web/apps/site.yml:21: quadlet: the line holds a line break or ends in a backslash"}},
		{"Raw quadlet line EnvironmentFile=/etc/x.env", []mutation{replace(site, "AddCapability=CHOWN", "EnvironmentFile=/etc/x.env")},
			nil},
		{"Raw quadlet line DropCapability=NET_RAW", []mutation{replace(site, "AddCapability=CHOWN", "DropCapability=NET_RAW")},
			nil},
		{"Raw quadlet line DropCapability= with no value", []mutation{replace(site, "AddCapability=CHOWN", "DropCapability=")},
			[]string{"images/web/apps/site.yml:21: quadlet: an empty DropCapability= clears what stead sets"}},
		{"Raw quadlet line PodmanArgs= with no value", []mutation{replace(site, "AddCapability=CHOWN", "PodmanArgs= ")},
			[]string{"images/web/apps/site.yml:21: quadlet: an empty PodmanArgs= clears what stead sets"}},
		{"Raw quadlet line PodmanArgs=-it", []mutation{replace(site, "AddCapability=CHOWN", "PodmanArgs=-it")},
			nil},
		{"Raw quadlet line PodmanArgs=--security-opt label=disable", []mutation{replace(site, "AddCapability=CHOWN", "PodmanArgs=--security-opt label=disable")},
			nil},
		{"Raw quadlet line PodmanArgs=--mount type=tmpfs,dst=/t", []mutation{replace(site, "AddCapability=CHOWN", "PodmanArgs=--mount type=tmpfs,dst=/t")},
			nil},
		{"Raw quadlet Unit line Requires=x.service", []mutation{replace(site, "After=network-online.target", "Requires=x.service")},
			nil},
		{"App name with an uppercase letter", []mutation{write("images/web/apps/Cache.yml", "image: registry.example.com/cache:1\nmemory: 64M\n")},
			[]string{"images/web/apps/Cache.yml: app name: want lowercase letters, digits and dashes, starting with a letter or digit"}},
		{"App name that starts with a dash", []mutation{write("images/web/apps/-cache.yml", "image: registry.example.com/cache:1\nmemory: 64M\n")},
			[]string{"images/web/apps/-cache.yml: app name: want lowercase letters, digits and dashes, starting with a letter or digit"}},
		{"Member without a name", []mutation{replace(forum, "    name: db\n", "")},
			[]string{"images/db/apps/forum.yml:18: name: required"}},
		{"Member name with an underscore", []mutation{replace(forum, "name: db", "name: the_db")},
			[]string{"images/db/apps/forum.yml:19: name: want lowercase letters, digits and dashes, starting with a letter or digit: the_db"}},
		{"Two members with one name", []mutation{replace(forum, "name: db", "name: app")},
			[]string{"images/db/apps/forum.yml:19: name: two members are named app"}},
		{"name on a single app", []mutation{replace("images/web/apps/y.yml", "memory: 64M\n", "memory: 64M\nname: y\n")},
			[]string{"images/web/apps/y.yml:5: name: unknown key"}},
		{"Own network with a name of 13 characters", []mutation{
			write("images/web/apps/abcdefghijklm.yml", "image: registry.example.com/x:1\nmemory: 64M\nnetwork: own\n"),
		}, []string{"images/web/apps/abcdefghijklm.yml:3: network: own needs an app name of at most 12 characters, for the name of its network interface"}},
		{"Own network with a name of 12 characters", []mutation{
			write("images/web/apps/abcdefghijkl.yml", "image: registry.example.com/x:1\nmemory: 64M\nnetwork: own\n"),
		}, nil},
		{"Environment value with a line break", []mutation{replace("images/web/apps/y.yml", "memory: 64M\n", "memory: 64M\nenv:\n  A: one\n  B: \"two\\nlines\"\n")},
			[]string{"images/web/apps/y.yml:7: env: B: the value holds a line break"}},
		{"Environment key that Podman misreads", []mutation{replace("images/web/apps/y.yml", "memory: 64M\n",
			"memory: 64M\nenv:\n  _OK1: a\n  discovery.type: b\n  A=B: c\n  \"#X\": d\n  \" S\": e\n  \"\": f\n  \"L\\nM\": g\n")},
			[]string{
				"images/web/apps/y.yml:8: env: bad key \"A=B\": a key holds no = or line break, and does not start with # or a space",
				"images/web/apps/y.yml:9: env: bad key \"#X\": a key holds no = or line break, and does not start with # or a space",
				"images/web/apps/y.yml:10: env: bad key \" S\": a key holds no = or line break, and does not start with # or a space",
				"images/web/apps/y.yml:11: env: bad key \"\": a key holds no = or line break, and does not start with # or a space",
				"images/web/apps/y.yml:12: env: bad key \"L\\nM\": a key holds no = or line break, and does not start with # or a space",
			}},
		{"Health URL on an address the app does not publish", []mutation{replace(site, "health: http://127.0.0.1:8080/health", "health: http://192.0.2.1:8080/health")},
			[]string{"images/web/apps/site.yml:12: health: the app does not publish 192.0.2.1:8080"}},
		{"Health URL on a port the app does not publish", []mutation{replace(forum, "health: http://127.0.0.1:8080/health", "health: http://127.0.0.1:3000/health")},
			[]string{"images/db/apps/forum.yml:10: health: the app does not publish 127.0.0.1:3000"}},
		{"Health URL on a published address", []mutation{
			write("images/web/apps/cache.yml", "image: registry.example.com/cache:1\nmemory: 64M\npublish: [\"192.0.2.1:7000:80\"]\nhealth: http://192.0.2.1:7000/\n"),
			write("images/web/apps/proxy.yml", "image: registry.example.com/proxy:1\nmemory: 64M\npublish: [\"[::]:7001:80\"]\nhealth: http://localhost:7001/\n"),
		}, nil},
		{"Null member before a member with a bad name", []mutation{write(forum, "containers:\n  -\n  - name: Bad\n    image: registry.example.com/forum:2\n    memory: 64M\n")},
			[]string{
				"images/db/apps/forum.yml:2: name: required",
				"images/db/apps/forum.yml:2: image: required",
				"images/db/apps/forum.yml:2: memory: required",
				"images/db/apps/forum.yml:3: name: want lowercase letters, digits and dashes, starting with a letter or digit: Bad",
			}},
		{"name at pod level", []mutation{replace(forum, "host_port: 8080\n", "host_port: 8080\nname: forum\n")},
			[]string{"images/db/apps/forum.yml:2: name: set on each member, not on the pod"}},

		{"Plugin named after an app key", []mutation{write("plugins/network/plugin.yml", "app_settings: false\n")},
			[]string{"plugins/network: an app key has this name"}},
		{"Image lists a plugin that does not exist", []mutation{plugin(web, "  nope: {}\n")},
			[]string{"images/web/image.yml:9: plugins: no plugin named nope"}},
		{"Unknown key in plugin.yml", []mutation{write("plugins/ntfy/plugin.yml", "app_settings: false\ncolour: blue\n")},
			[]string{"plugins/ntfy/plugin.yml:2: colour: unknown key"}},
		{"Plugin folder without plugin.yml", []mutation{write("plugins/bell/templates/etc/bell", "x\n")},
			[]string{"plugins/bell/plugin.yml: missing"}},
		{"Unexpected entry in a plugin folder", []mutation{write("plugins/ntfy/notes.txt", "x\n")},
			[]string{"plugins/ntfy/notes.txt: unexpected entry"}},
		{"App key of a plugin without app settings", []mutation{replace(y, "port: 80\n", "port: 80\nntfy: {priority: 5}\n")},
			[]string{"images/web/apps/y.yml:3: ntfy: unknown key"}},
		{"Plugin key with no value", []mutation{write("plugins/ntfy/plugin.yml", "app_settings: true\n"), replace(y, "memory: 64M\n", "memory: 64M\nntfy:\n")},
			[]string{"images/web/apps/y.yml:5: ntfy: settings required"}},
		{"Unknown app key after a plugin key", []mutation{bell, plugin(web, "  bell: {}\n"), replace(y, "memory: 64M\n", "memory: 64M\nbell: {sound: ding}\ncolour: blue\n")},
			[]string{"images/web/apps/y.yml:6: colour: unknown key"}},
		{"Plugin key on a pod member", []mutation{bell, write("images/db/image.yml", "address: registry.example.com/stead/db\nfedora: 44\nplugins:\n  bell: {}\n"),
			replace(forum, "  - image: registry.example.com/forum:2\n", "  - image: registry.example.com/forum:2\n    bell: {sound: ding}\n")},
			[]string{"images/db/apps/forum.yml:9: bell: unknown key"}},
		{"Layer app with a plugin key in an image that does not list it", []mutation{bell,
			write("layers/base/apps/cache.yml", "image: registry.example.com/cache:1\nport: 80\nhost_port: 9500\nmemory: 64M\nbell: {sound: ding}\n"),
		}, []string{"layers/base/apps/cache.yml:5: bell: image web does not list plugin bell"}},
		{"rootfs file at a plugin template's path", []mutation{write("plugins/ntfy/templates/usr/share/ntfy/topic", "{{.settings.topic}}\n"),
			write("layers/base/rootfs/usr/share/ntfy/topic", "x\n")},
			[]string{"layers/base/rootfs/usr/share/ntfy/topic: stead generates this file for image web"}},
		{"Local plugin secret missing on a host", []mutation{write("plugins/ntfy/plugin.yml", "app_settings: false\nsecrets: [alerts]\n")}, []string{
			"hosts/web1-test/host.yml: secrets/alerts.env.sops: missing, plugin ntfy lists secret alerts",
			"hosts/web1/host.yml: secrets/alerts.env.sops: missing, plugin ntfy lists secret alerts",
		}},
		{"Secret of a plugin that does not ship", []mutation{write("plugins/bell/plugin.yml", "app_settings: true\nsecrets: [chime]\n"),
			plugin(web, "  bell: {secrets: [dns]}\n")}, nil},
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

var bell = write("plugins/bell/plugin.yml", "app_settings: true\n")

func plugin(image, line string) mutation {
	return replace(image, "  ntfy: {topic: example}\n", "  ntfy: {topic: example}\n"+line)
}

func TestCheckPlugin(t *testing.T) {
	const (
		edge      = "images/edge/image.yml"
		site      = "images/edge/apps/site.yml"
		pluginYml = "plugins/proxy/plugin.yml"
	)
	tests := []struct {
		name string
		muts []mutation
		want []string
	}{
		{"a repo whose plugin uses every plugin.yml key", nil, nil},
		{"packages that is not a list", []mutation{replace(pluginYml, `packages: [nginx, "nginx(abi)"]`, "packages: nginx")},
			[]string{`plugins/proxy/plugin.yml:3: packages: want a list, got "nginx"`}},
		{"build_checks entry that is not a string", []mutation{replace(pluginYml, `build_checks: ["nginx -t -q"]`, "build_checks: [[nginx, -t]]")},
			[]string{"plugins/proxy/plugin.yml:4: build_checks: want a string, got a list"}},
		{"Probe plugin app without host_port", []mutation{replace(site, "host_port: 8080\n", "")},
			[]string{"images/edge/apps/site.yml:4: host_port: required, because proxy is set"}},
		{"Template fail reports its message for the image", []mutation{replace(site, "proxy: {server_name: site.example.com}", "proxy: {upstream: site}")},
			[]string{"images/edge/image.yml: proxy: app site: server_name: required"}},
		{"Image-level plugin secret missing on a host", []mutation{remove("hosts/edge1/secrets/tls.env.sops")},
			[]string{"hosts/edge1/host.yml: secrets/tls.env.sops: missing, plugin proxy lists secret tls"}},
		{"Image-level secrets that is not a list", []mutation{replace(edge, "secrets: [tls]", "secrets: tls")},
			[]string{`images/edge/image.yml:6: secrets: want a list, got "tls"`}},
		{"an image-level secret that is not a string", []mutation{replace(edge, "secrets: [tls]", "secrets: [{name: tls}]")},
			[]string{"images/edge/image.yml:6: secrets: want a string, got a map"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, _, code := runRepo(t, devBin, "plugin", nil, tt.muts...)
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
	// So that the release CLI prints nothing on stderr on a machine without systemd-analyze.
	path := []string{"PATH=" + analyzeStub(t) + string(os.PathListSeparator) + os.Getenv("PATH")}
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
		{"Release CLI with another version", relBin, []mutation{write("stead.yml", "version: 0.1.0\neditor_keys: [age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p]\n")},
			[]string{"stead.yml:1: version: 0.1.0 does not match stead 9.9.9"}, 1, false},
		{"Dev CLI warns", devBin, nil, nil, 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, stderr, code := runEnv(t, tt.bin, path, tt.muts...)
			if code != tt.wantCode || !slices.Equal(got, tt.want) || (stderr != "") != tt.wantStderr {
				t.Errorf("exit %d, stdout %q, stderr %q; want exit %d, stdout %q, stderr set %v",
					code, got, stderr, tt.wantCode, tt.want, tt.wantStderr)
			}
		})
	}
}

func TestCheckWarnsOfEveryCapability(t *testing.T) {
	muts := []mutation{
		replace("stead.yml", "version: 0.1.0", "version: 9.9.9"),
		write("images/web/apps/a.yml", "image: registry.example.com/x:1\nmemory: 64M\ncap_add:\n  - CHOWN\n  - ALL\n  - ALL\n"),
		write("images/web/apps/b.yml", "image: registry.example.com/x:1\nmemory: 64M\ncap_add: [SYS_ADMIN]\nquadlet:\n  Container: [AddCapability=ALL]\n"),
		replace("images/db/apps/forum.yml", "    name: db\n", "    name: db\n    cap_add: [ALL]\n"),
	}
	const (
		member = "images/db/apps/forum.yml:20: warning: cap_add: ALL gives the container of app forum's member db every capability"
		want   = member + "\nimages/web/apps/a.yml:5: warning: cap_add: ALL gives the container of app a every capability\n"
	)
	path := []string{"PATH=" + analyzeStub(t) + string(os.PathListSeparator) + os.Getenv("PATH")}
	t.Run("App and pod member with every capability", func(t *testing.T) {
		got, stderr, code := runEnv(t, relBin, path, muts...)
		if code != 0 || got != nil || stderr != want {
			t.Errorf("exit %d, stdout %q, stderr %q; want exit 0, no stdout, stderr %q", code, got, stderr, want)
		}
	})
	t.Run("cap_add that is an alias of a list", func(t *testing.T) {
		got, stderr, code := runEnv(t, relBin, path, muts[0],
			replace("images/db/apps/forum.yml", "    name: app\n", "    name: app\n    cap_add: &c\n      - CHOWN\n      - ALL\n"),
			replace("images/db/apps/forum.yml", "    name: db\n", "    name: db\n    cap_add: *c\n"))
		const line = "images/db/apps/forum.yml:12: warning: cap_add: ALL gives the container of app forum's member "
		if want := line + "app every capability\n" + line + "db every capability\n"; code != 0 || got != nil || stderr != want {
			t.Errorf("exit %d, stdout %q, stderr %q; want exit 0, no stdout, stderr %q", code, got, stderr, want)
		}
	})
	t.Run("beside a failure", func(t *testing.T) {
		got, stderr, code := runEnv(t, relBin, path, append(muts, write("images/web/apps/c.yml", "image: registry.example.com/x:1\n"))...)
		if fail := []string{"images/web/apps/c.yml:1: memory: required"}; code != 1 || !slices.Equal(got, fail) || stderr != want {
			t.Errorf("exit %d, stdout %q, stderr %q; want exit 1, stdout %q, stderr %q", code, got, stderr, fail, want)
		}
	})
	t.Run("build of a clean git tree names the file in the repo", func(t *testing.T) {
		b := built{dir: copyValid(t, muts[1:]...), out: t.TempDir()}
		committed(t, b.dir)
		b = runStead(t, devBin, b, []string{"build", "db"}, nil)
		if b.code != 0 || !slices.Contains(b.stderr, member) {
			t.Errorf("exit %d, stderr %q; want exit 0 and the line %q", b.code, b.stderr, member)
		}
	})
}

func analyzeStub(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	write("systemd-analyze", "#!/bin/sh\nexit 0\n")(t, dir)
	if err := os.Chmod(filepath.Join(dir, "systemd-analyze"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestCheckUpdateTime(t *testing.T) {
	const web = "images/web/image.yml"
	bad := replace(web, `update: "*-*-* 04:00"`, `update: "every tuesday at 4"`)
	t.Run("Update time that is no calendar value", func(t *testing.T) {
		if _, err := exec.LookPath("systemd-analyze"); err != nil {
			t.Skip("no systemd-analyze on PATH")
		}
		got, _, code := run(t, devBin, bad)
		if code != 1 || len(got) != 1 || !strings.HasPrefix(got[0], "images/web/image.yml:3: update: ") {
			t.Errorf("exit %d, stdout %q; want exit 1 and one line images/web/image.yml:3: update: ...", code, got)
		}
	})
	t.Run("Update times not checked", func(t *testing.T) {
		got, stderr, code := runEnv(t, relBin, []string{"PATH=" + t.TempDir()}, bad, replace("stead.yml", "version: 0.1.0", "version: 9.9.9"))
		const want = "stead: systemd-analyze is not on PATH, not checking update times\n"
		if code != 0 || got != nil || stderr != want {
			t.Errorf("exit %d, stdout %q, stderr %q; want exit 0, no stdout, stderr %q", code, got, stderr, want)
		}
	})
	t.Run("Build prints no update note", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.CopyFS(dir, os.DirFS("../../testdata/repos/valid")); err != nil {
			t.Fatal(err)
		}
		replace("stead.yml", "version: 0.1.0", "version: 9.9.9")(t, dir)
		// Without skopeo the build stops right after it loaded the repo.
		_, stderr, code := runIn(t, relBin, dir, []string{"PATH=" + t.TempDir()}, "build", "web")
		if code != 1 || !strings.Contains(stderr, "skopeo is not on PATH") || strings.Contains(stderr, "not checking update times") {
			t.Errorf("exit %d, stderr %q; want exit 1, the skopeo error and no update note", code, stderr)
		}
	})
}

func lateApp(name, lines string) mutation {
	return write("images/web/apps/"+name+".yml", "image: registry.example.com/x:1\n"+lines)
}

func imageLine(line string) mutation {
	return write("images/plain/image.yml", "address: registry.example.com/stead/plain\nfedora: 44\npublic: true\n"+line+"\n")
}

func TestLateMistakes(t *testing.T) {
	const (
		apps     = "images/web/apps/"
		web1Host = "hosts/web1/host.yml"
		size     = `memory: want a size such as 256M, not `
		small    = ` is under 1 MiB; a number without a unit is in bytes, so write 256M for 256 MiB`
		hostname = `hosts/web1/host.yml:2: hostname: want labels of letters, digits and dashes, joined by dots, with no dash at either end of a label and at most 64 characters in all, not `
		user     = `user: want a number of at most 65535, because podman gives a container at most 65536 IDs, not `
		root     = "images/plain/image.yml:4: data_root: bad path %, want an absolute path of letters, digits, ., _ and -, with no . or .. segment and no / at the end"
		host     = ": host folder name: want letters, digits, _, . and -, starting with a letter, digit or _, at most 128 characters"
		image    = ": image folder name: want lowercase letters and digits, with only ., _, __ or dashes between them"
		site     = "images/web/apps/site.yml"
		forum    = "images/db/apps/forum.yml"
	)
	named := func(name string) mutation { return replace(web1Host, "hostname: web1.example.com", "hostname: "+name) }
	badRoot := func(v string) string { return strings.Replace(root, "%", v, 1) }
	onHost := func(name string) mutation {
		return write("hosts/"+name+"/host.yml", "image: plain\nhostname: x.example.com\n")
	}
	type run struct {
		muts []mutation
		want []string
	}
	tests := []struct {
		name string
		runs []run
	}{
		{"Memory that podman cannot read", []run{{[]mutation{
			lateApp("a", "memory: lots\n"), lateApp("b", "memory: -1\n"), lateApp("c", "memory: 5x\n"), lateApp("d", "memory: 5mbb\n"), lateApp("e", "memory: 5  m\n"),
			lateApp("f", "memory: [64M]\n"),
			replace(forum, "memory: 512M", "memory: 512Q"),
		}, []string{
			"images/db/apps/forum.yml:20: " + size + `"512Q"`,
			apps + "a.yml:2: " + size + `"lots"`,
			apps + "b.yml:2: " + size + `"-1"`,
			apps + "c.yml:2: " + size + `"5x"`,
			apps + "d.yml:2: " + size + `"5mbb"`,
			apps + "e.yml:2: " + size + `"5  m"`,
			apps + "f.yml:2: memory: want a string, got a list",
		}}}},
		{"Memory under 1 MiB", []run{{[]mutation{
			lateApp("a", "memory: 256\n"), lateApp("b", "memory: 1\n"), lateApp("c", "memory: 1048575\n"), lateApp("d", "memory: 1023k\n"),
		}, []string{
			apps + `a.yml:2: memory: "256"` + small,
			apps + `b.yml:2: memory: "1"` + small,
			apps + `c.yml:2: memory: "1048575"` + small,
			apps + `d.yml:2: memory: "1023k"` + small,
		}}}},
		{"Host name with a space", []run{
			{[]mutation{named("web1 example")}, []string{hostname + `"web1 example"`}},
			{[]mutation{named("web_1")}, []string{hostname + `"web_1"`}},
			{[]mutation{named("web1-.example.com")}, []string{hostname + `"web1-.example.com"`}},
			{[]mutation{named("-web1")}, []string{hostname + `"-web1"`}},
			{[]mutation{named("web1..example.com")}, []string{hostname + `"web1..example.com"`}},
			{[]mutation{named("''")}, []string{hostname + `""`}},
			{[]mutation{remove("hosts/web1/secrets"), named("")}, []string{"hosts/web1/host.yml:1: hostname: required"}},
			{[]mutation{named("[web1]")}, []string{"hosts/web1/host.yml:2: hostname: want a string, got a list"}},
		}},
		{"Host name of 65 characters", []run{
			{[]mutation{named(strings.Repeat("a", 65))}, []string{hostname + `"` + strings.Repeat("a", 65) + `"`}},
			{[]mutation{named(strings.Repeat("a", 53) + ".example.com")}, []string{hostname + `"` + strings.Repeat("a", 53) + `.example.com"`}},
		}},
		{"Update time that never comes again", []run{
			{[]mutation{imageLine("update: 2020-01-01 04:00")}, []string{"images/plain/image.yml:4: update: 2020-01-01 04:00 never comes again, so the hosts would never update"}},
			{[]mutation{imageLine("update: Sat 2020-01-01")}, []string{"images/plain/image.yml:4: update: Sat 2020-01-01 never comes again, so the hosts would never update"}},
			{[]mutation{imageLine("update: 2099-01-01 04:00")}, nil},
			{[]mutation{imageLine("update: Sun 04:00")}, nil},
		}},
		{"Tmpfs on a volume's path", []run{{[]mutation{
			lateApp("a", "memory: 64M\nvolumes: [data:/data, /srv/x:/srv/x/:ro]\ntmpfs:\n  - /run\n  - /data\n  - /srv/x:size=1m\n  - /data/sub\n"),
			lateApp("b", "memory: 64M\nvolumes: [data:/data]\ntmpfs: [/data/]\n"),
			replace(forum, "    name: db\n", "    name: db\n    tmpfs: [/files, /var/lib/postgresql/data]\n"),
		}, []string{
			"images/db/apps/forum.yml:20: tmpfs: /var/lib/postgresql/data is also the target of data/postgres:/var/lib/postgresql/data",
			apps + "a.yml:6: tmpfs: /data is also the target of data:/data",
			apps + "a.yml:7: tmpfs: /srv/x is also the target of /srv/x:/srv/x/:ro",
			apps + "b.yml:4: tmpfs: /data is also the target of data:/data",
		}}}},
		{"Tmpfs on a file secret's path", []run{{[]mutation{
			replace(site, "secrets: [site]", "secrets: [site/KEY:/run/key]\ntmpfs:\n  - /run\n  - /run/key:mode=700"),
		}, []string{site + ":20: tmpfs: /run/key is also the target of site/KEY:/run/key"}}}},
		{"User number above 65535", []run{{[]mutation{
			lateApp("a", "user: 70000\nmemory: 64M\n"), lateApp("b", "user: 65536\nmemory: 64M\n"), lateApp("c", "user: postgres:65536\nmemory: 64M\n"),
			lateApp("d", "user: 99999999999999999999:0\nmemory: 64M\nhost_root: false\n"),
			replace(forum, "    name: db\n", "    name: db\n    user: 70000\n"),
		}, []string{
			"images/db/apps/forum.yml:20: " + user + `"70000"`,
			apps + "a.yml:2: " + user + `"70000"`,
			apps + "b.yml:2: " + user + `"65536"`,
			apps + "c.yml:2: " + user + `"postgres:65536"`,
			apps + "d.yml:2: " + user + `"99999999999999999999:0"`,
		}}}},
		{"data_root with a slash at the end", []run{{[]mutation{imageLine("data_root: /srv/apps/")}, []string{badRoot("/srv/apps/")}}}},
		{"data_root that is only a slash", []run{
			{[]mutation{imageLine("data_root: /")}, []string{badRoot("/")}},
			{[]mutation{imageLine("data_root: /srv//apps")}, []string{badRoot("/srv//apps")}},
		}},
		{"data_root with a space", []run{
			{[]mutation{imageLine("data_root: /srv/my data")}, []string{badRoot("/srv/my data")}},
			{[]mutation{imageLine("data_root: /srv/a:b")}, []string{badRoot("/srv/a:b")}},
		}},
		{"data_root with a .. segment", []run{
			{[]mutation{imageLine("data_root: /srv/../apps")}, []string{badRoot("/srv/../apps")}},
			{[]mutation{imageLine("data_root: /srv/./apps")}, []string{badRoot("/srv/./apps")}},
		}},
		{"Host folder name with a space", []run{
			{[]mutation{imageLine(""), onHost("web 1")}, []string{"hosts/web 1" + host}},
			{[]mutation{imageLine(""), onHost(strings.Repeat("a", 129))}, []string{"hosts/" + strings.Repeat("a", 129) + host}},
			{[]mutation{write("hosts/web 1/host.yml", "image: nope\nhostname: x.example.com\n")}, []string{"hosts/web 1" + host, "hosts/web 1/host.yml:1: image: no image named nope"}},
			// It counts as failed, so its rootfs/ is not rendered.
			{[]mutation{imageLine(""), onHost("web 1"), write("hosts/web 1/rootfs/usr/lib/stead/registry", "x\n")}, []string{"hosts/web 1" + host}},
		}},
		{"Host folder name that starts with a dash", []run{
			{[]mutation{imageLine(""), onHost("-web1")}, []string{"hosts/-web1" + host}},
		}},
		{"Image folder name with an uppercase letter", []run{
			{[]mutation{write("images/Web/image.yml", "address: registry.example.com/stead/x\nfedora: 44\npublic: true\n")}, []string{"images/Web" + image}},
			{[]mutation{write("images/Web/image.yml", "address: registry.example.com/stead/x\n")}, []string{"images/Web" + image, "images/Web/image.yml:1: fedora: required"}},
			// It counts as failed, so its host is not checked for the secret that its app lists.
			{[]mutation{
				write("images/Web/image.yml", "address: registry.example.com/stead/x\nfedora: 44\npublic: true\n"),
				write("images/Web/apps/a.yml", "image: registry.example.com/x:1\nmemory: 64M\nsecrets: [a]\n"),
				write("hosts/x/host.yml", "image: Web\nhostname: x.example.com\n"),
			}, []string{"images/Web" + image}},
		}},
		{"Image folder name that ends in a dash", []run{
			{[]mutation{write("images/web-/image.yml", "address: registry.example.com/stead/x\nfedora: 44\n")}, []string{"images/web-" + image}},
			{[]mutation{write("images/web___1/image.yml", "address: registry.example.com/stead/x\nfedora: 44\n")}, []string{"images/web___1" + image}},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var env []string
			if strings.HasPrefix(tt.name, "Update time") {
				if _, err := exec.LookPath("systemd-analyze"); err != nil {
					t.Skip("no systemd-analyze on PATH")
				}
				env = []string{"SYSTEMD_COLORS=1", "LC_ALL=de_DE.UTF-8"} // a user's own settings
			}
			for _, r := range tt.runs {
				got, _, code := runEnv(t, devBin, env, r.muts...)
				if (code == 1) != (r.want != nil) || code > 1 || !slices.Equal(got, r.want) {
					t.Errorf("exit %d, stdout:\n%s\nwant stdout:\n%s", code, strings.Join(got, "\n"), strings.Join(r.want, "\n"))
				}
			}
		})
	}
}

func TestStillValid(t *testing.T) {
	passes := func(t *testing.T, muts ...mutation) {
		t.Helper()
		if got, _, code := run(t, devBin, muts...); code != 0 || got != nil {
			t.Errorf("exit %d, stdout:\n%s\nwant exit 0 and no stdout", code, strings.Join(got, "\n"))
		}
	}
	apps := func(key string, values ...string) (muts []mutation) {
		for i, v := range values {
			muts = append(muts, lateApp("v"+strconv.Itoa(i), key+": "+v+"\n"))
		}
		return muts
	}

	t.Run("Memory sizes that podman reads", func(t *testing.T) {
		passes(t, apps("memory", "64M", "1.5g", "256mb", "268435456", "0", "'256 mb'", ".5g", "1MiB", "1048576", "5.m", "0x1p28", "1e9b", "2T",
			"0b", "0.5", "-0", `""`, "' '", `" 256M\n"`, `'"256M"'`)...)
	})
	t.Run("Host names", func(t *testing.T) {
		for _, n := range []string{"web1", "web1.example.com", strings.Repeat("a", 64), "1", "a--b.4", "Web1.Example.com"} {
			passes(t, replace("hosts/web1/host.yml", "hostname: web1.example.com", "hostname: "+n))
		}
	})
	t.Run("Users", func(t *testing.T) {
		passes(t, lateApp("a", "memory: 64M\nuser: 65534:65534\n"), lateApp("b", "memory: 64M\nuser: nobody\n"),
			lateApp("c", "memory: 64M\nuser: 70000\nhost_root: true\n"), lateApp("d", "memory: 64M\nuser: 65535:nobody\n"),
			lateApp("e", "memory: 64M\nuser: 70000a\n"),
			replace("images/db/apps/forum.yml", "    name: db\n", "    name: db\n    user: 65535:65535\n"))
	})
	t.Run("Data roots", func(t *testing.T) {
		for _, v := range []string{"/srv/apps", "/var/lib/app.data", "/data", "/srv/..a/_b-", "''", ""} {
			passes(t, imageLine("data_root: "+v))
		}
	})
	t.Run("Folder names", func(t *testing.T) {
		const image = "web_1.x--y"
		muts := []mutation{
			write("layers/My Layer/rootfs/etc/x", "x\n"),
			write("images/.old/x", ""), write("hosts/.old one/x", ""),
			write("images/"+image+"/image.yml", "address: registry.example.com/stead/x\nfedora: 44\npublic: true\nimports: [My Layer]\n"),
			write("images/a__b/image.yml", "address: registry.example.com/stead/x\nfedora: 44\npublic: true\n"),
		}
		for _, h := range []string{"web1.example.com", "Web_1", "_x", strings.Repeat("a", 128)} {
			muts = append(muts, write("hosts/"+h+"/host.yml", "image: "+image+"\nhostname: x.example.com\n"))
		}
		passes(t, muts...)
	})
}

func TestCheckFixAfterTheFolder(t *testing.T) {
	t.Run("Fix after the folder", func(t *testing.T) {
		k := newKit(t)
		host, a, b := k.hostKey("host"), k.editorKey("a"), k.editorKey("b")
		dir := k.repo(host, a, b)
		k.encrypt(dir, host, a)
		out, code := k.stead(dir, k.as("a"), "check", ".", "--fix")
		if got, want := k.recipients(filepath.Join(dir, sopsSite)), sorted(host, a, b); code != 0 || out != nil || !slices.Equal(got, want) {
			t.Errorf("exit %d, stdout %q, recipients %q; want exit 0, no stdout and %q", code, out, got, want)
		}
	})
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
