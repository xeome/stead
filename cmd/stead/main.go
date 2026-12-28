package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"

	"github.com/xeome/stead/internal/render"
	"github.com/xeome/stead/internal/repo"
	"github.com/xeome/stead/internal/secrets"
)

// A release commit drops
// "-dev" and is tagged; the next commit moves to the next "-dev".
// -ldflags "-X main.version=..." overrides it.
var version = "0.2.8-dev"

// commit is set with -ldflags "-X main.commit=<sha>" for a release build,
// which has no .git to read and counts as built from a clean tree.
var commit string

// A build with no VCS settings, such as go install at a tag or the CI action,
// counts as clean when its version is a release: the version names its source.
func cliRevision(ldflags, version string, settings []debug.BuildSetting) (revision string, modified bool) {
	if ldflags != "" {
		return ldflags, false
	}
	revision, modified = "unknown", true
	if !strings.HasSuffix(version, "-dev") {
		revision, modified = "v"+version, false
	}
	for _, s := range settings {
		switch s.Key {
		case "vcs.revision":
			revision = s.Value
		case "vcs.modified":
			modified = s.Value != "false"
		}
	}
	return revision, modified
}

type command struct {
	name, args, about string
	run               func(fs *flag.FlagSet, args []string) error
}

var commands []command

func init() {
	commands = []command{
		{"init", "[--no-ci] [dir]", "Start a stead repo in dir, by default the current folder: stead.yml and, unless --no-ci, the GitHub workflows build.yml and scan.yml.", initRepo},
		{"check", "[--fix] [dir]", "Check the stead repo in dir, by default the current folder. --fix first encrypts each secret file to the host key and the editor keys.", check},
		{"build", "[image...]", "Build the shared image and the host images of each image, by default of every image.", buildCmd},
		{"update", "[app...]", "Write the current digest of each app image into the app files, by default of every app.", update},
		{"push", "[image [host...]]", "Push the host images that match the tip of the release branch, by default of every host.", push},
		{"install", "[--skip-push] <host>", "Build and push the image of host, then print the steps that install it on a machine. --skip-push only prints the steps, for an image that is already pushed.", install},
		{"secret", "edit <host> <name>", "Edit hosts/<host>/secrets/<name>.env.sops with sops.", editSecret},
		{"version", "", "Print the version, then the revision the CLI was built from.", printVersion},
		{"release-tip", "", "Print the commit of the release branch on origin that stead push compares images against.", printReleaseTip},
		{"help", "[command]", "Print the commands, or the usage of one command.", help},
	}
}

func usage(w io.Writer, c command) {
	fmt.Fprintf(w, "usage: stead %s\n%s\n", strings.TrimSpace(c.name+" "+c.args), c.about)
}

var errUsage = errors.New("usage")

// errReported marks a failure the command has already printed.
var errReported = errors.New("reported")

type exitCode int

func (c exitCode) Error() string { return "exit code " + strconv.Itoa(int(c)) }

func main() {
	args := os.Args[1:]
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: stead <command> [arguments]; stead help lists the commands")
		os.Exit(2)
	}
	switch args[0] {
	case "-h", "-help", "--help":
		args[0] = "help"
	case "--version":
		args[0] = "version"
	}
	i := slices.IndexFunc(commands, func(c command) bool { return c.name == args[0] })
	if i < 0 {
		fmt.Fprintf(os.Stderr, "stead: no command named %s; run stead help\n", args[0])
		os.Exit(2)
	}
	c := commands[i]
	fs := flag.NewFlagSet(c.name, flag.ExitOnError)
	fs.Usage = func() { usage(fs.Output(), c) }
	err := c.run(fs, args[1:])
	var code exitCode
	switch {
	case err == nil:
		return
	case errors.Is(err, errUsage):
		fs.Usage()
		os.Exit(2)
	case errors.As(err, &code):
		os.Exit(int(code))
	case !errors.Is(err, errReported):
		fmt.Fprintln(os.Stderr, "stead:", err)
	}
	os.Exit(1)
}

func help(fs *flag.FlagSet, args []string) error {
	_ = fs.Parse(args)
	switch fs.NArg() {
	case 0:
		fmt.Println("usage: stead <command> [arguments]")
		fmt.Println()
		for _, c := range commands {
			fmt.Printf("  %-32s %s\n", strings.TrimSpace("stead "+c.name+" "+c.args), c.about)
		}
		fmt.Println()
		fmt.Println("exit codes: 0 ok, 1 failure, 2 usage")
		return nil
	case 1:
		for _, c := range commands {
			if c.name == fs.Arg(0) {
				usage(os.Stdout, c)
				return nil
			}
		}
		fmt.Fprintf(os.Stderr, "stead: no command named %s\n", fs.Arg(0))
	}
	return errUsage
}

func noArgs(fs *flag.FlagSet, args []string) error {
	_ = fs.Parse(args)
	if fs.NArg() > 0 {
		return errUsage
	}
	return nil
}

func dirArg(fs *flag.FlagSet, args []string) (string, error) {
	_ = fs.Parse(args)
	if fs.NArg() == 0 {
		return ".", nil
	}
	dir := fs.Arg(0)
	_ = fs.Parse(fs.Args()[1:])
	if fs.NArg() > 0 {
		return "", errUsage
	}
	return dir, nil
}

func cliBuild() (revision string, modified bool) {
	var settings []debug.BuildSetting
	if info, ok := debug.ReadBuildInfo(); ok {
		settings = info.Settings
	}
	return cliRevision(commit, version, settings)
}

func printVersion(fs *flag.FlagSet, args []string) error {
	if err := noArgs(fs, args); err != nil {
		return err
	}
	revision, modified := cliBuild()
	fmt.Printf("%s\nrevision %s, modified %t\n", version, revision, modified)
	return nil
}

func printReleaseTip(fs *flag.FlagSet, args []string) error {
	if err := noArgs(fs, args); err != nil {
		return err
	}
	_, tip, err := releaseTip()
	if err != nil {
		return err
	}
	fmt.Println(tip)
	return nil
}

func check(fs *flag.FlagSet, args []string) error {
	fix := fs.Bool("fix", false, "encrypt each secret file to the host key and the editor keys")
	dir, err := dirArg(fs, args)
	if err != nil {
		return err
	}
	var fixErr error
	if *fix {
		r, _ := repo.Load(dir, "")
		var recheck bool
		if recheck, fixErr = fixSecrets(r); !recheck {
			return fixErr
		}
	}
	r, ok := load(dir, dir)
	if r.UpdatesUnchecked {
		fmt.Fprintln(os.Stderr, "stead: systemd-analyze is not on PATH, not checking update times")
	}
	if !ok {
		return errReported
	}
	return fixErr
}

func fixSecrets(r *repo.Repo) (recheck bool, err error) {
	var failed error
	for _, n := range slices.Sorted(maps.Keys(r.Hosts)) {
		h := r.Hosts[n]
		keys := append([]string{h.SSHHostKey}, r.EditorKeys...)
		for _, s := range h.Secrets {
			if len(s.Missing)+len(s.Extra) == 0 && !s.Other {
				continue
			}
			var out bytes.Buffer
			if len(s.Extra) == 0 && !s.Other {
				err = secrets.UpdateKeys(keys, s.Path, &out)
			} else {
				// updatekeys keeps the data key, which a removed key, or an old
				// host disk, still opens. One rotate drops the recipient and
				// the data key in the same write, so a failed run leaves the
				// file as it was, still failing the check.
				err = secrets.Rotate(keys, s.Extra, s.Missing, s.Path, &out)
			}
			switch {
			case errors.Is(err, secrets.ErrNoSops):
				return false, err
			case err != nil:
				fmt.Printf("%s: sops failed (%v); an editor whose key the file lists must run stead check --fix\n%s", s.Path, err, out.String())
				failed = errReported
				continue
			}
			// The old file in git history opens with that key. A host key that
			// left took its disk with it, so it asks for nothing.
			if slices.ContainsFunc(s.Extra, func(k string) bool { return strings.HasPrefix(k, "age1") }) {
				fmt.Printf("%s: change its values: a removed editor key could read them\n", s.Path)
			}
		}
	}
	return true, failed
}

func editSecret(fs *flag.FlagSet, args []string) error {
	_ = fs.Parse(args)
	if fs.NArg() != 3 || fs.Arg(0) != "edit" {
		return errUsage
	}
	host, name := fs.Arg(1), fs.Arg(2)
	r, _ := repo.Load(".", "")
	h := r.Hosts[host]
	switch {
	case h == nil:
		return fmt.Errorf("no host named %s", host)
	case len(r.EditorKeys) == 0:
		return errors.New("stead.yml: editor_keys: required, because hosts have secrets/")
	case !repo.ValidName(name):
		return fmt.Errorf("secret name %s: want lowercase letters, digits and dashes, starting with a letter or digit", name)
	case h.SSHHostKey == "":
		return fmt.Errorf("%s: ssh_host_key: an ssh-ed25519 key is required to encrypt the host's secrets", filepath.Join("hosts", host, "host.yml"))
	}
	// Without the recipient check, a file it would fail could still open.
	if len(h.Faults) > 0 {
		report(h.Faults, ".", ".")
		return errReported
	}
	// sops edit keeps the file's recipients and data key, so new values would
	// stay readable by a recipient stead.yml and host.yml no longer list.
	for _, s := range h.Secrets {
		if s.Name != name+".env.sops" {
			continue
		}
		// sops edit would keep the setting, so new values could stay plain.
		if len(s.Outside) > 0 {
			report(s.Outside, ".", ".")
			return errReported
		}
		if len(s.Missing)+len(s.Extra) > 0 || s.Other {
			return fmt.Errorf("%s: recipients differ from stead.yml and host.yml; run stead check --fix first", filepath.Join("hosts", host, "secrets", s.Name))
		}
	}
	dir := filepath.Join(h.Dir, "secrets")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	file := filepath.Join(dir, name+".env.sops")
	_, before := os.Stat(file)
	if err := secrets.Edit(append([]string{h.SSHHostKey}, r.EditorKeys...), file); err != nil {
		return err
	}
	_, after := os.Stat(file)
	created := errors.Is(before, os.ErrNotExist) && after == nil
	if img := r.Images[h.Image]; created && img != nil && img.OK && name != "registry" && !img.ListsSecret(name) {
		fmt.Printf("%s: no app or plugin of %s uses it yet\n", file, host)
	}
	return nil
}

func load(src, dir string) (*repo.Repo, bool) {
	want := version
	if strings.HasSuffix(want, "-dev") {
		fmt.Fprintln(os.Stderr, "stead: dev build, not checking the stead.yml version")
		want = ""
	}
	r, fails := repo.Load(src, want)
	show(os.Stderr, r.Warnings, src, dir)
	fails = append(fails, render.Check(r)...)
	return r, report(fails, src, dir)
}

func report(fails []repo.Failure, src, dir string) bool {
	show(os.Stdout, fails, src, dir)
	return len(fails) == 0
}

func show(w io.Writer, lines []repo.Failure, src, dir string) {
	repo.Sort(lines)
	for _, f := range lines {
		if rel, ok := strings.CutPrefix(f.Path, src); ok && src != dir {
			f.Path = filepath.Join(dir, rel)
		}
		fmt.Fprintln(w, f)
	}
}
