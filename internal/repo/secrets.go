package repo

import (
	"fmt"
	"iter"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

type Secret struct {
	Name string
	Path string
	// Set only when host.yml and
	// stead.yml passed their checks.
	Missing, Extra []string
	Other          bool
	Outside        []Failure
	rel            string
	keys           []string
	recipients     []entry
	others         []entry
	sops           bool
}

type entry struct {
	text string
	line int
}

var (
	secretRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*\.env\.sops$`)
	recipientRe = regexp.MustCompile(`^sops_age__list_\d+__map_recipient$`)
	stanzaRe    = regexp.MustCompile(`^sops_([a-z0-9_]+?)__list_(\d+)__`)
)

func (c *checker) secrets(rel string) []*Secret {
	var out []*Secret
	in := map[string]string{}
	for _, n := range c.entries(rel) {
		p := rel + "/" + n
		if _, isDir := c.kind(p); isDir || !secretRe.MatchString(n) {
			c.fail(p, 0, "not a secret file: want <name>.env.sops")
			continue
		}
		b, err := os.ReadFile(filepath.Join(c.root, p))
		if err != nil {
			c.fail(p, 0, "%v", err)
			continue
		}
		s := &Secret{Name: n, Path: filepath.Join(c.root, p), rel: p}
		var values []entry
		stanzas := map[string]bool{}
		for i, l := range strings.Split(string(b), "\n") {
			k, v, ok := strings.Cut(strings.TrimSuffix(l, "\r"), "=")
			switch {
			case !ok:
			case k == "sops_version":
				s.sops = true
			case k == "sops_lastmodified", k == "sops_mac", k == "sops_unencrypted_suffix" && v == "_unencrypted":
			case recipientRe.MatchString(k):
				s.recipients = append(s.recipients, entry{v, i + 1})
			case stanzaRe.MatchString(k):
				m := stanzaRe.FindStringSubmatch(k)
				if m[1] != "age" && !stanzas[m[0]] {
					stanzas[m[0]] = true
					s.others = append(s.others, entry{m[1], i + 1})
				}
			// Any other setting, such as encrypted_regex, could leave values plain.
			case strings.HasPrefix(k, "sops_"):
				f := Failure{s.Path, i + 1, fmt.Sprintf("%s: set outside stead; copy its values (sops decrypt --input-type dotenv --output-type dotenv %s), delete it and run stead secret edit %s %s",
					k, s.Path, filepath.Base(filepath.Dir(rel)), strings.TrimSuffix(n, ".env.sops"))}
				s.Outside = append(s.Outside, f)
				c.fails = append(c.fails, f)
			case strings.HasPrefix(k, "#"):
			default:
				if v != "" && !strings.HasPrefix(v, "ENC[") {
					values = append(values, entry{k, i + 1})
				}
				s.keys = append(s.keys, k)
				if other, ok := in[k]; ok && other != n {
					c.fail(p, i+1, "%s: also in %s", k, other)
				} else {
					in[k] = n
				}
			}
		}
		if !s.sops {
			c.fail(p, 0, "plaintext: no sops metadata")
		}
		for _, e := range values {
			if s.sops && !strings.HasSuffix(e.text, "_unencrypted") {
				c.fail(p, e.line, "%s: plaintext value", e.text)
			}
		}
		out = append(out, s)
	}
	return out
}

func (c *checker) recipients(h *Host, editors []string) {
	want := append([]string{h.SSHHostKey}, editors...)
	for _, s := range h.Secrets {
		if !s.sops {
			continue
		}
		got := map[string]bool{}
		for _, r := range s.recipients {
			k := strings.TrimSpace(r.text)
			if short, ok := sshKey(k); ok {
				k = short
			}
			got[k] = true
			if !slices.Contains(want, k) {
				s.Extra = append(s.Extra, r.text)
				c.fail(s.rel, r.line, "extra recipient %s", k)
			}
		}
		for _, o := range s.others {
			s.Other = true
			c.fail(s.rel, o.line, "extra recipient of type %s", o.text)
		}
		for _, k := range want {
			if !got[k] {
				got[k] = true
				s.Missing = append(s.Missing, k)
				c.fail(s.rel, 0, "missing recipient %s", k)
			}
		}
	}
}

type listedSecret struct {
	by        string
	file, key string // key is empty when the whole file is listed
}

func (img *Image) listedSecrets() iter.Seq[listedSecret] {
	return func(yield func(listedSecret) bool) {
		for _, a := range img.Apps {
			for _, c := range a.Containers {
				for _, entry := range c.Secrets {
					file, key, _, _ := FileSecret(entry)
					if !yield(listedSecret{"app " + a.Name, file, key}) {
						return
					}
				}
			}
		}
		for _, u := range img.Plugins {
			if !u.On {
				continue
			}
			for _, name := range u.Secrets {
				if !yield(listedSecret{"plugin " + u.Name, name, ""}) {
					return
				}
			}
		}
	}
}

func (c *checker) hostSecrets(h *Host, img *Image, rel string) {
	have := map[string]*Secret{}
	for _, s := range h.Secrets {
		have[s.Name] = s
	}
	told := map[string]bool{}
	for s := range img.listedSecrets() {
		f := s.file + ".env.sops"
		switch {
		case have[f] == nil:
			if !told[f] {
				told[f] = true
				c.fail(rel, 0, "secrets/%s: missing, %s lists secret %s", f, s.by, s.file)
			}
		case s.key != "" && !slices.Contains(have[f].keys, s.key) && !told[s.file+"/"+s.key]:
			told[s.file+"/"+s.key] = true
			c.fail(rel, 0, "secrets/%s: %s: missing, %s lists secret %s/%s", f, s.key, s.by, s.file, s.key)
		}
	}
	if img.Public {
		return
	}
	s := have["registry.env.sops"]
	if s == nil {
		c.fail(rel, 0, "secrets/registry.env.sops: missing, because image %s does not set public: true", img.Name)
		return
	}
	for _, k := range []string{"REGISTRY_USER", "REGISTRY_TOKEN"} {
		if !slices.Contains(s.keys, k) {
			c.fail(rel, 0, "secrets/registry.env.sops: %s: missing", k)
		}
	}
}
