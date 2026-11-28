// Package jsonw is the module's one JSON encoder for what it writes (design
// §1). It is json.Marshal without HTML escaping: json.Marshal writes < > & as
// \u003c and the like, even inside a json.RawMessage, so a received id or an
// upstream's text would not go back as the bytes that arrived.
package jsonw

import (
	"bytes"
	"encoding/json"
)

// Marshal encodes v on one line, without HTML escaping and without the
// newline json.Encoder appends. A json.RawMessage is compacted and checked,
// as json.Marshal does.
func Marshal(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}
