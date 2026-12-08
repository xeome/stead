package hostfiles

import (
	"bytes"
	"embed"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

//go:embed all:files
var files embed.FS

const unitDir = "usr/lib/systemd/system/"

type Settings struct {
	// Update is image.yml's update, a systemd OnCalendar value.
	Update   string
	Registry string
}

type Unit struct {
	Name   string
	On     bool
	Reason string
}

// Port included, which is the key bootc looks up in auth.json.
func Registry(address string) string {
	registry, _, _ := strings.Cut(address, "/")
	return registry
}

func Paths(s Settings) []string {
	out, _, err := contents(s)
	if err != nil {
		panic(err) // the files are embedded
	}
	return slices.Sorted(maps.Keys(out))
}

func contents(s Settings) (out map[string][]byte, timer Unit, err error) {
	out = map[string][]byte{"usr/lib/stead/registry": []byte(s.Registry + "\n")}
	err = fs.WalkDir(files, "files", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		out[strings.TrimPrefix(p, "files/")], err = files.ReadFile(p)
		return err
	})
	timer = Unit{"stead-update.timer", false, "no update time in image.yml"}
	if s.Update != "" {
		timer.On, timer.Reason = true, "update time "+s.Update
		out[unitDir+timer.Name] = []byte("[Unit]\nDescription=Update the image on schedule\n\n" +
			"[Timer]\nOnCalendar=" + s.Update + "\nPersistent=true\n\n" +
			"[Install]\nWantedBy=timers.target\n")
	}
	return out, timer, err
}

func Write(dir string, s Settings) (units, disable []Unit, err error) {
	out, timer, err := contents(s)
	if err != nil {
		return nil, nil, err
	}
	for rel, data := range out {
		if err := put(dir, rel, data); err != nil {
			return nil, nil, err
		}
	}
	return []Unit{timer, {"stead-secrets.service", true, "on when the host has secrets/"}},
		[]Unit{{"bootc-fetch-apply-updates.timer", false, "stead-update replaces it"}}, nil
}

// Because the builder's umask masks the mode of a create, and embed reports
// every file as 0444.
func put(dir, rel string, data []byte) error {
	p := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	for d := filepath.Dir(rel); ; d = filepath.Dir(d) {
		if err := os.Chmod(filepath.Join(dir, d), 0o755); err != nil {
			return err
		}
		if d == "." {
			break
		}
	}
	mode := os.FileMode(0o644)
	if bytes.HasPrefix(data, []byte("#!")) {
		mode = 0o755
	}
	if err := os.WriteFile(p, data, mode); err != nil {
		return err
	}
	return os.Chmod(p, mode)
}
