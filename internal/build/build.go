package build

import (
	"archive/tar"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/xeome/stead/internal/hostfiles"
	"github.com/xeome/stead/internal/render"
	"github.com/xeome/stead/internal/repo"
)

type Labels struct {
	Revision    string // empty when the build is not from a clean git tree
	CLIRevision string
	CLIModified bool
}

func (l Labels) lines() string {
	var revision string
	if l.Revision != "" {
		revision = fmt.Sprintf("LABEL org.opencontainers.image.revision=%q\n", l.Revision)
	}
	return revision + fmt.Sprintf("LABEL stead.cli.revision=%q stead.cli.modified=\"%t\"\n", l.CLIRevision, l.CLIModified)
}

// Fedora does not package sops. The checksums are from the release's
// checksums file. greenboot-default-health-checks stays out: its DNS check and
// its wait for the network can fail a boot that is healthy.
var packages = []string{
	"dnf -y --setopt=install_weak_deps=False install greenboot policycoreutils-python-utils",
	"case $(uname -m) in",
	"x86_64) arch=amd64 sum=e5bec3346a873ae91d871550f3e698c1aad962aff462a080e40f25fde17fef6b ;;",
	"aarch64) arch=arm64 sum=53b0abacd38ef1b12a66d6c100956691b9cefce018d91f81e73ddf7438b94d77 ;;",
	`*) echo "stead: sops has no release for $(uname -m)" >&2; exit 1 ;;`,
	"esac",
	`curl -fsSLo /usr/bin/sops "https://github.com/getsops/sops/releases/download/v3.13.3/sops-v3.13.3.linux.$arch"`,
	`echo "$sum  /usr/bin/sops" | sha256sum -c -`,
	"chmod 755 /usr/bin/sops",
	"dnf clean all",
	// /var and /run stay empty in a bootc image.
	"rm -rf /var/cache/* /var/lib/dnf /var/log/dnf5.log /run/dnf",
	// systemd-gpt-auto-generator can make this unit, which unmounts /boot after
	// 120 s without use. That kills a boot check that still runs, because
	// greenboot-healthcheck.service needs /boot, and then nothing rolls back.
	"ln -sf /dev/null /usr/lib/systemd/system/boot.automount",
}

const tmpfs = "--mount=type=tmpfs,target=/tmp --mount=type=tmpfs,target=/run "

// quadlet exits 0 on a warning, so any output fails.
// Of what systemd says about the services, only a key or section that it ignores fails: an app may
// need a unit that only a host's rootfs/ brings. verify does not find generated units by name.
var quadletCheck = []string{
	"services=$(mktemp -d)",
	`if ! out=$(/usr/libexec/podman/quadlet -no-kmsg-log "$services" 2>&1) || [ -n "$out" ]; then`,
	`	printf '%s\n' "$out" >&2; echo 'stead: quadlet failed' >&2; exit 1`,
	"fi",
	`if systemd-analyze verify "$services"/*.service 2>&1 | grep -e 'Unknown key' -e 'Unknown section' >&2; then`,
	"	echo 'stead: systemd ignores these lines of an app, of a drop-in for it or of a unit that it names' >&2; exit 1",
	"fi",
}

const shipped = "rootfs/ unit with [Install]"

var (
	unitDirs    = []string{"usr/lib/systemd/system", "etc/systemd/system"}
	quadletDirs = []string{"usr/share/containers/systemd/", "etc/containers/systemd/"}
	plain       = regexp.MustCompile(`^[A-Za-z0-9@%+=:,./_-]+$`)
)

func run(mounts string, lines ...string) string {
	return "RUN " + mounts + "<<'EOF'\nset -eu\n" + strings.Join(lines, "\n") + "\nEOF\n"
}

func words(args []string) string {
	out := make([]string, len(args))
	for i, a := range args {
		out[i] = a
		if !plain.MatchString(a) {
			out[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		}
	}
	return strings.Join(out, " ")
}

func regular(t render.Tree) []string {
	var out []string
	for _, p := range slices.Sorted(maps.Keys(t)) {
		if t[p].Link == "" {
			out = append(out, p)
		}
	}
	return out
}

// It refuses a template that names no instance, which is for an instance that
// something else enables.
func installs(t render.Tree) []string {
	var out []string
	for _, p := range regular(t) {
		if !slices.Contains(unitDirs, path.Dir(p)) {
			continue
		}
		var install, instance bool
		for _, l := range strings.Split(string(t[p].Data), "\n") {
			l = strings.TrimSpace(l)
			install = install || l == "[Install]"
			instance = instance || strings.HasPrefix(l, "DefaultInstance")
		}
		if install && (instance || !strings.Contains(path.Base(p), "@.")) {
			out = append(out, path.Base(p))
		}
	}
	return out
}

func generated(t render.Tree, unit string) bool {
	sources := []string{strings.TrimSuffix(unit, ".service") + ".container"}
	if pod, ok := strings.CutSuffix(unit, "-pod.service"); ok {
		sources = append(sources, pod+".pod")
	}
	for _, d := range quadletDirs {
		for _, s := range sources {
			if _, ok := t[d+s]; ok {
				return true
			}
		}
	}
	return false
}

// A unit in /etc wins over a mask in /usr/lib.
func masks(t render.Tree) map[string]string {
	out := map[string]string{}
	for p, e := range t {
		name := path.Base(p)
		_, etc := t[unitDirs[1]+"/"+name]
		if e.Link == "/dev/null" && (path.Dir(p) == unitDirs[1] || path.Dir(p) == unitDirs[0] && !etc) {
			out[name] = p
		}
	}
	return out
}

func switched(report []hostfiles.Unit, masked map[string]string, level func(mask string) string) (out []hostfiles.Unit, enable []string) {
	for _, u := range report {
		if _, ok := masked[u.Name]; ok {
			continue
		}
		out = append(out, u)
		if u.On {
			enable = append(enable, u.Name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(masked)) {
		out = append(out, hostfiles.Unit{Name: name, Reason: "masked in " + level(masked[name]) + " rootfs/"})
	}
	return out, enable
}

// systemd-analyze exits 0 on a warning such as an unknown key, so
// any output fails. A drop-in target with no unit file in the image is left
// out, because verify does not find a unit that a generator makes at boot;
// quadletCheck covers a service made by quadlet, in a host build only when the
// host's rootfs/ holds quadlets or a drop-in for a service. A masked unit is
// left out, because verify fails on it.
// is-enabled exits 1 for a disabled unit too, so only what it prints tells a mask.
// ponytail: a drop-in for a unit type (service.d) or a name prefix (foo-.service.d) is not verified.
func verifyCheck(files []string, masked map[string]string) []string {
	units := map[string]string{}
	for _, p := range files {
		dir := path.Dir(p)
		dropIn := strings.HasSuffix(dir, ".d")
		if dropIn {
			p = strings.TrimSuffix(dir, ".d")
		}
		if _, ok := masked[path.Base(p)]; ok || !slices.Contains(unitDirs, path.Dir(p)) || !strings.Contains(path.Base(p), ".") {
			continue
		}
		u := "/" + strings.Replace(p, "@.", "@x.", 1)
		if !dropIn {
			units[u] = ""
		} else if _, ok := units[u]; !ok {
			units[u] = path.Base(p)
		}
	}
	if len(units) == 0 {
		return nil
	}
	out := []string{"set --"}
	for _, u := range slices.Sorted(maps.Keys(units)) {
		add := `set -- "$@" ` + words([]string{u})
		if name := units[u]; name != "" {
			name = words([]string{name})
			add = "if systemctl list-unit-files " + name + ` >/dev/null 2>&1 && [ "$(systemctl is-enabled ` + name + ` 2>/dev/null)" != masked ]; then ` + add + "; fi"
		}
		out = append(out, add)
	}
	return append(out, `if [ $# -gt 0 ] && { ! out=$(systemd-analyze verify "$@" 2>&1) || [ -n "$out" ]; }; then`,
		`	printf '%s\n' "$out" >&2; echo 'stead: systemd-analyze verify failed' >&2; exit 1`,
		"fi")
}

// varCheck resolves only the folder of each path, so a symlink that points
// into /var passes and a file below a symlink into /var, such as /root, fails.
func varCheck(paths []string) []string {
	out := []string{
		"while IFS= read -r p; do",
		`	case $(readlink -f "$(dirname "$p")")/ in`,
		`	/var/*) echo "stead: $p is under /var, which bootc fills only when it installs a host" >&2; exit 1 ;;`,
		"	esac",
		"done <<'PATHS'",
	}
	for _, p := range paths {
		out = append(out, "/"+p)
	}
	return append(out, "PATHS")
}

// Its own temp folders, and those of Host, are beside dir, so a caller that
// removes the parent of dir after a signal removes them too.
func Shared(dir string, img *repo.Image, levels []render.Level, l Labels) ([]hostfiles.Unit, error) {
	registry, _ := repo.Registry(img.Address)
	s := hostfiles.Settings{Update: img.Update, Registry: registry}
	for _, a := range img.Apps {
		for _, c := range a.Containers {
			for _, e := range c.Secrets {
				if file, key, _, ok := repo.FileSecret(e); ok {
					s.SecretFiles = append(s.SecretFiles, file+" "+key)
				}
			}
		}
	}
	slices.Sort(s.SecretFiles)
	s.SecretFiles = slices.Compact(s.SecretFiles)
	scratch, err := os.MkdirTemp(filepath.Dir(dir), "hostfiles")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(scratch)
	report, disable, err := hostfiles.Write(scratch, s)
	if err != nil {
		return nil, err
	}
	if err := tarDir(scratch, filepath.Join(dir, "hostfiles.tar")); err != nil {
		return nil, err
	}
	report = append(report, hostfiles.Unit{Name: "greenboot-healthcheck.service", On: true, Reason: "runs the boot checks"})

	var b strings.Builder
	// One dnf step, so that its one cleanup covers the packages of the plugins too.
	pkgs := slices.Clone(packages)
	for _, p := range img.Plugins {
		if p.On && len(p.Packages) > 0 {
			pkgs[0] += " " + words(p.Packages)
		}
	}
	for _, lv := range levels {
		b.WriteString(lv.Build)
	}
	fmt.Fprintf(&b, "FROM quay.io/fedora/fedora-bootc:%d\n", img.Fedora)
	b.WriteString(run("", pkgs...))
	b.WriteString("ADD hostfiles.tar /\n")
	merged, from := render.Tree{}, map[string]string{}
	for i, lv := range levels {
		t := lv.Tree
		if len(t) > 0 {
			name := fmt.Sprintf("level-%d.tar", i)
			if err := archive(t, filepath.Join(dir, name)); err != nil {
				return nil, err
			}
			b.WriteString("ADD " + name + " /\n")
		}
		if lv.Fragment != "" {
			b.WriteString(strings.TrimRight(lv.Fragment, "\n") + "\n")
		}
		for p, e := range t {
			merged[p], from[p] = e, lv.Name
		}
	}
	for _, u := range installs(merged) {
		report = append(report, hostfiles.Unit{Name: u, On: true, Reason: shipped})
	}
	// A plugin's unit may come from a package, outside the levels.
	for _, p := range img.Plugins {
		for _, u := range p.Check {
			if p.On && !generated(merged, u) && !slices.ContainsFunc(report, func(r hostfiles.Unit) bool { return r.Name == u }) {
				report = append(report, hostfiles.Unit{Name: u, On: true, Reason: "plugin " + p.Name + " checks it at boot"})
			}
		}
	}
	masked := masks(merged)
	report, enable := switched(append(report, disable...), masked, func(mask string) string { return from[mask] })
	var switches []string
	if len(enable) > 0 {
		switches = append(switches, "systemctl enable "+words(enable))
	}
	for _, u := range disable {
		if _, ok := masked[u.Name]; !ok {
			switches = append(switches, "systemctl disable "+words([]string{u.Name}))
		}
	}
	// A data volume is mounted with idmap and no relabel, so the folder needs the label itself.
	b.WriteString(run("", append(switches,
		"semanage fcontext -a -t container_file_t "+words([]string{regexp.QuoteMeta(img.DataRoot) + "(/.*)?"}))...))
	b.WriteString(run(tmpfs, slices.Concat(quadletCheck, verifyCheck(append(hostfiles.Paths(s), regular(merged)...), masked),
		varCheck(slices.Sorted(maps.Keys(merged))))...))
	// Without the tmpfs, so that lint sees what the image holds in /run and /tmp.
	b.WriteString(run("", "bootc container lint", "rpm -q podman greenboot bootc"))
	b.WriteString(l.lines())
	return report, os.WriteFile(filepath.Join(dir, "Containerfile"), []byte(b.String()), 0o644)
}

// base is the image ID of the shared image.
func Host(dir, base string, img *repo.Image, tree render.Tree, l Labels) ([]hostfiles.Unit, error) {
	if err := archive(tree, filepath.Join(dir, "host.tar")); err != nil {
		return nil, err
	}
	paths := slices.Sorted(maps.Keys(tree))
	checks := varCheck(paths)
	var report []hostfiles.Unit
	for _, u := range installs(tree) {
		report = append(report, hostfiles.Unit{Name: u, On: true, Reason: shipped})
	}
	masked := masks(tree)
	report, enable := switched(report, masked, func(string) string { return "host" })
	if len(enable) > 0 {
		checks = append(checks, "systemctl enable "+words(enable))
	}
	if slices.ContainsFunc(paths, func(p string) bool {
		dropIn := slices.Contains(unitDirs, path.Dir(path.Dir(p))) && strings.HasSuffix(path.Dir(p), ".service.d")
		return dropIn || strings.HasPrefix(p, quadletDirs[0]) || strings.HasPrefix(p, quadletDirs[1])
	}) {
		checks = append(checks, quadletCheck...)
	}
	checks = append(checks, verifyCheck(regular(tree), masked)...)
	for _, p := range img.Plugins {
		if !p.On {
			continue
		}
		for _, check := range p.BuildChecks {
			failed := words([]string{"stead: plugin " + p.Name + ": build check failed: " + check})
			checks = append(checks, "if ! sh -euc "+words([]string{check})+"; then", "\techo "+failed+" >&2; exit 1", "fi")
		}
	}
	text := "FROM " + base + "\nADD host.tar /\n" + run(tmpfs, checks...) + l.lines()
	return report, os.WriteFile(filepath.Join(dir, "Containerfile"), []byte(text), 0o644)
}

func archive(t render.Tree, dst string) error {
	scratch, err := os.MkdirTemp(filepath.Dir(filepath.Dir(dst)), "tree")
	if err != nil {
		return err
	}
	defer os.RemoveAll(scratch)
	if err := render.Write(t, scratch); err != nil {
		return err
	}
	return tarDir(scratch, dst)
}

// It writes no folder entry: one would reset the mode and owner of a
// folder that the image already holds, and a folder that is new gets 0755 and
// root. Every entry has the same time, so the same files give the same tar,
// and podman reuses the layers after it.
func tarDir(src, dst string) error {
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	w := tar.NewWriter(f)
	err = filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		info, err := d.Info()
		if err != nil {
			return err
		}
		h := &tar.Header{Name: filepath.ToSlash(rel), Typeflag: tar.TypeReg, Mode: int64(info.Mode().Perm())}
		var data []byte
		if d.Type()&fs.ModeSymlink != 0 {
			h.Typeflag, h.Mode = tar.TypeSymlink, 0o777
			h.Linkname, err = os.Readlink(p)
		} else {
			data, err = os.ReadFile(p)
			h.Size = int64(len(data))
		}
		if err != nil {
			return err
		}
		if err := w.WriteHeader(h); err != nil {
			return err
		}
		_, err = w.Write(data)
		return err
	})
	return errors.Join(err, w.Close(), f.Close())
}

func Pin(ref string) (string, error) { return PinWith(exec.Command, ref) }

func PinWith(command func(name string, args ...string) *exec.Cmd, ref string) (string, error) {
	out, err := command("skopeo", "inspect", "--no-tags", "--format", "{{.Digest}}", "docker://"+ref).Output()
	if err == nil {
		return strings.TrimSpace(string(out)), nil
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if lines := strings.Split(strings.TrimSpace(string(ee.Stderr)), "\n"); lines[len(lines)-1] != "" {
			return "", fmt.Errorf("skopeo inspect docker://%s: %s", ref, lines[len(lines)-1])
		}
	}
	return "", fmt.Errorf("skopeo inspect docker://%s: %w", ref, err)
}
