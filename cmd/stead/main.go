package main

import (
	"flag"
	"fmt"
	"os"
	"regexp"
	"runtime/debug"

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

func cliVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return resolveVersion(version, "", nil)
	}
	return resolveVersion(version, info.Main.Version, info.Settings)
}

func main() {
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: stead check [dir] | stead version")
	}
	flag.Parse()
	switch flag.Arg(0) {
	case "version":
		fmt.Println(cliVersion())
	case "check":
		os.Exit(check(flag.Args()[1:]))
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
	want := cliVersion()
	if want == "dev" {
		fmt.Fprintln(os.Stderr, "stead: dev build, not checking the stead.yml version")
		want = ""
	}
	r, fails := repo.Load(dir, want)
	fails = append(fails, render.Check(r)...)
	repo.Sort(fails)
	for _, f := range fails {
		fmt.Println(f)
	}
	if len(fails) > 0 {
		return 1
	}
	return 0
}
