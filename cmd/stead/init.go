package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const buildYml = `name: build
on:
  schedule:
    - cron: "23 3 * * 6"
  workflow_dispatch:
permissions:
  contents: read
  packages: write
jobs:
  build:
    runs-on: ubuntu-latest
    steps:
      # The schedule checks out the default branch. If release_branch in stead.yml
      # names another branch, add with: ref: <that branch> to this step.
      - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1
      - uses: xeome/stead@v%s
`

const scanYml = `name: scan
# GitHub disables a scheduled workflow in a public repo after 60 days without activity.
on:
  schedule:
    - cron: "47 5 * * *"
  workflow_dispatch:
permissions:
  contents: read
  packages: read
jobs:
  scan:
    runs-on: ubuntu-latest
    steps:
      # The schedule checks out the default branch. If release_branch in stead.yml
      # names another branch, add with: ref: <that branch> to this step, so the
      # scan reads the images and hosts that branch releases.
      - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1
      - uses: xeome/stead@v%s
        with:
          scan: true
`

func initRepo(args []string) int {
	fs := flag.NewFlagSet("init", flag.ExitOnError)
	noCI := fs.Bool("no-ci", false, "write no GitHub workflows")
	_ = fs.Parse(args)
	if fs.NArg() > 1 {
		flag.Usage()
		return 2
	}
	dir := "."
	if fs.NArg() > 0 {
		dir = fs.Arg(0)
	}
	// stead.yml must match the release the user installs next.
	v := strings.TrimSuffix(version, "-dev")
	files := map[string]string{"stead.yml": ""}
	if !*noCI {
		files[".github/workflows/build.yml"] = fmt.Sprintf(buildYml, v)
		files[".github/workflows/scan.yml"] = fmt.Sprintf(scanYml, v)
	}
	order := []string{"stead.yml", ".github/workflows/build.yml", ".github/workflows/scan.yml"}
	exists := false
	for _, p := range order {
		if _, ok := files[p]; !ok {
			continue
		}
		if _, err := os.Lstat(filepath.Join(dir, p)); err == nil {
			fmt.Fprintf(os.Stderr, "stead: %s exists\n", filepath.Join(dir, p))
			exists = true
		}
	}
	if exists {
		return 1
	}
	keys, made, err := editorKeys()
	if err != nil {
		fmt.Fprintln(os.Stderr, "stead:", err)
		return 1
	}
	files["stead.yml"] = "version: " + v + "\neditor_keys:\n  - " + strings.Join(keys, "\n  - ") + "\n"
	for _, p := range order {
		content, ok := files[p]
		if !ok {
			continue
		}
		if err := createFile(filepath.Join(dir, p), content); err != nil {
			fmt.Fprintln(os.Stderr, "stead:", err)
			return 1
		}
	}
	if made != "" {
		// age-keygen 1.4 makes a post-quantum key, which older sops cannot use.
		fmt.Printf("made the age key %s; editing secrets needs sops 3.12 or newer\n", made)
	}
	if !*noCI && v != version {
		fmt.Printf("stead %s is a -dev build: the workflows use xeome/stead@v%s, which fails until that release exists\n", version, v)
	}
	return 0
}

func editorKeys() (keys []string, made string, err error) {
	file := os.Getenv("SOPS_AGE_KEY_FILE")
	if file == "" {
		conf, err := os.UserConfigDir()
		if err != nil {
			return nil, "", err
		}
		file = filepath.Join(conf, "sops", "age", "keys.txt")
	}
	if _, err := exec.LookPath("age-keygen"); err != nil {
		return nil, "", fmt.Errorf("install age, or put your age key at %s", file)
	}
	if _, err := os.Stat(file); errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			return nil, "", err
		}
		// age-keygen writes the key 0600 and refuses a file that exists.
		if out, err := exec.Command("age-keygen", "-o", file).CombinedOutput(); err != nil {
			return nil, "", fmt.Errorf("age-keygen -o %s: %v\n%s", file, err, out)
		}
		made = file
	}
	out, err := exec.Command("age-keygen", "-y", file).Output()
	keys = strings.Fields(string(out))
	if err != nil || len(keys) == 0 {
		return nil, "", fmt.Errorf("%s: age-keygen -y failed; add your recipient to stead.yml editor_keys by hand", file)
	}
	return keys, made, nil
}

func createFile(p, content string) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(content); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
