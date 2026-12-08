package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"

	"github.com/xeome/stead/internal/render"
	"github.com/xeome/stead/internal/repo"
	"github.com/xeome/stead/internal/secrets"
)

// version is set with -ldflags "-X main.version=0.1.0" for a release build.
var version string

var releaseRe = regexp.MustCompile(`^v\d+\.\d+\.\d+$`)

// A checkout build records vcs.revision.
func resolveVersion(ldflags, mainVersion string, settings []debug.BuildSetting) string {
	if ldflags != "" {
		return ldflags
	}
	for _, s := range settings {
		if s.Key == "vcs.revision" {
			return "dev"
		}
	}
	if releaseRe.MatchString(mainVersion) {
		return mainVersion[1:]
	}
	return "dev"
}

// commit is set with -ldflags "-X main.commit=<sha>" for a release build,
// which has no .git to read and counts as built from a clean tree.
var commit string

func cliRevision(ldflags string, settings []debug.BuildSetting) (revision string, modified bool) {
	if ldflags != "" {
		return ldflags, false
	}
	revision, modified = "unknown", true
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

func cliVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return resolveVersion(version, "", nil)
	}
	return resolveVersion(version, info.Main.Version, info.Settings)
}

func main() {
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: stead check [--fix] [dir] | stead build [image...] | stead push [image [host...]] | stead install <host> | stead secret edit <host> <name> | stead version")
	}
	flag.Parse()
	switch flag.Arg(0) {
	case "version":
		fmt.Println(cliVersion())
	case "check":
		os.Exit(check(flag.Args()[1:]))
	case "build":
		_, code := buildImages(flag.Args()[1:], "")
		os.Exit(code)
	case "push":
		os.Exit(push(flag.Args()[1:]))
	case "install":
		if flag.NArg() != 2 {
			flag.Usage()
			os.Exit(2)
		}
		os.Exit(install(flag.Arg(1)))
	case "secret":
		if flag.NArg() != 4 || flag.Arg(1) != "edit" {
			flag.Usage()
			os.Exit(2)
		}
		os.Exit(editSecret(flag.Arg(2), flag.Arg(3)))
	default:
		flag.Usage()
		os.Exit(2)
	}
}

func check(args []string) int {
	fs := flag.NewFlagSet("check", flag.ExitOnError)
	fix := fs.Bool("fix", false, "encrypt each secret file to the host key and the editor keys")
	fs.Parse(args)
	// flag stops at the first argument that is not a flag, so a flag after
	// the folder would be ignored.
	if fs.NArg() > 1 {
		flag.Usage()
		return 2
	}
	dir := "."
	if fs.NArg() > 0 {
		dir = fs.Arg(0)
	}
	code := 0
	if *fix {
		r, _ := repo.Load(dir, "")
		var recheck bool
		if code, recheck = fixSecrets(r); !recheck {
			return code
		}
	}
	if _, ok := load(dir, dir); !ok {
		return 1
	}
	return code
}

func fixSecrets(r *repo.Repo) (code int, recheck bool) {
	for _, n := range slices.Sorted(maps.Keys(r.Hosts)) {
		h := r.Hosts[n]
		keys := append([]string{h.SSHHostKey}, r.EditorKeys...)
		for _, s := range h.Secrets {
			if len(s.Missing)+len(s.Extra) == 0 && !s.Other {
				continue
			}
			var out bytes.Buffer
			var err error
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
				fmt.Println("stead:", err)
				return 1, false
			case err != nil:
				fmt.Printf("%s: sops failed (%v); an editor whose key the file lists must run stead check --fix\n%s", s.Path, err, out.String())
				code = 1
				continue
			}
			// The old file in git history opens with that key. A host key that
			// left took its disk with it, so it asks for nothing.
			if slices.ContainsFunc(s.Extra, func(k string) bool { return strings.HasPrefix(k, "age1") }) {
				fmt.Printf("%s: change its values: a removed editor key could read them\n", s.Path)
			}
		}
	}
	return code, true
}

func editSecret(host, name string) int {
	r, _ := repo.Load(".", "")
	h := r.Hosts[host]
	switch {
	case h == nil:
		fmt.Fprintf(os.Stderr, "stead: no host named %s\n", host)
		return 1
	case len(r.EditorKeys) == 0:
		fmt.Fprintln(os.Stderr, "stead: stead.yml: editor_keys: required, because hosts have secrets/")
		return 1
	case !repo.ValidName(name):
		fmt.Fprintf(os.Stderr, "stead: secret name %s: want lowercase letters, digits and dashes, starting with a letter or digit\n", name)
		return 1
	case h.SSHHostKey == "":
		fmt.Fprintf(os.Stderr, "stead: %s: ssh_host_key: an ssh-ed25519 key is required to encrypt the host's secrets\n", filepath.Join("hosts", host, "host.yml"))
		return 1
	}
	// Without the recipient check, a file it would fail could still open.
	if len(h.Faults) > 0 {
		report(h.Faults, ".", ".")
		return 1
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
			return 1
		}
		if len(s.Missing)+len(s.Extra) > 0 || s.Other {
			fmt.Fprintf(os.Stderr, "%s: recipients differ from stead.yml and host.yml; run stead check --fix first\n", filepath.Join("hosts", host, "secrets", s.Name))
			return 1
		}
	}
	dir := filepath.Join(h.Dir, "secrets")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "stead:", err)
		return 1
	}
	if err := secrets.Edit(append([]string{h.SSHHostKey}, r.EditorKeys...), filepath.Join(dir, name+".env.sops")); err != nil {
		fmt.Fprintln(os.Stderr, "stead:", err)
		return 1
	}
	return 0
}

func load(src, dir string) (*repo.Repo, bool) {
	want := cliVersion()
	if want == "dev" {
		fmt.Fprintln(os.Stderr, "stead: dev build, not checking the stead.yml version")
		want = ""
	}
	r, fails := repo.Load(src, want)
	fails = append(fails, render.Check(r)...)
	return r, report(fails, src, dir)
}

func report(fails []repo.Failure, src, dir string) bool {
	repo.Sort(fails)
	for _, f := range fails {
		if rel, ok := strings.CutPrefix(f.Path, src); ok && src != dir {
			f.Path = filepath.Join(dir, rel)
		}
		fmt.Println(f)
	}
	return len(fails) == 0
}
