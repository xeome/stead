package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strings"

	"github.com/xeome/stead/internal/render"
	"github.com/xeome/stead/internal/repo"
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
		fmt.Fprintln(os.Stderr, "usage: stead check [dir] | stead build [image...] | stead version")
	}
	flag.Parse()
	switch flag.Arg(0) {
	case "version":
		fmt.Println(cliVersion())
	case "check":
		os.Exit(check(flag.Args()[1:]))
	case "build":
		os.Exit(buildImages(flag.Args()[1:]))
	default:
		flag.Usage()
		os.Exit(2)
	}
}

func check(args []string) int {
	fs := flag.NewFlagSet("check", flag.ExitOnError)
	fs.Parse(args)
	dir := "."
	if fs.NArg() > 0 {
		dir = fs.Arg(0)
	}
	if _, ok := load(dir, dir); !ok {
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
