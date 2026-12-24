// Package version is luna-dashboard's own version: the "version" of its
// gtr.json, which main embeds and hands over at start (so `go run .`,
// `gtr dev` and the image all report the same number).
package version

import "encoding/json"

// Version is "dev" until FromManifest reads gtr.json.
var Version = "dev"

// FromManifest takes the version from gtr.json's text; it keeps the current
// one when the text has none.
func FromManifest(b []byte) {
	var m struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(b, &m) == nil && m.Version != "" {
		Version = m.Version
	}
}
