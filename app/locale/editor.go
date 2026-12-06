package locale

import (
	_ "embed"
	"encoding/json"
)

// GrapesJS has no Ukrainian locale (0.23.9 ships Russian among others,
// which the editor bundle loads): this is one, translated from its Russian
// (BSD-3-Clause, github.com/GrapesJS/grapesjs).
//
//go:embed grapesjs_uk.json
var grapesjsUK []byte

// EditorMessages are GrapesJS' messages in the language when the editor
// bundle has none (window.grapesjsLocales[code]); nil otherwise.
func (l *Lang) EditorMessages() json.RawMessage {
	if l == UK {
		return grapesjsUK
	}
	return nil
}
