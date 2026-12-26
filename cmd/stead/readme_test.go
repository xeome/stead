package main

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/xeome/stead/internal/render"
	"github.com/xeome/stead/internal/repo"
)

type fence struct {
	open, first, rest string
}

func fences(t *testing.T, md string) []fence {
	t.Helper()
	var out []fence
	lines := strings.SplitAfter(md, "\n")
	for i := 0; i < len(lines); i++ {
		open := strings.TrimSuffix(lines[i], "\n")
		if !strings.HasPrefix(open, "```") {
			continue
		}
		end := slices.IndexFunc(lines[i+1:], func(l string) bool { return strings.TrimSuffix(l, "\n") == "```" })
		if end < 0 {
			t.Fatalf("README.md: the block opened by %q is not closed", open)
		}
		body := lines[i+1 : i+1+end]
		f := fence{open: open}
		if len(body) > 0 {
			f.first, f.rest = strings.TrimSuffix(body[0], "\n"), strings.Join(body[1:], "")
		}
		out = append(out, f)
		i += end + 1
	}
	return out
}

func TestReadme(t *testing.T) {
	const quickstart = "../../testdata/repos/quickstart"
	md, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	blocks := fences(t, string(md))

	var named []string
	for _, b := range blocks {
		if lang, _, _ := strings.Cut(strings.TrimPrefix(b.open, "```"), " "); !strings.EqualFold(lang, "yaml") && !strings.EqualFold(lang, "yml") {
			continue
		}
		p, ok := strings.CutPrefix(b.first, "# ")
		if !ok {
			t.Errorf("a yaml block opens with %q; want # <path under testdata/repos/quickstart>", b.first)
			continue
		}
		named = append(named, p)
		want, err := os.ReadFile(filepath.Join(quickstart, p))
		if err != nil || string(want) != b.rest {
			t.Errorf("the README block %s:\n%s\nwant %s, %v:\n%s", p, b.rest, p, err, want)
		}
	}
	var files []string
	err = fs.WalkDir(os.DirFS(quickstart), ".", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && p != "stead.yml" {
			files = append(files, p)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(named)
	slices.Sort(files)
	if !slices.Equal(named, files) {
		t.Errorf("the yaml blocks name %q; want each file of testdata/repos/quickstart once: %q", named, files)
	}

	t.Run("The quickstart passes stead check", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.CopyFS(dir, os.DirFS(quickstart)); err != nil {
			t.Fatal(err)
		}
		// A stead.yml of init's shape; no stead.yml is tracked, so a version bump needs no testdata edit.
		// devBin is a -dev build, which does not check the version.
		write("stead.yml", "version: "+strings.TrimSuffix(version, "-dev")+"\neditor_keys:\n  - age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p\n")(t, dir)
		out, stderr, code := runIn(t, devBin, dir, nil, "check")
		if code != 0 || out != "" {
			t.Errorf("exit %d, stdout %q, stderr %q; want exit 0 and no stdout", code, out, stderr)
		}
	})

	t.Run("The usage block is stead help", func(t *testing.T) {
		i := slices.IndexFunc(blocks, func(b fence) bool { return b.open == "```text" && b.first == "$ stead help" })
		if i < 0 {
			t.Fatal("README.md has no ```text block opened by the line $ stead help")
		}
		want, _, code := runIn(t, devBin, t.TempDir(), nil, "help")
		if code != 0 || blocks[i].rest != want {
			t.Errorf("the README's stead help block:\n%s\nwant, exit %d:\n%s", blocks[i].rest, code, want)
		}
	})
}

func TestReadmeBootChecks(t *testing.T) {
	md, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	blocks := fences(t, string(md))
	block := func(t *testing.T, path string) string {
		t.Helper()
		for _, b := range blocks {
			second, _, _ := strings.Cut(b.rest, "\n")
			if b.open == "```text" && (b.first == "# "+path || strings.HasPrefix(b.first, "#!") && second == "# "+path) {
				return b.first + "\n" + b.rest
			}
		}
		t.Fatalf("README.md has no ```text block for %s", path)
		return ""
	}

	for _, tc := range []struct {
		name                    string
		settled, nologin, opens bool
		want                    int
	}{
		{"login script on a settled boot", true, true, false, 0},
		{"login script once logins are open", false, true, true, 0},
		{"login script while logins stay refused", false, true, false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			settled, nologin, script := filepath.Join(dir, "settled"), filepath.Join(dir, "nologin"), filepath.Join(dir, "60-login.sh")
			text := block(t, "images/web/rootfs/usr/lib/greenboot/check/required.d/60-login.sh")
			limit := "timeout 1 "
			if tc.opens {
				limit = "timeout 10 "
			}
			for _, r := range [][2]string{{"/usr/libexec/stead/settled", settled}, {"/run/nologin", nologin}, {"timeout 300 ", limit}} {
				if !strings.Contains(text, r[0]) {
					t.Fatalf("the script does not hold %q:\n%s", r[0], text)
				}
				text = strings.ReplaceAll(text, r[0], r[1])
			}
			helper := "#!/bin/sh\nexit 1\n"
			if tc.settled {
				helper = "#!/bin/sh\nexit 0\n"
			}
			for p, s := range map[string]string{script: text, settled: helper} {
				if err := os.WriteFile(p, []byte(s), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if tc.nologin {
				write("nologin", "")(t, dir)
			}
			cmd := exec.Command(script)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			if tc.opens {
				time.AfterFunc(500*time.Millisecond, func() { os.Remove(nologin) })
			}
			code := 0
			var ee *exec.ExitError
			if err := cmd.Run(); errors.As(err, &ee) {
				code = ee.ExitCode()
			} else if err != nil {
				t.Fatal(err)
			}
			if code != tc.want || (stderr.Len() > 0) != (tc.want != 0) {
				t.Errorf("exit %d, stderr %q; want exit %d, and a reason only on a failure", code, stderr.String(), tc.want)
			}
		})
	}

	t.Run("plugin that requires a unit", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.CopyFS(dir, os.DirFS("../../testdata/repos/quickstart")); err != nil {
			t.Fatal(err)
		}
		const plugin, imageYml = "plugins/remote-login/plugin.yml", "images/web/image.yml"
		yml, err := os.ReadFile(filepath.Join(dir, imageYml))
		if err != nil {
			t.Fatal(err)
		}
		write("stead.yml", "version: "+strings.TrimSuffix(version, "-dev")+"\neditor_keys:\n  - age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p\n")(t, dir)
		write(plugin, block(t, plugin))(t, dir)
		write(imageYml, string(yml)+block(t, imageYml))(t, dir)
		if out, stderr, code := runIn(t, devBin, dir, nil, "check"); code != 0 {
			t.Errorf("stead check exits %d, stdout %q, stderr %q; want exit 0", code, out, stderr)
		}
		r, fails := repo.Load(dir, "")
		if len(fails) > 0 {
			t.Fatalf("load: %v", fails)
		}
		levels, fails := render.Image(r, "web", func(string) (string, error) { return "sha256:" + strings.Repeat("0", 64), nil })
		if len(fails) > 0 {
			t.Fatalf("render: %v", fails)
		}
		var units string
		for _, l := range levels {
			for line := range strings.Lines(string(l.Tree["usr/lib/greenboot/check/required.d/50-stead-apps.sh"].Data)) {
				if strings.HasPrefix(line, "units=(") {
					units = line
				}
			}
		}
		if !strings.Contains(units, "'sshd.service'") || !strings.Contains(units, "'web.service'") {
			t.Errorf("the required boot check has the line %q; want web.service and sshd.service in it", units)
		}
	})
}
