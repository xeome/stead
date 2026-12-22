package main

import (
	"bytes"
	"cmp"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/xeome/stead/internal/build"
	"github.com/xeome/stead/internal/repo"
)

type newImage struct {
	repo.Container
	ref      string // with the tag, without a digest
	old, new string
}

type appUpdate struct {
	app    *repo.App
	path   string // of the file itself, where the app file is a symlink
	images []newImage
	data   []byte
}

func update(fs *flag.FlagSet, args []string) error {
	_ = fs.Parse(args)
	names := fs.Args()
	r, ok := load(".", ".")
	if !ok {
		return errReported
	}
	for _, n := range names {
		if !slices.ContainsFunc(r.Apps, func(a *repo.App) bool { return a.Name == n }) {
			return fmt.Errorf("no app named %s", n)
		}
	}
	if _, err := exec.LookPath("skopeo"); err != nil {
		return errors.New("skopeo is not on PATH, and stead update looks up the digests with it")
	}
	slices.SortFunc(r.Apps, func(a, b *repo.App) int { return strings.Compare(a.File, b.File) })

	var fails []repo.Failure
	fail := func(a *repo.App, c repo.Container, format string, args ...any) {
		fails = append(fails, repo.Failure{Path: a.File, Line: c.Line, Msg: fmt.Sprintf("image: "+format, args...)})
	}
	type found struct {
		digest string
		err    error
	}
	lookups := map[string]found{}
	var updates []*appUpdate
	var kept []string
	for _, a := range r.Apps {
		if len(names) > 0 && !slices.Contains(names, a.Name) {
			continue
		}
		path, err := filepath.EvalSymlinks(a.File)
		if err != nil {
			return err
		}
		if slices.ContainsFunc(updates, func(u *appUpdate) bool { return u.path == path }) {
			continue
		}
		u := &appUpdate{app: a, path: path}
		updates = append(updates, u)
		for _, c := range a.Containers {
			name, tag, digest := repo.ParseImage(c.Image)
			ref, _, _ := strings.Cut(c.Image, "@")
			if tag == "" {
				if digest != "" {
					kept = append(kept, fmt.Sprintf("%s: %s: not updated, because it has a digest and no tag to follow", a.File, c.Image))
					continue
				}
				tag = ":latest"
				ref += tag
			}
			l, ok := lookups[name+tag]
			if !ok {
				l.digest, l.err = build.Pin(name + tag)
				if l.err == nil && !sha256Digest.MatchString(l.digest) {
					l.err = fmt.Errorf("skopeo printed %q, not a sha256 digest", l.digest)
				}
				lookups[name+tag] = l
			}
			if l.err != nil {
				fail(a, c, "cannot look up %s: %v", c.Image, l.err)
			} else if l.digest != digest {
				u.images = append(u.images, newImage{c, ref, cmp.Or(digest, "no digest"), l.digest})
			}
		}
	}
	updates = slices.DeleteFunc(updates, func(u *appUpdate) bool { return len(u.images) == 0 })
	for _, u := range updates {
		var err error
		if u.data, err = os.ReadFile(u.path); err != nil {
			return err
		}
		if !bytes.Equal(u.data, u.app.Data) {
			fails = append(fails, repo.Failure{Path: u.app.File, Msg: "changed while stead update ran, so no file was written; run it again"})
			continue
		}
		// From the end, so that an edit does not move the images still to come. An alias can put the members out of order.
		edits := slices.SortedFunc(slices.Values(u.images), func(a, b newImage) int {
			return cmp.Or(cmp.Compare(b.Line, a.Line), cmp.Compare(b.Column, a.Column))
		})
		for _, i := range edits {
			at, ok := offset(u.data, i.Container)
			if !ok {
				fail(u.app, i.Container, "%s is not plain text here, so stead update cannot write its digest", i.Image)
				continue
			}
			u.data = slices.Replace(u.data, at, at+len(i.Image), []byte(i.ref+"@"+i.new)...)
		}
	}
	if !report(fails, ".", ".") {
		return errReported
	}
	for _, u := range updates {
		if err := replaceFile(u.path, u.data); err != nil {
			return err
		}
		for _, i := range u.images {
			fmt.Printf("%s: %s: %.19s -> %.19s\n", u.app.File, i.ref, i.old, i.new)
		}
	}
	for _, k := range kept {
		fmt.Println(k)
	}
	if len(updates) == 0 {
		fmt.Println("nothing changed")
	}
	return nil
}

var sha256Digest = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// The line breaks of YAML 1.1, as the parser counts them.
var lineBreak = regexp.MustCompile("\r\n|[\r\n\u0085\u2028\u2029]")

// ok is false when the file does not hold the image as it is at the place the
// parser gives, such as for an alias, an anchor, a block or an escape.
func offset(data []byte, c repo.Container) (at int, ok bool) {
	// The parser does not count a byte order mark as a character.
	if bytes.HasPrefix(data, []byte("\ufeff")) {
		at = len("\ufeff")
	}
	if breaks := lineBreak.FindAllIndex(data, c.Line-1); len(breaks) > 0 {
		at = breaks[len(breaks)-1][1]
	}
	for range c.Column - 1 {
		_, n := utf8.DecodeRune(data[at:])
		at += n
	}
	if at < len(data) && (data[at] == '"' || data[at] == '\'') {
		at++
	}
	return at, bytes.HasPrefix(data[at:], []byte(c.Image))
}

// A failed write leaves the old file.
func replaceFile(path string, data []byte) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".stead-update")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err := errors.Join(err, f.Chmod(info.Mode()), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
