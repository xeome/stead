package build_test

import (
	"archive/tar"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/xeome/stead/internal/build"
	"github.com/xeome/stead/internal/hostfiles"
	"github.com/xeome/stead/internal/render"
	"github.com/xeome/stead/internal/repo"
)

const (
	y        = "images/web/apps/y.yml"
	site     = "images/edge/apps/site.yml"
	unitDir  = "/usr/lib/systemd/system/"
	baseUnit = "layers/base/rootfs/usr/lib/systemd/system/"
	install  = "[Unit]\nDescription=Hello\n\n[Service]\nExecStart=/usr/bin/true\n\n[Install]\nWantedBy=multi-user.target\n"
)

var (
	digest = "sha256:" + strings.Repeat("1", 64)
	baseID = "sha256:" + strings.Repeat("2", 64)
	clean  = build.Labels{Revision: strings.Repeat("a", 40), CLIRevision: strings.Repeat("b", 40)}
)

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

func link(p, target string) mutation {
	return func(t *testing.T, dir string) {
		p := filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, p); err != nil {
			t.Fatal(err)
		}
	}
}

func edited(p, old, new string) mutation {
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

func load(t *testing.T, muts ...mutation) *repo.Repo {
	t.Helper()
	return loadRepo(t, "valid", muts...)
}

func loadRepo(t *testing.T, fixture string, muts ...mutation) *repo.Repo {
	t.Helper()
	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS("../../testdata/repos/"+fixture)); err != nil {
		t.Fatal(err)
	}
	for _, m := range muts {
		m(t, dir)
	}
	r, fails := repo.Load(dir, "")
	fails = append(fails, render.Check(r)...)
	if len(fails) > 0 {
		t.Fatalf("load: %v", fails)
	}
	return r
}

type context struct {
	dir   string
	file  string
	units []hostfiles.Unit
}

func read(t *testing.T, dir string, units []hostfiles.Unit, err error) context {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "Containerfile"))
	return context{dir, string(b), units}
}

func shared(t *testing.T, name string, l build.Labels, muts ...mutation) context {
	t.Helper()
	return sharedOf(t, load(t, muts...), name, l)
}

func sharedOf(t *testing.T, r *repo.Repo, name string, l build.Labels) context {
	t.Helper()
	levels, fails := render.Image(r, name, pin)
	if len(fails) > 0 {
		t.Fatalf("render: %v", fails)
	}
	dir := t.TempDir()
	units, err := build.Shared(dir, r.Images[name], levels, l)
	return read(t, dir, units, err)
}

func host(t *testing.T, name string, muts ...mutation) context {
	t.Helper()
	return hostOf(t, load(t, muts...), name)
}

func hostOf(t *testing.T, r *repo.Repo, name string) context {
	t.Helper()
	tree, fails := render.Host(r, name)
	if len(fails) > 0 {
		t.Fatalf("render: %v", fails)
	}
	dir := t.TempDir()
	units, err := build.Host(dir, baseID, r.Images[r.Hosts[name].Image], tree, clean)
	return read(t, dir, units, err)
}

var scriptRe = regexp.MustCompile(`(?ms)^RUN[^\n]*<<'EOF'\n(.*?\n)EOF$`)

func (c context) script(t *testing.T, i int) string {
	t.Helper()
	all := scriptRe.FindAllStringSubmatch(c.file, -1)
	if i < 0 {
		i += len(all)
	}
	if i < 0 || i >= len(all) {
		t.Fatalf("the Containerfile has %d RUN scripts, want one at %d:\n%s", len(all), i, c.file)
	}
	return all[i][1]
}

func (c context) lines() []string { return strings.Split(c.file, "\n") }

func (c context) reports(u hostfiles.Unit) bool { return slices.Contains(c.units, u) }

func run(t *testing.T, script string, real bool, fakes map[string]string) (log []string, out string, code int) {
	t.Helper()
	bin, tmp, logFile := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "log")
	for _, name := range []string{"dnf", "uname", "curl", "sha256sum", "chmod", "rm", "ln", "systemctl", "semanage", "quadlet", "systemd-analyze", "bootc", "rpm", "nginx"} {
		body := "#!/bin/sh\necho \"" + name + " $*\" >>\"$LOG\"\n" + fakes[name] + "\n"
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// The one command a step calls by its full path.
	script = strings.ReplaceAll(script, "/usr/libexec/podman/quadlet", "quadlet")
	cmd := exec.Command("/bin/sh", "-c", script)
	cmd.Env = []string{"PATH=" + bin, "LOG=" + logFile, "TMPDIR=" + tmp}
	if real {
		cmd.Env[0] += ":" + os.Getenv("PATH")
	}
	b, err := cmd.CombinedOutput()
	var ee *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &ee):
		code = ee.ExitCode()
	default:
		t.Fatal(err)
	}
	made := regexp.MustCompile(regexp.QuoteMeta(tmp) + `/[^/\s]+`)
	if l, err := os.ReadFile(logFile); err == nil {
		log = strings.Split(strings.TrimRight(made.ReplaceAllString(string(l), "/services"), "\n"), "\n")
	}
	return log, made.ReplaceAllString(string(b), "/services"), code
}

const verifyServices = "systemd-analyze verify /services/"

func makes(services ...string) string {
	return `for dir; do :; done; for s in ` + strings.Join(services, " ") + `; do : >"$dir/$s"; done`
}

func called(t *testing.T, log []string, name string) []string {
	t.Helper()
	var found [][]string
	for _, l := range log {
		if f := strings.Fields(l); f[0] == name && !strings.HasPrefix(l, verifyServices) {
			found = append(found, f[1:])
		}
	}
	if len(found) != 1 {
		t.Fatalf("%s ran %d times, want once; the step ran:\n%s", name, len(found), strings.Join(log, "\n"))
	}
	return found[0]
}

func entries(t *testing.T, p string) []*tar.Header {
	t.Helper()
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []*tar.Header
	for r := tar.NewReader(f); ; {
		h, err := r.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, h)
	}
}

func names(hs []*tar.Header) []string {
	var out []string
	for _, h := range hs {
		out = append(out, h.Name)
	}
	return out
}

func tarFile(t *testing.T, p, name string) string {
	t.Helper()
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for r := tar.NewReader(f); ; {
		h, err := r.Next()
		if err != nil {
			t.Fatalf("%s: no %s: %v", p, name, err)
		}
		if h.Name == name {
			b, err := io.ReadAll(r)
			if err != nil {
				t.Fatal(err)
			}
			return string(b)
		}
	}
}

func TestSharedSecretFiles(t *testing.T) {
	t.Run("File entries of single apps and pod members", func(t *testing.T) {
		const forum = "images/db/apps/forum.yml"
		c := shared(t, "db", clean,
			write("images/db/apps/cache.yml", "image: registry.example.com/cache:1\nmemory: 64M\n"+
				"secrets: [registry/REGISTRY_USER:/run/secrets/user, forum/FORUM_DB_PASSWORD:/run/secrets/pw]\n"),
			edited(forum, "    secrets: [forum]\n    quadlet:", "    secrets: [forum, forum/FORUM_DB_PASSWORD:/run/secrets/pw]\n    quadlet:"),
			edited(forum, "data]\n    secrets: [forum]\n", "data]\n    secrets: [forum, registry/REGISTRY_TOKEN:/run/secrets/token]\n"))
		got := tarFile(t, filepath.Join(c.dir, "hostfiles.tar"), "usr/lib/stead/secret-files")
		if want := "forum FORUM_DB_PASSWORD\nregistry REGISTRY_TOKEN\nregistry REGISTRY_USER\n"; got != want {
			t.Errorf("secret-files holds %q, want %q", got, want)
		}
	})
	t.Run("Image without file entries", func(t *testing.T) {
		c := shared(t, "db", clean)
		if got := tarFile(t, filepath.Join(c.dir, "hostfiles.tar"), "usr/lib/stead/secret-files"); got != "" {
			t.Errorf("secret-files holds %q, want it empty", got)
		}
	})
}

func TestSharedPackages(t *testing.T) {
	c := shared(t, "web", clean)
	if !strings.HasPrefix(c.file, "FROM quay.io/fedora/fedora-bootc:44\nRUN ") {
		t.Errorf("the Containerfile does not start with FROM quay.io/fedora/fedora-bootc:44 and a RUN step:\n%.200s", c.file)
	}
	const release = "https://github.com/getsops/sops/releases/download/v3.13.3/sops-v3.13.3.linux."
	tests := []struct {
		name, machine, check string
		url, sum             string // empty: the step fails before it installs sops
	}{
		{"Shared image holds greenboot and sops", "x86_64", "", release + "amd64", "e5bec3346a873ae91d871550f3e698c1aad962aff462a080e40f25fde17fef6b"},
		{"sops on an arm64 build machine", "aarch64", "", release + "arm64", "53b0abacd38ef1b12a66d6c100956691b9cefce018d91f81e73ddf7438b94d77"},
		{"a machine with no sops release", "riscv64", "", "", ""},
		{"a download with another checksum", "x86_64", "exit 1", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			log, out, code := run(t, c.script(t, 0), false, map[string]string{
				"uname":     "echo " + tt.machine,
				"sha256sum": "read -r line; echo \"stdin $line\" >>\"$LOG\"; " + tt.check,
			})
			installed := slices.Contains(log, "chmod 755 /usr/bin/sops")
			if tt.url == "" {
				if code == 0 || installed {
					t.Errorf("exit %d, sops installed %v; want a failure before sops is installed\n%s", code, installed, out)
				}
				return
			}
			if code != 0 || !installed {
				t.Fatalf("exit %d, sops installed %v\n%s\nthe step ran:\n%s", code, installed, out, strings.Join(log, "\n"))
			}
			if dnf := strings.Fields(log[0]); dnf[0] != "dnf" || !slices.Contains(dnf, "install") || !slices.Contains(dnf, "greenboot") ||
				slices.Contains(dnf, "greenboot-default-health-checks") {
				t.Errorf("the first command is %q, want a dnf install of greenboot without greenboot-default-health-checks", log[0])
			}
			if curl := called(t, log, "curl"); !slices.Contains(curl, tt.url) || !slices.Contains(curl, "/usr/bin/sops") {
				t.Errorf("curl %q, want %s saved as /usr/bin/sops", curl, tt.url)
			}
			if want := "stdin " + tt.sum + "  /usr/bin/sops"; !slices.Contains(log, want) {
				t.Errorf("sha256sum did not read %q; the step ran:\n%s", want, strings.Join(log, "\n"))
			}
		})
	}
}

func TestSharedLevels(t *testing.T) {
	t.Run("Fragment after its level's files", func(t *testing.T) {
		c := shared(t, "web", clean,
			write("images/web/Containerfile", "RUN useradd -r app"),
			write("images/web/rootfs/etc/issue", "Web.\n"))
		fragments := []string{"RUN dnf -y install htop", "RUN useradd -r app"}
		var steps []string
		for _, l := range c.lines() {
			if strings.HasPrefix(l, "ADD ") || slices.Contains(fragments, l) {
				steps = append(steps, l)
			}
		}
		want := []string{"ADD hostfiles.tar /", "ADD level-0.tar /", fragments[0], "ADD level-1.tar /", fragments[1]}
		if !slices.Equal(steps, want) {
			t.Fatalf("the files and fragments come as %q, want %q", steps, want)
		}
		if got := names(entries(t, filepath.Join(c.dir, "level-0.tar"))); !slices.Equal(got, []string{"etc/motd"}) {
			t.Errorf("level-0.tar holds %q, want only layer base's etc/motd", got)
		}
		image := names(entries(t, filepath.Join(c.dir, "level-1.tar")))
		for _, p := range []string{"etc/issue", "usr/share/containers/systemd/site.container"} {
			if !slices.Contains(image, p) {
				t.Errorf("level-1.tar has no %s", p)
			}
		}
		if hf := names(entries(t, filepath.Join(c.dir, "hostfiles.tar"))); !slices.Contains(hf, "usr/libexec/stead/update") {
			t.Errorf("hostfiles.tar has no usr/libexec/stead/update: %q", hf)
		}
		if at := strings.Index(c.file, fragments[1]); strings.Contains(c.file[:at], "systemctl") || strings.Contains(c.file[:at], "bootc container lint") {
			t.Errorf("a unit switch or a check comes before the last fragment:\n%s", c.file)
		}
	})
}

// stead removes one folder when a signal ends a build, so no temp folder may be elsewhere.
func TestTempFoldersStayBesideTheContext(t *testing.T) {
	r := load(t, write("hosts/web1/rootfs/etc/motd", "Hello.\n"))
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "missing")) // a temp folder in $TMPDIR fails
	for _, c := range []context{sharedOf(t, r, "web", clean), hostOf(t, r, "web1")} {
		files, err := os.ReadDir(c.dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			if f.IsDir() {
				t.Errorf("podman's build context holds the folder %s", f.Name())
			}
		}
	}
}

func TestSharedLevelOrder(t *testing.T) {
	r := load(t, write("images/web/Containerfile", "RUN useradd -r app"))
	levels, fails := render.Image(r, "web", pin)
	if len(fails) > 0 {
		t.Fatalf("render: %v", fails)
	}
	dir := t.TempDir()
	c := read(t, dir, nil, discard(build.Shared(dir, r.Images["web"], levels[len(levels)-1:], clean)))
	if !slices.Contains(c.lines(), "RUN useradd -r app") || slices.Contains(c.lines(), "RUN dnf -y install htop") {
		t.Errorf("the build of the image's level alone does not run that level's fragment, and only it:\n%s", c.file)
	}
}

func discard(_ []hostfiles.Unit, err error) error { return err }

func TestSharedUnits(t *testing.T) {
	switches := func(t *testing.T, c context) (enabled, disabled, semanage []string) {
		t.Helper()
		log, out, code := run(t, c.script(t, -3), false, nil)
		if code != 0 || len(log) != 3 {
			t.Fatalf("exit %d\n%s\nthe step ran:\n%s", code, out, strings.Join(log, "\n"))
		}
		e, d := strings.Fields(log[0]), strings.Fields(log[1])
		if !slices.Equal(e[:2], []string{"systemctl", "enable"}) || !slices.Equal(d[:2], []string{"systemctl", "disable"}) {
			t.Fatalf("the step ran:\n%s\nwant systemctl enable, then systemctl disable", strings.Join(log, "\n"))
		}
		slices.Sort(e[2:])
		return e[2:], d[2:], called(t, log, "semanage")
	}
	stock := hostfiles.Unit{Name: "bootc-fetch-apply-updates.timer", On: false, Reason: "stead-update replaces it"}

	t.Run("rootfs unit with an Install section", func(t *testing.T) {
		c := shared(t, "web", clean,
			write(baseUnit+"hello.service", install),
			write(baseUnit+"plain.service", "[Service]\nExecStart=/usr/bin/true\n"),
			link(baseUnit+"boot.automount", "/dev/null"))
		enabled, disabled, _ := switches(t, c)
		if want := []string{"greenboot-healthcheck.service", "hello.service", "stead-secrets.service", "stead-update.timer"}; !slices.Equal(enabled, want) {
			t.Errorf("enabled %q, want %q", enabled, want)
		}
		if !slices.Equal(disabled, []string{stock.Name}) {
			t.Errorf("disabled %q, want only %s", disabled, stock.Name)
		}
		for _, u := range []hostfiles.Unit{
			{Name: "hello.service", On: true, Reason: "rootfs/ unit with [Install]"},
			{Name: "stead-update.timer", On: true, Reason: "update time *-*-* 04:00"},
			stock,
		} {
			if !c.reports(u) {
				t.Errorf("the report has no %+v: %+v", u, c.units)
			}
		}
		for _, u := range c.units {
			if u.Name == "plain.service" {
				t.Errorf("the report holds %+v", u)
			}
		}
	})

	const (
		baseEtc = "layers/base/rootfs/etc/systemd/system/"
		webEtc  = "images/web/rootfs/etc/systemd/system/"
	)
	only := func(t *testing.T, c context, name, level string) {
		t.Helper()
		want := hostfiles.Unit{Name: name, Reason: "masked in " + level + " rootfs/"}
		for _, u := range c.units {
			if u.Name == name && u != want {
				t.Errorf("the report holds %+v", u)
			}
		}
		if !c.reports(want) {
			t.Errorf("the report has no %+v: %+v", want, c.units)
		}
	}
	verified := func(t *testing.T, c context) []string {
		t.Helper()
		log, out, code := run(t, c.script(t, -2), true, nil)
		if code != 0 {
			t.Errorf("the checks exit %d\n%s", code, out)
		}
		return called(t, log, "systemd-analyze")
	}

	t.Run("Unit masked through /etc", func(t *testing.T) {
		c := shared(t, "web", clean,
			write(baseUnit+"hello.service", install),
			link(webEtc+"hello.service", "/dev/null"))
		enabled, _, _ := switches(t, c)
		if want := []string{"greenboot-healthcheck.service", "stead-secrets.service", "stead-update.timer"}; !slices.Equal(enabled, want) {
			t.Errorf("enabled %q, want %q", enabled, want)
		}
		only(t, c, "hello.service", "image web")
		if got := verified(t, c); slices.Contains(got, unitDir+"hello.service") {
			t.Errorf("verified %q, want no hello.service", got)
		}
	})

	t.Run("Masked unit of stead's own", func(t *testing.T) {
		c := shared(t, "web", clean, link(baseEtc+"stead-update.timer", "/dev/null"))
		enabled, _, _ := switches(t, c)
		if want := []string{"greenboot-healthcheck.service", "stead-secrets.service"}; !slices.Equal(enabled, want) {
			t.Errorf("enabled %q, want %q", enabled, want)
		}
		only(t, c, "stead-update.timer", "layer base")
		if got := verified(t, c); slices.Contains(got, unitDir+"stead-update.timer") || !slices.Contains(got, unitDir+"stead-update.service") {
			t.Errorf("verified %q, want stead-update.service and no stead-update.timer", got)
		}
	})

	t.Run("Drop-in for a masked unit", func(t *testing.T) {
		c := shared(t, "web", clean,
			link(baseEtc+"sshd.service", "/dev/null"),
			write(webEtc+"sshd.service.d/limits.conf", "[Service]\nLimitNOFILE=4096\n"))
		only(t, c, "sshd.service", "layer base")
		if got := verified(t, c); slices.Contains(got, "/etc/systemd/system/sshd.service") {
			t.Errorf("verified %q, want no sshd.service", got)
		}
	})

	t.Run("a unit in /etc over a mask in /usr/lib", func(t *testing.T) {
		c := shared(t, "web", clean,
			link(baseUnit+"hello.service", "/dev/null"),
			write(webEtc+"hello.service", install))
		enabled, _, _ := switches(t, c)
		if !slices.Contains(enabled, "hello.service") || !c.reports(hostfiles.Unit{Name: "hello.service", On: true, Reason: "rootfs/ unit with [Install]"}) {
			t.Errorf("enabled %q, report %+v; want hello.service on", enabled, c.units)
		}
	})

	const webUnit = "images/web/rootfs/usr/lib/systemd/system/"
	t.Run("Later level masks a unit", func(t *testing.T) {
		c := shared(t, "web", clean,
			write(baseUnit+"hello.service", install),
			write(baseUnit+"gone.service", install),
			link(webUnit+"hello.service", "/dev/null"),
			write(webUnit+"gone.service", "[Service]\nExecStart=/usr/bin/true\n"))
		enabled, _, _ := switches(t, c)
		if want := []string{"greenboot-healthcheck.service", "stead-secrets.service", "stead-update.timer"}; !slices.Equal(enabled, want) {
			t.Errorf("enabled %q, want %q", enabled, want)
		}
		only(t, c, "hello.service", "image web")
		for _, u := range c.units {
			if u.Name == "gone.service" {
				t.Errorf("the report holds %+v", u)
			}
		}
		log, out, code := run(t, c.script(t, -2), true, nil)
		verified := called(t, log, "systemd-analyze")
		if code != 0 || slices.Contains(verified, unitDir+"hello.service") || !slices.Contains(verified, unitDir+"gone.service") {
			t.Errorf("exit %d, verified %q; want a pass with gone.service and without hello.service\n%s", code, verified, out)
		}
		if n := strings.Count(c.script(t, -2), "\n/usr/lib/systemd/system/gone.service\n"); n != 1 {
			t.Errorf("the /var check names gone.service %d times, want once", n)
		}
	})

	t.Run("Template unit without a default instance", func(t *testing.T) {
		c := shared(t, "web", clean,
			write(baseUnit+"tmpl@.service", install),
			write(baseUnit+"inst@.service", install+"DefaultInstance=main\n"),
			write(baseUnit+"spaced.service", strings.Replace(install, "[Install]", "  [Install]  ", 1)))
		enabled, _, _ := switches(t, c)
		if want := []string{"greenboot-healthcheck.service", "inst@.service", "spaced.service", "stead-secrets.service", "stead-update.timer"}; !slices.Equal(enabled, want) {
			t.Errorf("enabled %q, want %q", enabled, want)
		}
		for name, want := range map[string]bool{"tmpl@.service": false, "inst@.service": true, "spaced.service": true} {
			if got := c.reports(hostfiles.Unit{Name: name, On: true, Reason: "rootfs/ unit with [Install]"}); got != want {
				t.Errorf("the report holds %s on: %v, want %v", name, got, want)
			}
		}
	})

	t.Run("a data root with a dot", func(t *testing.T) {
		_, _, semanage := switches(t, shared(t, "web", clean, write("images/web/image.yml",
			"address: registry.example.com/stead/web\nfedora: 44\ndata_root: /var/lib/app.data\nimports:\n  - base\nplugins:\n  ntfy: {topic: example}\npublic: true\n")))
		if got, want := semanage[len(semanage)-1], `/var/lib/app\.data(/.*)?`; got != want {
			t.Errorf("semanage labels %q, want %q", got, want)
		}
	})

	t.Run("an image without an update time", func(t *testing.T) {
		c := shared(t, "db", clean)
		enabled, _, semanage := switches(t, c)
		if want := []string{"greenboot-healthcheck.service", "stead-secrets.service"}; !slices.Equal(enabled, want) {
			t.Errorf("enabled %q, want %q", enabled, want)
		}
		if !c.reports(hostfiles.Unit{Name: "stead-update.timer", On: false, Reason: "no update time in image.yml"}) {
			t.Errorf("the report does not hold stead-update.timer off: %+v", c.units)
		}
		if got := semanage[len(semanage)-1]; got != "/var/lib/stead(/.*)?" {
			t.Errorf("semanage labels %q, want the default data root /var/lib/stead(/.*)?", got)
		}
	})

	t.Run("Data root gets its SELinux label", func(t *testing.T) {
		_, _, semanage := switches(t, shared(t, "web", clean))
		if want := []string{"fcontext", "-a", "-t", "container_file_t", "/var/lib/appdata(/.*)?"}; !slices.Equal(semanage, want) {
			t.Errorf("semanage %q, want %q", semanage, want)
		}
	})

	t.Run("a unit that cannot be enabled", func(t *testing.T) {
		c := shared(t, "web", clean)
		log, _, code := run(t, c.script(t, -3), false, map[string]string{"systemctl": "exit 1"})
		if code == 0 || len(log) != 1 {
			t.Errorf("exit %d after %q, want a failure at the first systemctl", code, log)
		}
	})
}

func TestPluginCheckOfAppService(t *testing.T) {
	c := shared(t, "web", clean, write("plugins/ntfy/plugin.yml", "app_settings: false\ncheck: [bell.service]\n"),
		write("plugins/ntfy/apps/bell.yml", "image: registry.example.com/bell:1\nmemory: 32M\n"))
	// As systemctl does: quadlet makes an app's service at boot, so the build has no unit file for it.
	missing := `case " $* " in *" bell.service "*) echo "Unit bell.service does not exist" >&2; exit 1;; esac`
	if log, out, code := run(t, c.script(t, -3), false, map[string]string{"systemctl": missing}); code != 0 {
		t.Errorf("exit %d after:\n%s\n%s", code, strings.Join(log, "\n"), out)
	}
}

func TestPluginBuild(t *testing.T) {
	r := loadRepo(t, "plugin")
	var asked []string
	levels, fails := render.Image(r, "edge", func(ref string) (string, error) {
		asked = append(asked, ref)
		return digest, nil
	})
	if len(fails) > 0 {
		t.Fatalf("render: %v", fails)
	}
	dir := t.TempDir()
	units, err := build.Shared(dir, r.Images["edge"], levels, clean)
	c := read(t, dir, units, err)

	t.Run("Plugin build stage comes before the final FROM", func(t *testing.T) {
		want := "FROM docker.io/library/nginx@" + digest + " AS proxy\nRUN nginx -V 2>/build-info\nFROM quay.io/fedora/fedora-bootc:44\n"
		if !strings.HasPrefix(c.file, want) {
			t.Errorf("the Containerfile starts:\n%.300s\nwant:\n%s", c.file, want)
		}
		if !slices.Contains(asked, "docker.io/library/nginx:1.27") {
			t.Errorf("pin was asked for %q, want docker.io/library/nginx:1.27 among them", asked)
		}
	})
	t.Run("Plugin packages join the package step", func(t *testing.T) {
		log, out, code := run(t, c.script(t, 0), false, map[string]string{"uname": "echo x86_64"})
		if code != 0 || len(log) == 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		dnf := strings.Fields(log[0])
		if !slices.Contains(dnf, "greenboot") || !slices.Contains(dnf, "nginx") || !slices.Contains(dnf, "nginx(abi)") {
			t.Errorf("the first command is %q, want one dnf install of greenboot, nginx and nginx(abi)", log[0])
		}
	})
	t.Run("the plugin's fragment copies from its stage after the plugin's files", func(t *testing.T) {
		lines := c.lines()
		files, fragment := slices.Index(lines, "ADD level-0.tar /"), slices.Index(lines, "COPY --from=proxy /build-info /usr/share/nginx/build-info")
		if files < 0 || fragment < files {
			t.Errorf("the fragment is not after the plugin's files:\n%s", c.file)
		}
	})
	t.Run("Host build runs the plugin's build checks", func(t *testing.T) {
		log, out, code := run(t, hostOf(t, r, "edge1").script(t, 0), true, nil)
		if code != 0 || !slices.Contains(log, "nginx -t -q") {
			t.Errorf("exit %d after %q, want nginx -t -q\n%s", code, log, out)
		}
	})
	t.Run("Failing build check fails the host build", func(t *testing.T) {
		_, out, code := run(t, hostOf(t, r, "edge1").script(t, 0), true, map[string]string{"nginx": "exit 1"})
		const want = "stead: plugin proxy: build check failed: nginx -t -q"
		if code == 0 || !slices.Contains(strings.Split(out, "\n"), want) {
			t.Errorf("exit %d, output:\n%s\nwant a failure and the line %q", code, out, want)
		}
	})
	t.Run("Build check of two commands whose first fails", func(t *testing.T) {
		r := loadRepo(t, "plugin", edited("plugins/proxy/plugin.yml", `"nginx -t -q"`, `"false; true"`))
		_, out, code := run(t, hostOf(t, r, "edge1").script(t, 0), true, nil)
		const want = "stead: plugin proxy: build check failed: false; true"
		if code == 0 || !slices.Contains(strings.Split(out, "\n"), want) {
			t.Errorf("exit %d, output:\n%s\nwant a failure and the line %q", code, out, want)
		}
	})
	t.Run("a plugin that does not ship adds no stage, package or build check", func(t *testing.T) {
		r := loadRepo(t, "plugin", edited(site, "proxy: {server_name: site.example.com}\n", ""))
		if c := sharedOf(t, r, "edge", clean); !strings.HasPrefix(c.file, "FROM quay.io/fedora/fedora-bootc:44\n") || strings.Contains(c.file, "nginx") {
			t.Errorf("the Containerfile names nginx:\n%s", c.file)
		}
		if h := hostOf(t, r, "edge1"); strings.Contains(h.file, "nginx") {
			t.Errorf("the host Containerfile names nginx:\n%s", h.file)
		}
	})
}

func TestSharedChecks(t *testing.T) {
	made := makes("y.service", "stead-network.service")
	// As systemd does: it warns of an unknown key and exits 0, and fails for a unit that needs a missing one.
	services := func(says string) map[string]string {
		return map[string]string{"quadlet": made, "systemd-analyze": `case "$*" in *" /usr/"*) ;; *) ` + says + ` ;; esac`}
	}
	withMask := []mutation{write(baseUnit+"hello.service", install), link(baseUnit+"boot.automount", "/dev/null")}
	tests := []struct {
		name  string
		muts  []mutation
		fakes map[string]string
		want  string
	}{
		{"every check passes", nil, map[string]string{"quadlet": made}, ""},
		{"Raw quadlet key that quadlet rejects", nil,
			map[string]string{"quadlet": made + `; echo "converting \"y.container\": unsupported key 'Bogus' in group 'Container'" >&2; exit 1`},
			`converting "y.container": unsupported key 'Bogus' in group 'Container'`},
		{"quadlet fails without a word", nil, map[string]string{"quadlet": made + "; exit 1"}, "stead: quadlet failed"},
		{"a quadlet warning", nil, map[string]string{"quadlet": made + `; echo "y.container: something odd" >&2`}, "y.container: something odd"},
		{"Misspelt Service key of an app", nil, services(`echo "/tmp/x/y.service:20: Unknown key 'Memroy' in section [Service], ignoring." >&2`),
			"/tmp/x/y.service:20: Unknown key 'Memroy' in section [Service], ignoring."},
		{"Misspelt section in a drop-in for an app's service", []mutation{write("images/web/rootfs/etc/systemd/system/y.service.d/50.conf", "[Servce]\n")},
			services(`echo "/etc/systemd/system/y.service.d/50.conf:1: Unknown section 'Servce'. Ignoring." >&2; exit 1`),
			"/etc/systemd/system/y.service.d/50.conf:1: Unknown section 'Servce'. Ignoring."},
		{"App that needs a unit missing from the image", nil,
			services(`echo "y.service: Failed to create y.service/start: Unit db.service not found." >&2; exit 1`), ""},
		{"Update time that systemd rejects", nil,
			map[string]string{"quadlet": made, "systemd-analyze": `echo "stead-update.timer:5: Failed to parse calendar specification, ignoring: nonsense" >&2`},
			"stead-update.timer:5: Failed to parse calendar specification, ignoring: nonsense"},
		{"systemd-analyze fails without a word", nil, map[string]string{"quadlet": made, "systemd-analyze": "exit 1"}, "stead: systemd-analyze verify failed"},
		{"Masked unit is not verified", withMask, map[string]string{"quadlet": made}, ""},
		{"a layer file under /var", []mutation{write("layers/base/rootfs/var/seed", "x\n")}, map[string]string{"quadlet": made},
			"stead: /var/seed is under /var, which bootc fills only when it installs a host"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := shared(t, "web", clean, tt.muts...)
			if all := scriptRe.FindAllString(c.file, -1); len(all) < 2 || !strings.Contains(strings.SplitN(all[len(all)-2], "\n", 2)[0], "--mount=type=tmpfs,target=/tmp --mount=type=tmpfs,target=/run") {
				t.Errorf("the checks do not run with a tmpfs on /tmp and /run:\n%s", c.file)
			}
			log, out, code := run(t, c.script(t, -2), true, tt.fakes)
			if (code != 0) != (tt.want != "") || tt.want != "" && !slices.Contains(strings.Split(out, "\n"), tt.want) {
				t.Errorf("exit %d, want a failure: %v, with the line %q\n%s", code, tt.want != "", tt.want, out)
			}
			if got, want := called(t, log, "quadlet"), []string{"-no-kmsg-log", "/services"}; !slices.Equal(got, want) {
				t.Errorf("quadlet %q, want %q", got, want)
			}
			if strings.Contains(tt.name, "quadlet") {
				return
			}
			if want := verifyServices + "stead-network.service /services/y.service"; !slices.Contains(log, want) {
				t.Errorf("the checks do not run %q:\n%s", want, strings.Join(log, "\n"))
			}
			if strings.HasPrefix(tt.name, "Misspelt") {
				return
			}
			want := []string{"verify"}
			for _, u := range []string{"greenboot-healthcheck.service", "greenboot-set-rollback-trigger.service", "hello.service", "podman.service",
				"stead-alert@x.service", "stead-secrets.service", "stead-update.service", "stead-update.timer"} {
				if u != "hello.service" || tt.name == "Masked unit is not verified" {
					want = append(want, unitDir+u)
				}
			}
			if got := called(t, log, "systemd-analyze"); !slices.Equal(got, want) {
				t.Errorf("systemd-analyze %q\nwant %q", got, want)
			}
		})
	}

	t.Run("Drop-in for a unit that a generator makes", func(t *testing.T) {
		const etc = "images/web/rootfs/etc/systemd/system/"
		c := shared(t, "web", clean,
			write(etc+"y.service.d/limits.conf", "[Service]\nLimitNOFILE=4096\n"),
			write(etc+"sshd.service.d/limits.conf", "[Service]\nLimitNOFILE=4096\n"))
		log, out, code := run(t, c.script(t, -2), true, map[string]string{
			"quadlet":   made,
			"systemctl": `case "$*" in "list-unit-files y.service") exit 1 ;; list-unit-files*) ;; *) exit 2 ;; esac`,
		})
		want := []string{"verify", "/etc/systemd/system/sshd.service"}
		for _, u := range []string{"greenboot-healthcheck.service", "greenboot-set-rollback-trigger.service", "podman.service",
			"stead-alert@x.service", "stead-secrets.service", "stead-update.service", "stead-update.timer"} {
			want = append(want, unitDir+u)
		}
		if got := called(t, log, "systemd-analyze"); code != 0 || !slices.Equal(got, want) {
			t.Errorf("exit %d, systemd-analyze %q\nwant a pass and %q\n%s", code, got, want, out)
		}
		if want := verifyServices + "stead-network.service /services/y.service"; !slices.Contains(log, want) {
			t.Errorf("the checks do not run %q:\n%s", want, strings.Join(log, "\n"))
		}
	})
}

func TestBootAutomount(t *testing.T) {
	const unit = "boot.automount"
	reported := func(c context) (out []hostfiles.Unit) {
		for _, u := range c.units {
			if u.Name == unit {
				out = append(out, u)
			}
		}
		return out
	}

	t.Run("On-demand /boot is masked in the shared image", func(t *testing.T) {
		c := shared(t, "web", clean)
		log, out, code := run(t, c.script(t, 0), false, map[string]string{"uname": "echo x86_64"})
		if want := []string{"-sf", "/dev/null", unitDir + unit}; code != 0 || !slices.Equal(called(t, log, "ln"), want) {
			t.Errorf("exit %d, want a pass that runs ln %q; the step ran:\n%s\n%s", code, want, strings.Join(log, "\n"), out)
		}
		if got := reported(c); got != nil {
			t.Errorf("the report holds %+v, want no line for %s", got, unit)
		}
	})

	t.Run("Layer with its own boot.automount", func(t *testing.T) {
		for _, tt := range []struct {
			name string
			mut  mutation
			want []hostfiles.Unit
		}{
			{"a mask", link(baseUnit+unit, "/dev/null"), []hostfiles.Unit{{Name: unit, Reason: "masked in layer base rootfs/"}}},
			{"a real unit", write(baseUnit+unit, "[Automount]\nWhere=/boot\n\n[Install]\nWantedBy=local-fs.target\n"),
				[]hostfiles.Unit{{Name: unit, On: true, Reason: "rootfs/ unit with [Install]"}}},
		} {
			c := shared(t, "web", clean, tt.mut)
			mask, level := strings.Index(c.file, unitDir+unit), strings.Index(c.file, "\nADD level-0.tar /\n")
			if mask < 0 || level < mask {
				t.Errorf("%s: the build does not mask %s before it adds layer base:\n%s", tt.name, unit, c.file)
			}
			if got := names(entries(t, filepath.Join(c.dir, "level-0.tar"))); !slices.Contains(got, unitDir[1:]+unit) {
				t.Errorf("%s: level-0.tar holds %q, want layer base's %s", tt.name, got, unit)
			}
			if got := reported(c); !slices.Equal(got, tt.want) {
				t.Errorf("%s: the report holds %+v, want %+v", tt.name, got, tt.want)
			}
		}
	})

	t.Run("Drop-in for a unit that the image masks", func(t *testing.T) {
		c := shared(t, "web", clean,
			write(baseUnit+unit+".d/50.conf", "[Automount]\nTimeoutIdleSec=0\n"),
			write(baseUnit+"sshd.service.d/limits.conf", "[Service]\nLimitNOFILE=4096\n"))
		log, out, code := run(t, c.script(t, -2), true, map[string]string{
			"systemctl": `case "$*" in list-unit-files*) ;; "is-enabled ` + unit + `") echo masked; exit 1 ;; is-enabled*) echo disabled; exit 1 ;; *) exit 2 ;; esac`,
		})
		got := called(t, log, "systemd-analyze")
		if code != 0 || slices.Contains(got, unitDir+unit) || !slices.Contains(got, unitDir+"sshd.service") {
			t.Errorf("exit %d, verified %q; want a pass with sshd.service and without %s\n%s", code, got, unit, out)
		}
	})
}

func TestSharedLint(t *testing.T) {
	c := shared(t, "web", clean)
	if after := c.file[strings.LastIndex(c.file, "\nEOF\n")+1:]; strings.Contains(after, "RUN") || strings.Contains(after, "ADD") {
		t.Errorf("a step that changes the image follows the last RUN script:\n%s", after)
	}
	tests := []struct {
		name  string
		fakes map[string]string
		fails bool
		want  []string
	}{
		{"Lint warning is printed", map[string]string{"bootc": "echo 'Lint warning: var-log: Found non-empty logfile'"}, false,
			[]string{"bootc container lint", "rpm -q podman greenboot bootc"}},
		{"Lint error fails the build", map[string]string{"bootc": "echo 'Failed lint: etc-usretc: Found /usr/etc'; exit 1"}, true,
			[]string{"bootc container lint"}},
		{"Missing package fails the build", map[string]string{"rpm": "echo 'package greenboot is not installed'; exit 1"}, true,
			[]string{"bootc container lint", "rpm -q podman greenboot bootc"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			log, out, code := run(t, c.script(t, -1), false, tt.fakes)
			if (code != 0) != tt.fails || !slices.Equal(log, tt.want) {
				t.Errorf("exit %d after %q, want a failure: %v, after %q", code, log, tt.fails, tt.want)
			}
			for _, body := range tt.fakes {
				if said := strings.Split(body, "'")[1]; !strings.Contains(out, said) {
					t.Errorf("the output does not hold %q:\n%s", said, out)
				}
			}
		})
	}
}

func TestLabels(t *testing.T) {
	const revision = "LABEL org.opencontainers.image.revision="
	t.Run("a clean tree", func(t *testing.T) {
		for name, c := range map[string]context{"shared": shared(t, "web", clean), "host": host(t, "web1")} {
			for _, want := range []string{
				revision + `"` + clean.Revision + `"`,
				`LABEL stead.cli.revision="` + clean.CLIRevision + `" stead.cli.modified="false"`,
			} {
				if !slices.Contains(c.lines(), want) {
					t.Errorf("the %s Containerfile has no line %s", name, want)
				}
			}
		}
	})
	t.Run("a tree that is not clean", func(t *testing.T) {
		c := shared(t, "web", build.Labels{CLIRevision: "abc123", CLIModified: true})
		if want := `LABEL stead.cli.revision="abc123" stead.cli.modified="true"`; !slices.Contains(c.lines(), want) {
			t.Errorf("the Containerfile has no line %s", want)
		}
		if strings.Contains(c.file, "image.revision") {
			t.Errorf("the Containerfile sets a revision label:\n%s", c.file)
		}
	})
}

func TestTars(t *testing.T) {
	t.Run("Folder below a host file keeps its mode", func(t *testing.T) {
		c := shared(t, "web", clean, link("layers/base/rootfs/etc/localtime", "../usr/share/zoneinfo/UTC"))
		h := host(t, "web1", write("hosts/web1/rootfs/usr/share/private/note", "x\n"))
		modes := map[string]int64{}
		for _, p := range []string{c.dir + "/hostfiles.tar", c.dir + "/level-0.tar", c.dir + "/level-1.tar", h.dir + "/host.tar"} {
			hs := entries(t, p)
			if len(hs) == 0 {
				t.Errorf("%s is empty", p)
			}
			for _, e := range hs {
				// A folder entry would reset the mode of a folder that is already in the image.
				if e.Typeflag != tar.TypeReg && e.Typeflag != tar.TypeSymlink {
					t.Errorf("%s: %s has type %q, want only files and symlinks", p, e.Name, e.Typeflag)
				}
				if e.Uid != 0 || e.Gid != 0 || e.Uname != "" || e.Gname != "" {
					t.Errorf("%s: %s is owned by %d:%d %q:%q, want 0:0 with no names", p, e.Name, e.Uid, e.Gid, e.Uname, e.Gname)
				}
				modes[e.Name] = e.Mode
				if e.Name == "etc/localtime" && (e.Typeflag != tar.TypeSymlink || e.Linkname != "../usr/share/zoneinfo/UTC") {
					t.Errorf("etc/localtime has type %q and target %q, want a symlink to ../usr/share/zoneinfo/UTC", e.Typeflag, e.Linkname)
				}
			}
		}
		for p, want := range map[string]int64{"usr/libexec/stead/update": 0o755, "usr/lib/systemd/system/stead-update.service": 0o644,
			"usr/share/private/note": 0o644, "etc/localtime": 0o777} {
			if got, ok := modes[p]; !ok || got != want {
				t.Errorf("%s has mode %o (in a tar: %v), want %o", p, got, ok, want)
			}
		}
	})
}

func TestHost(t *testing.T) {
	const db1 = "hosts/db1/rootfs/"
	t.Run("Host image adds only the host's files", func(t *testing.T) {
		c := host(t, "web1")
		if got, want := c.lines(), []string{"FROM " + baseID, "ADD host.tar /"}; len(got) < 2 || !slices.Equal(got[:2], want) {
			t.Errorf("the Containerfile starts with %q, want %q", got, want)
		}
		if n := strings.Count(c.file, "\nADD ") + strings.Count(c.file, "\nCOPY "); n != 1 {
			t.Errorf("%d steps add files, want 1:\n%s", n, c.file)
		}
		want := []string{"etc/hostname", "usr/share/stead/secrets/app.env.sops", "usr/share/stead/secrets/site.env.sops"}
		if got := names(entries(t, filepath.Join(c.dir, "host.tar"))); !slices.Equal(got, want) {
			t.Errorf("host.tar holds %q, want %q", got, want)
		}
		if n := len(scriptRe.FindAllString(c.file, -1)); n != 1 {
			t.Errorf("%d RUN scripts, want 1:\n%s", n, c.file)
		}
		if log, out, code := run(t, c.script(t, 0), true, nil); code != 0 || log != nil {
			t.Errorf("exit %d after %q, want a pass with no command of the image\n%s", code, log, out)
		}
	})

	t.Run("Host file under /var", func(t *testing.T) {
		c := host(t, "db1", write(db1+"var/seed", "x\n"))
		_, out, code := run(t, c.script(t, 0), true, nil)
		if want := "stead: /var/seed is under /var, which bootc fills only when it installs a host"; code == 0 || !slices.Contains(strings.Split(out, "\n"), want) {
			t.Errorf("exit %d, want a failure with the line %q\n%s", code, want, out)
		}
	})

	t.Run("Symlink that points into /var", func(t *testing.T) {
		c := host(t, "db1", link(db1+"etc/x", "/var/lib/x"))
		if _, out, code := run(t, c.script(t, 0), true, nil); code != 0 {
			t.Errorf("exit %d, want a pass\n%s", code, out)
		}
		hs := entries(t, filepath.Join(c.dir, "host.tar"))
		if i := slices.Index(names(hs), "etc/x"); i < 0 || hs[i].Linkname != "/var/lib/x" {
			t.Errorf("host.tar holds %q, want etc/x as a symlink to /var/lib/x", names(hs))
		}
	})

	units := []mutation{
		write(db1+"etc/systemd/system/hello.service", install),
		write(db1+"etc/containers/systemd/extra.container", "[Container]\nImage=registry.example.com/extra@"+digest+"\n"),
	}
	t.Run("a host with units of its own", func(t *testing.T) {
		c := host(t, "db1", units...)
		log, out, code := run(t, c.script(t, 0), true, map[string]string{"quadlet": makes("extra.service", "y.service")})
		want := []string{"systemctl enable hello.service", "quadlet -no-kmsg-log /services", verifyServices + "extra.service /services/y.service",
			"systemd-analyze verify /etc/systemd/system/hello.service"}
		if code != 0 || !slices.Equal(log, want) {
			t.Errorf("exit %d after %q, want a pass after %q\n%s", code, log, want, out)
		}
		if u := (hostfiles.Unit{Name: "hello.service", On: true, Reason: "rootfs/ unit with [Install]"}); !c.reports(u) {
			t.Errorf("the report has no %+v: %+v", u, c.units)
		}
	})

	t.Run("Host masks a unit", func(t *testing.T) {
		c := host(t, "db1",
			write(db1+"usr/lib/systemd/system/hello.service", install),
			link(db1+"etc/systemd/system/hello.service", "/dev/null"),
			link(db1+"etc/systemd/system/sshd.service", "/dev/null"))
		if log, out, code := run(t, c.script(t, 0), true, nil); code != 0 || log != nil {
			t.Errorf("exit %d after %q, want a pass that enables and verifies no unit\n%s", code, log, out)
		}
		want := []hostfiles.Unit{
			{Name: "hello.service", Reason: "masked in host rootfs/"},
			{Name: "sshd.service", Reason: "masked in host rootfs/"},
		}
		if !slices.Equal(c.units, want) {
			t.Errorf("the report is %+v, want %+v", c.units, want)
		}
	})

	t.Run("Host unit that systemd rejects", func(t *testing.T) {
		c := host(t, "db1", units...)
		const warning = "/etc/systemd/system/hello.service:5: Unknown key 'Bogus' in section [Service], ignoring."
		_, out, code := run(t, c.script(t, 0), true, map[string]string{"systemd-analyze": `case "$*" in *hello.service) echo "` + warning + `" >&2 ;; esac`})
		if code == 0 || !slices.Contains(strings.Split(out, "\n"), warning) {
			t.Errorf("exit %d, want a failure with the line %q\n%s", code, warning, out)
		}
	})

	t.Run("Unknown key in a host's own container", func(t *testing.T) {
		c := host(t, "db1", units...)
		const warning = "/services/extra.service:9: Unknown key 'Memroy' in section [Service], ignoring."
		_, out, code := run(t, c.script(t, 0), true, map[string]string{"quadlet": makes("extra.service"),
			"systemd-analyze": `case $2 in */extra.service) echo "$2:9: Unknown key 'Memroy' in section [Service], ignoring." >&2 ;; esac`})
		if code == 0 || !slices.Contains(strings.Split(out, "\n"), warning) {
			t.Errorf("exit %d, want a failure with the line %q\n%s", code, warning, out)
		}
	})

	t.Run("a host unit that quadlet rejects", func(t *testing.T) {
		c := host(t, "db1", units...)
		if _, out, code := run(t, c.script(t, 0), true, map[string]string{"quadlet": "echo bad >&2; exit 1"}); code == 0 {
			t.Errorf("exit 0, want a failure\n%s", out)
		}
	})
}

func TestHostDropIn(t *testing.T) {
	// The image has no unit file for y.service, because quadlet makes it at boot.
	fakes := map[string]string{"quadlet": makes("y.service"), "systemctl": `[ "$*" != "list-unit-files y.service" ]`,
		"systemd-analyze": `case $2 in */y.service) echo "/etc/systemd/system/y.service.d/50.conf:2: Unknown key 'MemoryMx' in section [Service], ignoring." >&2 ;; esac`}

	t.Run("Misspelt key in a host's drop-in for an app's service", func(t *testing.T) {
		for _, dir := range []string{"etc/systemd/system", "usr/lib/systemd/system"} {
			c := host(t, "web1", write("hosts/web1/rootfs/"+dir+"/y.service.d/50.conf", "[Service]\nMemoryMx=1G\n"))
			_, out, code := run(t, c.script(t, 0), true, fakes)
			if code == 0 || !strings.Contains(out, "Unknown key 'MemoryMx' in section [Service], ignoring.") {
				t.Errorf("%s: exit %d, want a failure with systemd's line\n%s", dir, code, out)
			}
		}
	})

	t.Run("a host with neither a drop-in nor quadlets", func(t *testing.T) {
		c := host(t, "web1", write("hosts/web1/rootfs/etc/systemd/system/hello.service", install))
		log, out, code := run(t, c.script(t, 0), true, fakes)
		if want := []string{"systemctl enable hello.service", "systemd-analyze verify /etc/systemd/system/hello.service"}; code != 0 || !slices.Equal(log, want) {
			t.Errorf("exit %d after %q, want a pass after %q\n%s", code, log, want, out)
		}
	})
}

func TestPin(t *testing.T) {
	skopeo := func(t *testing.T, body string) (log string) {
		bin := t.TempDir()
		log = filepath.Join(bin, "log")
		if err := os.WriteFile(filepath.Join(bin, "skopeo"), []byte("#!/bin/sh\necho \"$*\" >>"+log+"\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
		return log
	}

	t.Run("App image pinned to its digest", func(t *testing.T) {
		const found = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		log := skopeo(t, "echo "+found)
		levels, fails := render.Image(load(t, write(y, "image: registry.example.com/y:1\nmemory: 64M\n")), "web", build.Pin)
		if len(fails) > 0 {
			t.Fatalf("render: %v", fails)
		}
		unit := string(levels[len(levels)-1].Tree["usr/share/containers/systemd/y.container"].Data)
		if want := "Image=registry.example.com/y@" + found; !slices.Contains(strings.Split(unit, "\n"), want) {
			t.Errorf("y.container has no line %s:\n%s", want, unit)
		}
		calls, _ := os.ReadFile(log)
		if want := "inspect --no-tags --format {{.Digest}} docker://registry.example.com/y:1"; !slices.Contains(strings.Split(string(calls), "\n"), want) {
			t.Errorf("skopeo did not run with %q:\n%s", want, calls)
		}
	})

	inFile := "sha256:" + strings.Repeat("b", 64)

	t.Run("App image given with a digest", func(t *testing.T) {
		log := skopeo(t, "echo "+digest)
		levels, fails := render.Image(load(t, write(y, "image: registry.example.com/y:1@"+inFile+"\nmemory: 64M\n")), "web", build.Pin)
		if len(fails) > 0 {
			t.Fatalf("render: %v", fails)
		}
		unit := string(levels[len(levels)-1].Tree["usr/share/containers/systemd/y.container"].Data)
		if want := "Image=registry.example.com/y@" + inFile; !slices.Contains(strings.Split(unit, "\n"), want) {
			t.Errorf("y.container has no line %s:\n%s", want, unit)
		}
		calls, _ := os.ReadFile(log)
		if want := "inspect --no-tags --format {{.Digest}} docker://registry.example.com/y@" + inFile; !slices.Contains(strings.Split(string(calls), "\n"), want) {
			t.Errorf("skopeo did not run with %q:\n%s", want, calls)
		}
	})

	// The errors are those of skopeo 1.25.2, but for the 404 of an older one.
	const runUpdate, writeTag = "run stead update y", "write a tag or another digest in the app file"
	reading := "reading manifest " + inFile + " in registry.example.com/y: "
	fetching := "fetching manifest " + inFile + " in registry.example.com/y: "
	mirror := func(err string) string {
		return "[mirror.example.com/y@" + inFile + ": reading manifest " + inFile + " in mirror.example.com/y: " + err + "]"
	}
	primary := "): registry.example.com/y@" + inFile + ": "
	refused := fetching + `pinging container registry registry.example.com: Get "https://registry.example.com/v2/": dial tcp 192.0.2.1:443: connect: connection refused`
	for _, tt := range []struct{ name, ref, says, advice string }{
		{"Digest that the registry no longer has", "registry.example.com/y:1@", reading + "manifest unknown", runUpdate},
		{"Digest without a tag that the registry no longer has", "registry.example.com/y@", reading + "manifest unknown", writeTag},
		{"a registry that says not found in its own words", "registry.example.com/y:1@", reading + "unknown: artifact y@" + inFile + " not found", runUpdate},
		{"a registry that says only Not Found", "registry.example.com/y:1@", reading + "unknown: Not Found", runUpdate},
		{"a registry that answers 404 with no error code", "registry.example.com/y:1@", reading + `StatusCode: 404, "404 page not found\n"`, runUpdate},
		{"a 404 that an older skopeo cannot parse", "registry.example.com/y:1@", reading + `error parsing HTTP 404 response body: EOF: ""`, runUpdate},
		{"a mirror that is denied and a registry without the digest", "registry.example.com/y:1@", "(Mirrors also failed: " + mirror("denied: no access") + primary + reading + "manifest unknown", runUpdate},
		{"a registry without the repository", "registry.example.com/y:1@", reading + "name unknown: repository y not found", ""},
		{"a digest behind a failed login", "registry.example.com/y:1@", reading + "unauthorized: authentication required", ""},
		{"a digest that the user may not read", "registry.example.com/y:1@", reading + "denied: access to the resource is denied", ""},
		{"a registry that answers 503", "registry.example.com/y:1@", reading + "received unexpected HTTP status: 503 Service Unavailable", ""},
		{"a token endpoint that answers 404", "registry.example.com/y:1@", fetching + "Requesting bearer token: received unexpected HTTP status: 404 Not Found", ""},
		{"a registry whose API answers 404", "registry.example.com/y:1@", fetching + `pinging container registry registry.example.com: StatusCode: 404, "404 page not found\n"`, ""},
		{"a registry name that does not resolve", "registry.example.com/y:1@", fetching + `pinging container registry registry.example.com: Get "https://registry.example.com/v2/": dial tcp: lookup registry.example.com: no such host`, ""},
		{"a digest in a registry that is down", "registry.example.com/y:1@", refused, ""},
		{"a mirror without the digest and a registry that is down", "registry.example.com/y:1@", "(Mirrors also failed: " + mirror("manifest unknown") + primary + refused, ""},
		{"a mirror without the digest and a registry that denies access", "registry.example.com/y:1@", "(Mirrors also failed: " + mirror("manifest unknown") + primary + reading + "denied: no access", ""},
		// skopeo puts each mirror on its own line, so the last line has no "Mirrors also failed".
		{"two mirrors without the digest and a registry that is down", "registry.example.com/y:1@", "(Mirrors also failed: " + mirror("manifest unknown") + "\n" + mirror("manifest unknown") + primary + refused, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			says := `Error: parsing image name "docker://registry.example.com/y@` + inFile + `": ` + tt.says
			skopeo(t, "case $* in *@"+inFile+") printf '%s\\n' '"+says+"' >&2; exit 1 ;; esac\necho "+digest)
			r := load(t, write(y, "image: "+tt.ref+inFile+"\nmemory: 64M\n"))
			_, fails := render.Image(r, "web", build.Pin)
			last := says[strings.LastIndex(says, "\n")+1:]
			if len(fails) != 1 || fails[0].Path != filepath.Join(r.Images["web"].Dir, "apps/y.yml") || !strings.Contains(fails[0].Msg, last) {
				t.Fatalf("failures %v, want one at apps/y.yml that holds %s", fails, last)
			}
			for _, a := range []string{runUpdate, writeTag} {
				if got := strings.Contains(fails[0].Msg, a); got != (a == tt.advice) {
					t.Errorf("the advice to %s is there: %v, want %v, in %s", a, got, !got, fails[0].Msg)
				}
			}
		})
	}

	t.Run("skopeo cannot reach the image", func(t *testing.T) {
		skopeo(t, `echo "time=now level=fatal msg=reading" >&2; echo "manifest unknown" >&2; exit 1`)
		got, err := build.Pin("registry.example.com/y:1")
		if err == nil {
			t.Fatalf("got %q and no error", got)
		}
		if msg := err.Error(); !strings.Contains(msg, "registry.example.com/y:1") || !strings.HasSuffix(msg, "manifest unknown") || strings.Contains(msg, "level=fatal") {
			t.Errorf("error %q, want one that names registry.example.com/y:1 and ends in skopeo's last line", msg)
		}
	})
}
