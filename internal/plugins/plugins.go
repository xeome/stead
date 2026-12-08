// Package plugins holds the plugins built into stead, each laid out as a
// local plugins/<name>/ folder of a repo.
package plugins

import "embed"

//go:embed caddy
var Files embed.FS

type Caddy struct {
	Version     string              `yaml:"version"`
	Modules     []string            `yaml:"modules"` // each path@version
	AddressSets map[string][]string `yaml:"address_sets"`
	Secrets     []string            `yaml:"secrets"`
}

type Site struct {
	Domain    string   `yaml:"domain"`
	AllowFrom string   `yaml:"allow_from"`
	Lines     []string `yaml:"lines"`
}
