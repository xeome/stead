package main

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const sopsSite = "hosts/web1-test/secrets/site.env.sops"

type sopsKit struct {
	t    *testing.T
	keys string
	home string // so that no key of the user's is found
}

func newKit(t *testing.T) *sopsKit {
	t.Helper()
	for _, tool := range []string{"sops", "ssh-keygen", "age-keygen"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Fatalf("%s is needed for this test: %v", tool, err)
		}
	}
	return &sopsKit{t: t, keys: t.TempDir(), home: t.TempDir()}
}

func (k *sopsKit) exec(dir string, env []string, name string, args ...string) (stdout string, code int) {
	k.t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = env
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	var ee *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &ee):
		code = ee.ExitCode()
	default:
		k.t.Fatal(err)
	}
	k.t.Logf("%s %q: exit %d\n%s%s", name, args, code, out.String(), errb.String())
	return out.String(), code
}

func (k *sopsKit) must(dir string, env []string, name string, args ...string) string {
	k.t.Helper()
	out, code := k.exec(dir, env, name, args...)
	if code != 0 {
		k.t.Fatalf("%s %q: exit %d", name, args, code)
	}
	return out
}

func (k *sopsKit) hostKey(name string) string {
	k.must(k.keys, os.Environ(), "ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "root@"+name, "-f", name)
	return strings.TrimSpace(k.read(filepath.Join(k.keys, name+".pub")))
}

func (k *sopsKit) editorKey(name string) string {
	k.must(k.keys, os.Environ(), "age-keygen", "-o", name)
	return strings.TrimSpace(k.must(k.keys, os.Environ(), "age-keygen", "-y", name))
}

func (k *sopsKit) read(p string) string {
	k.t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		k.t.Fatal(err)
	}
	return string(b)
}

func (k *sopsKit) env(extra ...string) []string {
	env := slices.DeleteFunc(os.Environ(), func(v string) bool {
		return strings.HasPrefix(v, "SOPS_") || strings.HasPrefix(v, "HOME=") || strings.HasPrefix(v, "XDG_CONFIG_HOME=")
	})
	return append(env, append([]string{"HOME=" + k.home, "XDG_CONFIG_HOME=" + k.home}, extra...)...)
}

func (k *sopsKit) as(name string, extra ...string) []string {
	return k.env(append([]string{"SOPS_AGE_KEY_FILE=" + filepath.Join(k.keys, name)}, extra...)...)
}

func (k *sopsKit) asHost(name string) []string {
	empty := filepath.Join(k.keys, "empty")
	write(empty, "")(k.t, "/")
	return k.env("SOPS_AGE_KEY_FILE="+empty, "SOPS_AGE_SSH_PRIVATE_KEY_FILE="+filepath.Join(k.keys, name))
}

func (k *sopsKit) repo(hostKey string, editors ...string) string {
	dir := k.t.TempDir()
	if err := os.CopyFS(dir, os.DirFS("../../testdata/repos/valid")); err != nil {
		k.t.Fatal(err)
	}
	for _, m := range []mutation{remove("hosts/db1"), remove("hosts/web1"), remove("hosts/web1-test/secrets")} {
		m(k.t, dir)
	}
	k.setKeys(dir, hostKey, editors...)
	return dir
}

func (k *sopsKit) setKeys(dir, hostKey string, editors ...string) {
	write("hosts/web1-test/host.yml", "image: web\nhostname: web1-test.example.com\ntest_host: true\nssh_host_key: "+hostKey+"\n")(k.t, dir)
	write("stead.yml", "version: 0.1.0\neditor_keys: ["+strings.Join(editors, ", ")+"]\n")(k.t, dir)
}

func (k *sopsKit) encrypt(dir string, recipients ...string) {
	k.t.Helper()
	k.encryptWith(dir, "", recipients...)
}

func (k *sopsKit) encryptWith(dir, rule string, recipients ...string) {
	k.t.Helper()
	tmp := k.t.TempDir()
	write("cfg.yaml", "creation_rules:\n  - age: "+strconv.Quote(strings.Join(recipients, ","))+"\n"+rule)(k.t, tmp)
	write("plain.env", "KEY=one\nOTHER=two\n")(k.t, tmp)
	out := k.must(tmp, k.env(), "sops", "--config", "cfg.yaml", "encrypt", "--input-type", "dotenv", "--output-type", "dotenv", "plain.env")
	write(sopsSite, out)(k.t, dir)
}

func (k *sopsKit) recipients(p string) []string {
	var out []string
	for _, l := range strings.Split(k.read(p), "\n") {
		if _, r, ok := strings.Cut(l, "__map_recipient="); ok {
			out = append(out, short(r))
		}
	}
	slices.Sort(out)
	return out
}

func short(key string) string {
	if f := strings.Fields(key); len(f) > 1 && strings.HasPrefix(key, "ssh-") {
		return f[0] + " " + f[1]
	}
	return key
}

func sorted(keys ...string) []string {
	for i := range keys {
		keys[i] = short(keys[i])
	}
	slices.Sort(keys)
	return keys
}

func (k *sopsKit) stanza(p, recipient string, i int) string {
	k.t.Helper()
	lines := strings.Split(k.read(p), "\n")
	idx := ""
	for _, l := range lines {
		if strings.HasSuffix(l, "__map_recipient="+recipient) {
			idx, _, _ = strings.Cut(l, "__map_recipient=")
		}
	}
	if idx == "" {
		k.t.Fatalf("%s has no stanza for %s", p, recipient)
	}
	var out string
	for _, l := range lines {
		if rest, ok := strings.CutPrefix(l, idx+"__"); ok {
			out += "sops_age__list_" + strconv.Itoa(i) + "__" + rest + "\n"
		}
	}
	return out
}

func (k *sopsKit) appended(p, text string) string {
	cp := filepath.Join(k.t.TempDir(), "copy.env.sops")
	write(cp, k.read(p)+text)(k.t, "/")
	return cp
}

func (k *sopsKit) decrypt(p string, env []string) int {
	k.t.Helper()
	_, code := k.exec("/", env, "sops", "-d", "--input-type", "dotenv", "--output-type", "dotenv", p)
	return code
}

func (k *sopsKit) stead(dir string, env []string, args ...string) (stdout []string, code int) {
	k.t.Helper()
	out, code := k.exec(dir, env, devBin, args...)
	if s := strings.TrimRight(out, "\n"); s != "" {
		stdout = strings.Split(s, "\n")
	}
	return stdout, code
}

func (k *sopsKit) noSopsConfig(dir string) {
	k.t.Helper()
	if err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Name() == ".sops.yaml" {
			k.t.Errorf("%s exists", p)
		}
		return err
	}); err != nil {
		k.t.Fatal(err)
	}
}

func (k *sopsKit) values(p string) []string {
	return slices.DeleteFunc(strings.Split(k.read(p), "\n"), func(l string) bool { return strings.HasPrefix(l, "sops_") })
}

func TestCheckFix(t *testing.T) {
	t.Run("Fix adds a new editor key", func(t *testing.T) {
		k := newKit(t)
		host, a, b := k.hostKey("host"), k.editorKey("a"), k.editorKey("b")
		dir := k.repo(host, a, b)
		k.encrypt(dir, host, a)
		out, code := k.stead(dir, k.as("a"), "check", "--fix")
		if code != 0 || out != nil {
			t.Errorf("exit %d, stdout %q; want exit 0 and nothing", code, out)
		}
		if got, want := k.recipients(filepath.Join(dir, sopsSite)), sorted(host, a, b); !slices.Equal(got, want) {
			t.Errorf("recipients %q, want %q", got, want)
		}
		if code := k.decrypt(filepath.Join(dir, sopsSite), k.as("b")); code != 0 {
			t.Errorf("the new editor cannot decrypt: sops exit %d", code)
		}
		if _, code := k.stead(dir, k.env(), "check"); code != 0 {
			t.Errorf("check after --fix: exit %d", code)
		}
		k.noSopsConfig(dir)
	})

	t.Run("Fix after an editor key is removed", func(t *testing.T) {
		k := newKit(t)
		host, a, b := k.hostKey("host"), k.editorKey("a"), k.editorKey("b")
		dir := k.repo(host, b)
		k.encrypt(dir, host, a, b)
		file := filepath.Join(dir, sopsSite)
		oldA := k.stanza(file, a, 2)

		// The control: before the fix, the removed editor's stanza grafted at the next free index opens the file.
		if code := k.decrypt(k.appended(file, k.stanza(file, a, 3)), k.as("a")); code != 0 {
			t.Fatalf("control: the grafted stanza does not open the file before the fix: sops exit %d", code)
		}

		out, code := k.stead(dir, k.as("b"), "check", "--fix")
		want := []string{sopsSite + ": change its values: a removed editor key could read them"}
		if code != 0 || !slices.Equal(out, want) {
			t.Errorf("exit %d, stdout %q; want exit 0 and %q", code, out, want)
		}
		if got, want := k.recipients(file), sorted(host, b); !slices.Equal(got, want) {
			t.Errorf("recipients %q, want %q", got, want)
		}
		if code := k.decrypt(file, k.as("b")); code != 0 {
			t.Errorf("the kept editor cannot decrypt: sops exit %d", code)
		}
		if code := k.decrypt(k.appended(file, oldA), k.as("a")); code != 25 {
			t.Errorf("the removed editor's old stanza: sops exit %d, want 25", code)
		}
		k.noSopsConfig(dir)
	})

	t.Run("Fix interrupted after one sops call", func(t *testing.T) {
		k := newKit(t)
		host, a, b := k.hostKey("host"), k.editorKey("a"), k.editorKey("b")
		dir := k.repo(host, b)
		k.encrypt(dir, host, a, b)
		file := filepath.Join(dir, sopsSite)
		oldA := k.stanza(file, a, 2)
		real, err := exec.LookPath("sops")
		if err != nil {
			t.Fatal(err)
		}
		bin := t.TempDir()
		write(filepath.Join(bin, "sops"), "#!/bin/sh\n[ -e \"$0.ran\" ] && exit 1\n: >\"$0.ran\"\nexec '"+real+"' \"$@\"\n")(t, "/")
		if err := os.Chmod(filepath.Join(bin, "sops"), 0o755); err != nil {
			t.Fatal(err)
		}
		k.stead(dir, k.as("b", "PATH="+bin+":"+os.Getenv("PATH")), "check", "--fix")
		if _, code := k.stead(dir, k.env(), "check"); code == 0 {
			if code := k.decrypt(k.appended(file, oldA), k.as("a")); code != 25 {
				t.Errorf("the file passes the check, and the removed editor's old stanza opens it: sops exit %d, want 25", code)
			}
		}
	})

	t.Run("Fix with a key that opens no file", func(t *testing.T) {
		k := newKit(t)
		host, a, c := k.hostKey("host"), k.editorKey("a"), k.editorKey("c")
		dir := k.repo(host, a, c)
		k.encrypt(dir, host, a)
		out, code := k.stead(dir, k.as("c"), "check", "--fix")
		named := slices.ContainsFunc(out, func(l string) bool { return strings.HasPrefix(l, sopsSite+": sops ") })
		if code != 1 || !named {
			t.Errorf("exit %d, stdout:\n%s\nwant exit 1 and a line for %s", code, strings.Join(out, "\n"), sopsSite)
		}
		line := sopsSite + ": sops failed (exit status 128); an editor whose key the file lists must run stead check --fix"
		if !slices.Contains(out, line) {
			t.Errorf("stdout:\n%s\nwant the line %q", strings.Join(out, "\n"), line)
		}
	})

	t.Run("Fix after a host key swap", func(t *testing.T) {
		k := newKit(t)
		old, host, a := k.hostKey("old"), k.hostKey("host"), k.editorKey("a")
		dir := k.repo(host, a)
		k.encrypt(dir, old, a)
		file := filepath.Join(dir, sopsSite)
		before, oldHost := k.values(file), k.stanza(file, old, 2)
		out, code := k.stead(dir, k.as("a"), "check", "--fix")
		if code != 0 || out != nil {
			t.Errorf("exit %d, stdout %q; want exit 0 and nothing", code, out)
		}
		if got, want := k.recipients(file), sorted(host, a); !slices.Equal(got, want) {
			t.Errorf("recipients %q, want %q", got, want)
		}
		if slices.Equal(k.values(file), before) {
			t.Errorf("the values were not encrypted again")
		}
		if code := k.decrypt(k.appended(file, oldHost), k.asHost("old")); code != 25 {
			t.Errorf("the old host key's stanza: sops exit %d, want 25", code)
		}
	})

	t.Run("Fix without sops", func(t *testing.T) {
		k := newKit(t)
		host, a, b := k.hostKey("host"), k.editorKey("a"), k.editorKey("b")
		dir := k.repo(host, a, b)
		k.encrypt(dir, host, a)
		out, stderr, code := runIn(t, devBin, dir, append(k.as("a"), "PATH="+t.TempDir()), "check", "--fix")
		lines := strings.Split(strings.TrimSuffix(stderr, "\n"), "\n")
		if code != 1 || out != "" || len(lines) != 1 || !strings.HasPrefix(lines[0], "stead: ") || !strings.Contains(lines[0], "sops") {
			t.Errorf("exit %d, stdout %q, stderr %q; want exit 1, no stdout and one stderr line naming sops", code, out, stderr)
		}
	})
}

func TestSecretEdit(t *testing.T) {
	editor := func(t *testing.T) string {
		p := filepath.Join(t.TempDir(), "editor")
		write(p, "#!/bin/sh\nprintf 'KEY=one\\n' >\"$1\"\n")(t, "/")
		if err := os.Chmod(p, 0o755); err != nil {
			t.Fatal(err)
		}
		return "EDITOR=" + p
	}

	t.Run("Edit a new secret", func(t *testing.T) {
		k := newKit(t)
		host, a, b := k.hostKey("host"), k.editorKey("a"), k.editorKey("b")
		dir := k.repo(host, a, b)
		if out, code := k.stead(dir, k.as("a", editor(t)), "secret", "edit", "web1-test", "site"); code != 0 {
			t.Fatalf("exit %d, stdout %q", code, out)
		}
		file := filepath.Join(dir, sopsSite)
		if !slices.ContainsFunc(strings.Split(k.read(file), "\n"), func(l string) bool { return strings.HasPrefix(l, "sops_version=") }) {
			t.Errorf("no sops_version line in:\n%s", k.read(file))
		}
		if got, want := k.recipients(file), sorted(host, a, b); !slices.Equal(got, want) {
			t.Errorf("recipients %q, want %q", got, want)
		}
		if out, code := k.stead(dir, k.env(), "check"); code != 0 {
			t.Errorf("check after edit: exit %d, stdout %q", code, out)
		}
		k.noSopsConfig(dir)
	})

	t.Run("Edit a secret whose recipients differ", func(t *testing.T) {
		k := newKit(t)
		host, a, b := k.hostKey("host"), k.editorKey("a"), k.editorKey("b")
		dir := k.repo(host, b)
		k.encrypt(dir, host, a, b)
		file := filepath.Join(dir, sopsSite)
		before := k.read(file)
		_, code := k.stead(dir, k.as("b", editor(t)), "secret", "edit", "web1-test", "site")
		if code != 1 || k.read(file) != before {
			t.Errorf("exit %d, file changed: %v; want exit 1 and the file as it was", code, k.read(file) != before)
		}
	})

	t.Run("Edit a secret with a selector set outside stead", func(t *testing.T) {
		k := newKit(t)
		host, a := k.hostKey("host"), k.editorKey("a")
		dir := k.repo(host, a)
		k.encryptWith(dir, "    encrypted_regex: ^KEY$\n", host, a)
		file := filepath.Join(dir, sopsSite)
		before := k.read(file)
		line := slices.IndexFunc(strings.Split(before, "\n"), func(l string) bool { return strings.HasPrefix(l, "sops_encrypted_regex=") }) + 1
		if line == 0 {
			t.Fatalf("sops wrote no sops_encrypted_regex line:\n%s", before)
		}
		out, code := k.stead(dir, k.as("a", editor(t)), "secret", "edit", "web1-test", "site")
		want := []string{sopsSite + ":" + strconv.Itoa(line) + ": sops_encrypted_regex: set outside stead; copy its values (sops decrypt --input-type dotenv --output-type dotenv " + sopsSite + "), delete it and run stead secret edit web1-test site"}
		if code != 1 || !slices.Equal(out, want) || k.read(file) != before {
			t.Errorf("exit %d, stdout %q, file changed: %v; want exit 1, %q and the file as it was", code, out, k.read(file) != before, want)
		}
	})

	t.Run("Edit with a removed editor and an unknown key in host.yml", func(t *testing.T) {
		k := newKit(t)
		host, a, b := k.hostKey("host"), k.editorKey("a"), k.editorKey("b")
		dir := k.repo(host, b)
		k.encrypt(dir, host, a, b)
		replace("hosts/web1-test/host.yml", "test_host: true\n", "test_host: true\nbogus: 1\n")(t, dir)
		file := filepath.Join(dir, sopsSite)
		before := k.read(file)
		out, code := k.stead(dir, k.as("b", editor(t)), "secret", "edit", "web1-test", "site")
		want := []string{"hosts/web1-test/host.yml:4: bogus: unknown key"}
		if code != 1 || !slices.Equal(out, want) || k.read(file) != before {
			t.Errorf("exit %d, stdout %q, file changed: %v; want exit 1, %q and the file as it was", code, out, k.read(file) != before, want)
		}
	})

	t.Run("Edit on a host without a host key", func(t *testing.T) {
		k := newKit(t)
		a := k.editorKey("a")
		dir := k.repo("x", a)
		write("hosts/web1-test/host.yml", "image: web\nhostname: web1-test.example.com\n")(t, dir)
		_, code := k.stead(dir, k.as("a", editor(t)), "secret", "edit", "web1-test", "site")
		if _, err := os.Stat(filepath.Join(dir, "hosts/web1-test/secrets")); code != 1 || !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("exit %d, secrets/: %v; want exit 1 and no secrets/", code, err)
		}
	})

	t.Run("Edit with no editor keys", func(t *testing.T) {
		k := newKit(t)
		dir := k.repo(k.hostKey("host"))
		_, code := k.stead(dir, k.env(editor(t)), "secret", "edit", "web1-test", "site")
		if _, err := os.Stat(filepath.Join(dir, "hosts/web1-test/secrets")); code != 1 || !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("exit %d, secrets/: %v; want exit 1 and no secrets/", code, err)
		}
	})

	t.Run("Edit a secret with a bad name", func(t *testing.T) {
		k := newKit(t)
		host, a := k.hostKey("host"), k.editorKey("a")
		dir := k.repo(host, a)
		_, code := k.stead(dir, k.as("a", editor(t)), "secret", "edit", "web1-test", "../site")
		if _, err := os.Stat(filepath.Join(dir, "hosts/web1-test/secrets")); code != 1 || !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("exit %d, secrets/: %v; want exit 1 and no secrets/", code, err)
		}
	})
}

func TestSecretEditNotes(t *testing.T) {
	const dir = "hosts/web1-test/secrets/"
	// body gets the file that sops opens as $1.
	editor := func(t *testing.T, body string) string {
		t.Helper()
		p := filepath.Join(t.TempDir(), "editor")
		write(p, "#!/bin/sh\n"+body+"\n")(t, "/")
		chmodX(t, p)
		return "EDITOR=" + p
	}
	const edited = `printf 'KEY=%s\n' "$$" >"$1"`
	setup := func(t *testing.T) (k *sopsKit, repo string) {
		t.Helper()
		k = newKit(t)
		return k, k.repo(k.hostKey("host"), k.editorKey("a"))
	}
	edit := func(t *testing.T, k *sopsKit, repo, name, body string, want ...string) {
		t.Helper()
		out, code := k.stead(repo, k.as("a", editor(t, body)), "secret", "edit", "web1-test", name)
		if code != 0 || !slices.Equal(out, want) {
			t.Errorf("edit %s: exit %d, stdout %q; want exit 0 and %q", name, code, out, want)
		}
	}
	created := func(t *testing.T, repo, name string, want bool) {
		t.Helper()
		if _, err := os.Stat(filepath.Join(repo, dir, name+".env.sops")); (err == nil) != want || err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: %v; want the file to exist: %v", name, err, want)
		}
	}

	t.Run("Editor closed without a change", func(t *testing.T) {
		k, repo := setup(t)
		edit(t, k, repo, "other", "exit 0")
		created(t, repo, "other", false)
		edit(t, k, repo, "site", edited)
		before := k.read(filepath.Join(repo, sopsSite))
		edit(t, k, repo, "site", "exit 0")
		if after := k.read(filepath.Join(repo, sopsSite)); after != before {
			t.Errorf("the file changed from:\n%s\nto:\n%s", before, after)
		}
		if _, code := k.stead(repo, k.as("a", editor(t, "exit 3")), "secret", "edit", "web1-test", "site"); code != 1 {
			t.Errorf("an editor that fails: exit %d, want 1", code)
		}
	})

	t.Run("New secret that no app lists", func(t *testing.T) {
		k, repo := setup(t)
		note := func(name string) string { return dir + name + ".env.sops: no app or plugin of web1-test uses it yet" }
		edit(t, k, repo, "sit", edited, note("sit"))
		created(t, repo, "sit", true)
		edit(t, k, repo, "sit", edited)
		edit(t, k, repo, "registry", edited)

		// Plugin bell does not ship, because no app sets its key.
		write("plugins/bell/plugin.yml", "app_settings: true\nsecrets: [chime]\n")(t, repo)
		plugin("images/web/image.yml", "  bell: {}\n")(t, repo)
		edit(t, k, repo, "chime", edited, note("chime"))

		replace("images/web/image.yml", "fedora: 44\n", "")(t, repo)
		edit(t, k, repo, "more", edited)
		created(t, repo, "more", true)
	})

	t.Run("New secret that an app lists", func(t *testing.T) {
		k, repo := setup(t)
		write("plugins/ntfy/plugin.yml", "app_settings: false\nsecrets: [alerts]\n")(t, repo)
		lateApp("a", "memory: 64M\nsecrets: [tls/KEY:/run/key]\n")(t, repo)
		write("images/web/apps/p.yml", "containers:\n"+
			"  - {name: a, image: registry.example.com/x:1, memory: 64M}\n"+
			"  - {name: b, image: registry.example.com/x:1, memory: 64M, secrets: [second]}\n")(t, repo)
		for _, n := range []string{"site", "tls", "alerts", "second"} {
			edit(t, k, repo, n, edited)
			created(t, repo, n, true)
		}
	})
}
