package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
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
