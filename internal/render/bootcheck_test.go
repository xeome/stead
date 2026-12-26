package render_test

import (
	"bytes"
	"cmp"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/xeome/stead/internal/render"
)

const (
	required = "usr/lib/greenboot/check/required.d/50-stead-apps.sh"
	wanted   = "usr/lib/greenboot/check/wanted.d/50-stead-apps.sh"
	dropIn   = "usr/lib/systemd/system/greenboot-healthcheck.service.d/50-stead-apps.conf"
)

type fake struct {
	inactive  string
	restarted string
	code      string
	curlTakes int
	settled   string
	noHelper  bool
	alertFail bool
}

type result struct {
	exit      int
	stderr    string
	slept     int
	clock     int
	urls      []string
	alertArgs string
	alertIn   string
}

// The fake clock starts at 0 and moves only when sleep or curl takes time.
func bootCheck(t *testing.T, tree render.Tree, p string, f fake) result {
	t.Helper()
	out, bin := t.TempDir(), t.TempDir()
	const alert = "/usr/libexec/stead/alert"
	e := tree[p]
	if n := bytes.Count(e.Data, []byte(alert+" ")); p == wanted && n != 1 {
		t.Fatalf("%s calls %s %d times, want once:\n%s", p, alert, n, e.Data)
	}
	e.Data = bytes.ReplaceAll(e.Data, []byte(alert+" "), []byte(filepath.Join(bin, "alert")+" "))
	e.Data = bytes.ReplaceAll(e.Data, []byte("/usr/libexec/stead/settled"), []byte(filepath.Join(bin, "settled")))
	tree[p] = e
	if err := render.Write(tree, out); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"systemctl": `case "$1" in
is-active) if [ "$2" = "$FAKE_INACTIVE" ]; then echo inactive; else echo active; fi ;;
show) if [ "$5" = "$FAKE_RESTARTED" ] && [ -e "$FAKE_DIR/slept" ]; then echo 1; else echo 0; fi ;;
esac`,
		"sleep": `echo "$1" >> "$FAKE_DIR/slept"; echo "$1" >> "$FAKE_DIR/clock"`,
		"date":  `cat "$FAKE_DIR/clock" 2>/dev/null | awk '{s += $1} END {print s + 0}'`,
		"curl": `m=0; prev=; k=
for url; do [ "$prev" = -m ] && m=$url; [ "$url" = -k ] && k=1; prev=$url; done
[ -n "$k" ] || { printf 000; exit 60; }
t=$FAKE_CURL_TAKES; [ "$t" -gt "$m" ] && t=$m
echo "$t" >> "$FAKE_DIR/clock"; printf '%s\n' "$url" >> "$FAKE_DIR/urls"; printf %s "$FAKE_CODE"`,
		"alert":   `printf '%s\n' "$*" >> "$FAKE_DIR/alert-args"; cat >> "$FAKE_DIR/alert-in"; exit "$FAKE_ALERT_EXIT"`,
		"settled": cmp.Or(f.settled, "exit 1"),
	} {
		if name == "settled" && f.noHelper {
			continue
		}
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(filepath.Join(out, p))
	cmd.Env = []string{"PATH=" + bin + ":" + os.Getenv("PATH"), "FAKE_DIR=" + bin,
		"FAKE_INACTIVE=" + f.inactive, "FAKE_RESTARTED=" + f.restarted, "FAKE_CODE=" + f.code,
		"FAKE_CURL_TAKES=" + strconv.Itoa(f.curlTakes), "FAKE_ALERT_EXIT=0"}
	if f.alertFail {
		cmd.Env = append(cmd.Env, "FAKE_ALERT_EXIT=1")
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	var r result
	var ee *exec.ExitError
	if err := cmd.Run(); errors.As(err, &ee) {
		r.exit = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	r.stderr = stderr.String()
	read := func(name string) string {
		b, _ := os.ReadFile(filepath.Join(bin, name))
		return strings.TrimSuffix(string(b), "\n")
	}
	for _, s := range strings.Fields(read("slept")) {
		n, _ := strconv.Atoi(s)
		r.slept += n
	}
	for _, s := range strings.Fields(read("clock")) {
		n, _ := strconv.Atoi(s)
		r.clock += n
	}
	if u := read("urls"); u != "" {
		r.urls = strings.Split(u, "\n")
	}
	r.alertArgs, r.alertIn = read("alert-args"), read("alert-in")
	return r
}

func TestBootCheck(t *testing.T) {
	const health = "http://127.0.0.1:8080/health"
	t.Run("Boot check passes when every unit is active and healthy", func(t *testing.T) {
		r := bootCheck(t, image(t, "db"), required, fake{code: "200"})
		if r.exit != 0 || r.slept != 60 || !slices.Equal(r.urls, []string{health}) {
			t.Errorf("exit %d after %d s of sleep, URLs %q, stderr %q; want exit 0 after 60 s and one request for %s", r.exit, r.slept, r.urls, r.stderr, health)
		}
	})
	t.Run("Required boot check fails on a restarted unit", func(t *testing.T) {
		r := bootCheck(t, image(t, "db"), required, fake{restarted: "forum-db.service", code: "200"})
		if r.exit != 1 || !strings.Contains(r.stderr, "forum-db.service") || strings.Contains(r.stderr, "forum-app.service") {
			t.Errorf("exit %d, stderr %q; want exit 1 and only forum-db.service named", r.exit, r.stderr)
		}
	})
	t.Run("Required boot check fails on an inactive unit", func(t *testing.T) {
		r := bootCheck(t, image(t, "db"), required, fake{inactive: "forum-pod.service", code: "200"})
		if r.exit != 1 || !strings.Contains(r.stderr, "forum-pod.service") {
			t.Errorf("exit %d, stderr %q; want exit 1 and forum-pod.service named", r.exit, r.stderr)
		}
	})
	t.Run("Required boot check fails on an unhealthy URL", func(t *testing.T) {
		// Each request hangs for 5 s: a count of sleeps alone would run past 180 s.
		r := bootCheck(t, image(t, "db"), required, fake{code: "503", curlTakes: 5})
		if r.exit != 1 || !strings.Contains(r.stderr, health) || r.clock < 175 || r.clock > 180 {
			t.Errorf("exit %d at %d s on the clock, stderr %q; want exit 1 between 175 and 180 s and %s named", r.exit, r.clock, r.stderr, health)
		}
	})
	t.Run("A redirect is not healthy", func(t *testing.T) {
		if r := bootCheck(t, image(t, "db"), required, fake{code: "301"}); r.exit != 1 {
			t.Errorf("exit %d, want 1", r.exit)
		}
	})
	t.Run("Wanted boot check calls the alert runner", func(t *testing.T) {
		r := bootCheck(t, image(t, "web"), wanted, fake{inactive: "site.service", code: "200"})
		if !strings.HasPrefix(r.alertArgs, "warning ") || !strings.Contains(r.alertIn, "site.service") {
			t.Errorf("alert got arguments %q and stdin %q; want warning with a title, and site.service on stdin", r.alertArgs, r.alertIn)
		}
	})
	t.Run("Wanted boot check stays quiet when the app is healthy", func(t *testing.T) {
		r := bootCheck(t, image(t, "web"), wanted, fake{code: "204"})
		if r.exit != 0 || r.alertArgs != "" {
			t.Errorf("exit %d, alert arguments %q; want exit 0 and no alert", r.exit, r.alertArgs)
		}
	})
	t.Run("Autostart and rollback default to true", func(t *testing.T) {
		tree := image(t, "web")
		if !slices.Contains(lines(text(t, tree, units+"y.container")), "WantedBy=multi-user.target") {
			t.Errorf("y.container does not start at boot:\n%s", text(t, tree, units+"y.container"))
		}
		r := bootCheck(t, tree, required, fake{inactive: "y.service"})
		if r.exit != 1 || !strings.Contains(r.stderr, "y.service") {
			t.Errorf("exit %d, stderr %q; want the required check to fail on y.service", r.exit, r.stderr)
		}
	})
	t.Run("App with rollback: false is not in the required check", func(t *testing.T) {
		if r := bootCheck(t, image(t, "web"), required, fake{inactive: "site.service", code: "503"}); r.exit != 0 {
			t.Errorf("exit %d, stderr %q; want 0", r.exit, r.stderr)
		}
	})
	t.Run("App without autostart is not checked", func(t *testing.T) {
		tree := image(t, "web", replace(y, "memory: 64M\n", "memory: 64M\nautostart: false\n"))
		if r := bootCheck(t, tree, required, fake{inactive: "y.service"}); r.exit != 0 {
			t.Errorf("exit %d, stderr %q; want 0", r.exit, r.stderr)
		}
	})
	t.Run("No wanted check when every app rolls back", func(t *testing.T) {
		tree := image(t, "db")
		if _, ok := tree[wanted]; ok {
			t.Errorf("image db has %s", wanted)
		}
		for _, p := range []string{required, dropIn} {
			if _, ok := tree[p]; !ok {
				t.Errorf("image db has no %s", p)
			}
		}
	})
	t.Run("No required check when no app rolls back", func(t *testing.T) {
		tree := image(t, "db", replace(forum, "rollback: true", "rollback: false"))
		if _, ok := tree[required]; ok {
			t.Errorf("image db has %s", required)
		}
		for _, p := range []string{wanted, dropIn} {
			if _, ok := tree[p]; !ok {
				t.Errorf("image db has no %s", p)
			}
		}
	})
	t.Run("No drop-in when no app starts at boot", func(t *testing.T) {
		tree := image(t, "db", replace(forum, "autostart: true", "autostart: false"))
		for _, p := range []string{required, wanted, dropIn} {
			if _, ok := tree[p]; ok {
				t.Errorf("image db has %s", p)
			}
		}
	})
	t.Run("Health URL with a certificate that curl does not trust", func(t *testing.T) {
		const url = "https://127.0.0.1:8080/health"
		tree := image(t, "web", replace(site, "health: http://127.0.0.1:8080/health", "health: "+url))
		for _, l := range lines(text(t, tree, wanted)) {
			if strings.Contains(l, "$(curl ") && !slices.Contains(strings.Fields(l), "-k") {
				t.Errorf("the curl line has no -k: %s", l)
			}
		}
		if r := bootCheck(t, tree, wanted, fake{code: "200"}); r.exit != 0 || !slices.Equal(r.urls, []string{url}) {
			t.Errorf("exit %d, curl got %q; want exit 0 and one request for %s", r.exit, r.urls, url)
		}
	})
	// App site of the plugin repo sets the key of the probe plugin proxy, and no health.
	probed := func(t *testing.T, muts ...mutation) render.Tree {
		return imageOf(t, loadRepo(t, "plugin", muts...), "edge")
	}
	const (
		port     = "http://127.0.0.1:8080/"
		edgeSite = "images/edge/apps/site.yml"
	)
	t.Run("Probed app answering 404 passes", func(t *testing.T) {
		if r := bootCheck(t, probed(t), required, fake{code: "404"}); r.exit != 0 || !slices.Equal(r.urls, []string{port}) {
			t.Errorf("exit %d, curl got %q, stderr %q; want exit 0 and one request for %s", r.exit, r.urls, r.stderr, port)
		}
	})
	t.Run("Probed app answering 503 fails", func(t *testing.T) {
		if r := bootCheck(t, probed(t), required, fake{code: "503"}); r.exit != 1 || !strings.Contains(r.stderr, port) {
			t.Errorf("exit %d, stderr %q; want exit 1 and %s named", r.exit, r.stderr, port)
		}
	})
	t.Run("Probed app that does not answer fails", func(t *testing.T) {
		if r := bootCheck(t, probed(t), required, fake{code: "000"}); r.exit != 1 {
			t.Errorf("exit %d, want 1", r.exit)
		}
	})
	t.Run("App with health is not probed on its host_port", func(t *testing.T) {
		tree := probed(t, appended(edgeSite, "health: "+health+"\n"))
		if r := bootCheck(t, tree, required, fake{code: "200"}); r.exit != 0 || !slices.Equal(r.urls, []string{health}) {
			t.Errorf("exit %d, curl got %q; want exit 0 and one request for %s", r.exit, r.urls, health)
		}
	})
	t.Run("a pod with a member health is not probed on its host_port", func(t *testing.T) {
		tree := probed(t, write("images/edge/apps/forum.yml", "host_port: 8081\nport: 3000\nproxy: {server_name: forum.example.com}\ncontainers:\n"+
			"  - {image: registry.example.com/forum:2, name: app, memory: 64M}\n"+
			"  - {image: registry.example.com/db:1, name: db, memory: 64M, health: \"http://127.0.0.1:8081/health\"}\n"))
		r := bootCheck(t, tree, required, fake{code: "200"})
		slices.Sort(r.urls) // the script polls each URL in its own shell, in no order
		if want := []string{port, "http://127.0.0.1:8081/health"}; r.exit != 0 || !slices.Equal(r.urls, want) {
			t.Errorf("exit %d, curl got %q; want exit 0 and only %q: the member's health URL and the probe of app site", r.exit, r.urls, want)
		}
	})
	t.Run("two probe plugins give two probes", func(t *testing.T) {
		tree := probed(t, write("plugins/gate/plugin.yml", "app_settings: true\nprobe: true\n"),
			replace("images/edge/image.yml", "plugins:\n", "plugins:\n  gate: {}\n"), appended(edgeSite, "gate: {open: true}\n"))
		if r := bootCheck(t, tree, required, fake{code: "404"}); r.exit != 0 || !slices.Equal(r.urls, []string{port, port}) {
			t.Errorf("exit %d, curl got %q; want exit 0 and two requests for %s", r.exit, r.urls, port)
		}
	})
	t.Run("probe on a plugin without app settings does nothing", func(t *testing.T) {
		tree := image(t, "web", write("plugins/ntfy/plugin.yml", "app_settings: false\nprobe: true\n"))
		if r := bootCheck(t, tree, required, fake{code: "404"}); r.exit != 0 || len(r.urls) != 0 {
			t.Errorf("exit %d, curl got %q, stderr %q; want exit 0 and no request", r.exit, r.urls, r.stderr)
		}
	})
	t.Run("Health URL answering 404 fails", func(t *testing.T) {
		if r := bootCheck(t, image(t, "db"), required, fake{code: "404"}); r.exit != 1 {
			t.Errorf("exit %d, want 1", r.exit)
		}
	})
	t.Run("Plugin check unit with rollback: false", func(t *testing.T) {
		tree := image(t, "web", write("plugins/ntfy/plugin.yml", "app_settings: false\ncheck: [bell.service]\nrollback: false\n"))
		if r := bootCheck(t, tree, required, fake{inactive: "bell.service", code: "200"}); r.exit != 0 {
			t.Errorf("the required check exits %d, stderr %q; want 0", r.exit, r.stderr)
		}
		if r := bootCheck(t, tree, wanted, fake{inactive: "bell.service", code: "200"}); !strings.Contains(r.alertIn, "bell.service") {
			t.Errorf("alert got stdin %q, want bell.service", r.alertIn)
		}
	})
	t.Run("Health URL with shell characters", func(t *testing.T) {
		const url = "http://127.0.0.1:8080/a'$(id)&x=;y"
		tree := image(t, "web", replace(site, "health: http://127.0.0.1:8080/health", `health: "`+url+`"`))
		if r := bootCheck(t, tree, wanted, fake{code: "200"}); r.exit != 0 || !slices.Equal(r.urls, []string{url}) {
			t.Errorf("exit %d, curl got %q, stderr %q; want exit 0 and the one URL %q", r.exit, r.urls, r.stderr, url)
		}
	})
}

func TestRequiredWithoutUpdate(t *testing.T) {
	hostname, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	const reason = "forum-db.service is not active"
	alert := "warning " + hostname + ": apps failed their boot check, and there is no update to undo"
	for _, tc := range []struct {
		name      string
		f         fake
		wantExit  int
		wantAlert string
	}{
		{"Failed app without an update alerts and passes", fake{settled: "exit 0"}, 0, alert},
		{"alert that fails", fake{settled: "exit 0", alertFail: true}, 0, alert},
		{"while an update is tried", fake{settled: "exit 1"}, 1, ""},
		{"missing helper", fake{noHelper: true}, 1, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.f.inactive, tc.f.code = "forum-db.service", "200"
			r := bootCheck(t, image(t, "db"), required, tc.f)
			if r.exit != tc.wantExit || !slices.Contains(lines(r.stderr), reason) {
				t.Errorf("exit %d, stderr %q; want exit %d and the line %q", r.exit, r.stderr, tc.wantExit, reason)
			}
			wantIn := ""
			if tc.wantAlert != "" {
				wantIn = reason
			}
			// The stub adds a line per call, so equality also means one call.
			if r.alertArgs != tc.wantAlert || r.alertIn != wantIn {
				t.Errorf("alert calls %q with stdin %q; want %q with %q", r.alertArgs, r.alertIn, tc.wantAlert, wantIn)
			}
		})
	}
}
