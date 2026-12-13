// Package sshtui shares release metadata with the command-line application.
package sshtui

import (
	_ "embed"
	"encoding/json"
)

//go:embed package.json
var manifest []byte

// Version returns the package version embedded at build time.
func Version() string {
	var pkg struct{ Version string }
	if err := json.Unmarshal(manifest, &pkg); err != nil || pkg.Version == "" {
		return "dev"
	}
	return pkg.Version
}
