// Package plugins holds the plugins built into stead, each laid out as a
// local plugins/<name>/ folder of a repo.
package plugins

import "embed"

// A pattern with a slash, so the Go files of this package stay out.
//
//go:embed */*
var Files embed.FS
