package jsonw

import (
	"encoding/json"
	"strings"
	"testing"
)

// Design §1: one encoder that keeps HTML characters, inside a RawMessage too.
func TestMarshalKeepsHTMLCharacters(t *testing.T) {
	b, err := Marshal(struct {
		ID   json.RawMessage `json:"id"`
		Text string          `json:"text"`
	}{json.RawMessage(`"a<b&c>"`), "x<y&z>"})
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `{"id":"a<b&c>","text":"x<y&z>"}` {
		t.Errorf("got %s", b)
	}
}

func TestMarshalIsOneLineWithoutANewline(t *testing.T) {
	b, err := Marshal(map[string]any{"s": "line1\nline2", "raw": json.RawMessage("{\n \"k\" : 1\n}")})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "\n") || !json.Valid(b) {
		t.Errorf("got %q", b)
	}
}

func TestMarshalRefusesAnInvalidRawMessage(t *testing.T) {
	if _, err := Marshal(struct{ ID json.RawMessage }{json.RawMessage(`{bad`)}); err == nil {
		t.Error("an invalid RawMessage was written")
	}
}
