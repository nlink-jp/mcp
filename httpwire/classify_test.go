package httpwire

import (
	"encoding/json"
	"strings"
	"testing"
)

// One case per row of the design §5.5 table.
func TestClassify(t *testing.T) {
	id := json.RawMessage(`7`)
	cases := []struct {
		name        string
		id          json.RawMessage
		status      int
		ctype, body string
		kind        OutcomeKind
		modern      bool
		bodyHas     string
	}{
		{"202", id, 202, "", "", Accepted, false, ""},
		{"empty 200", id, 200, "application/json", "  ", Accepted, false, ""},
		{"SSE", id, 200, "text/event-stream", "data: x", Stream, false, ""},
		{"JSON", id, 200, "application/json; charset=utf-8", `{"jsonrpc":"2.0","id":7,"result":{}}`, Deliver, false, `"result":{}`},
		{"JSON in capitals", id, 200, "Application/JSON", `{"x":1}`, Deliver, false, `"x":1`},
		{"other 2xx type", id, 200, "text/html", "<p>hi</p>", Synthesized, false, `HTTP 200 with text/html`},
		{"unparsable type", id, 200, "%%%", "x", Synthesized, false, `-32603`},
		{"400 with -32022", id, 400, "application/json", `{"jsonrpc":"2.0","id":7,"error":{"code":-32022,"message":"u","data":{"supported":["2026-07-28"]}}}`, Deliver, true, `"supported"`},
		{"400 with -32020", id, 400, "application/json", `{"jsonrpc":"2.0","id":7,"error":{"code":-32020,"message":"h"}}`, Deliver, true, `-32020`},
		{"400 with -32600", id, 400, "application/json", `{"jsonrpc":"2.0","id":7,"error":{"code":-32600,"message":"bad"}}`, Deliver, false, `-32600`},
		{"404 with -32601", id, 404, "application/json", `{"jsonrpc":"2.0","id":7,"error":{"code":-32601,"message":"nf"}}`, Deliver, true, `-32601`},
		{"400 with -32601", id, 400, "application/json", `{"jsonrpc":"2.0","id":7,"error":{"code":-32601,"message":"nf"}}`, Deliver, false, `-32601`},
		{"400 empty", id, 400, "", "", Synthesized, false, `upstream answered HTTP 400"`},
		{"400 HTML", id, 400, "text/html", "<html>\nBad\x00</html>", Synthesized, false, `HTTP 400: <html>Bad</html>`},
		{"500 broken JSON", id, 500, "application/json", `{"jsonrpc":`, Synthesized, false, `HTTP 500`},
		{"400 JSON but not JSON-RPC", id, 400, "application/json", `{"error":"x"}`, Synthesized, false, `HTTP 400`},
		{"notification failure", nil, 400, "", "", Drop, false, ""},
		{"notification failure, null id", json.RawMessage(`null`), 500, "application/json", `{"jsonrpc":"2.0","id":null,"error":{"code":-32600,"message":"x"}}`, Drop, false, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			o := Classify(c.id, c.status, c.ctype, []byte(c.body))
			if o.Kind != c.kind || o.Modern != c.modern {
				t.Fatalf("kind %v modern %v body %s", o.Kind, o.Modern, o.Body)
			}
			if c.bodyHas != "" && !strings.Contains(string(o.Body), c.bodyHas) {
				t.Errorf("body %s lacks %s", o.Body, c.bodyHas)
			}
			if o.Kind == Synthesized {
				var m struct {
					ID    json.RawMessage
					Error struct{ Code int }
				}
				if err := json.Unmarshal(o.Body, &m); err != nil || string(m.ID) != "7" || m.Error.Code != -32603 {
					t.Errorf("synthesized %s", o.Body)
				}
			}
		})
	}
}

// Knowledge "a relay never leaves a client request unanswered".
func TestClassifyFixesTheID(t *testing.T) {
	for _, upstreamID := range []string{`null`, `99`, `"other"`} {
		body := `{"jsonrpc":"2.0","id":` + upstreamID + `,"error":{"code":-32600,"message":"no session"}}`
		o := Classify(json.RawMessage(`"req-1"`), 400, "application/json", []byte(body))
		var m struct{ ID json.RawMessage }
		_ = json.Unmarshal(o.Body, &m)
		if string(m.ID) != `"req-1"` {
			t.Errorf("upstream id %s: delivered %s", upstreamID, o.Body)
		}
	}
	body := `{"jsonrpc":"2.0","id":"req-1","error":{"code":-32600,"message":"x"}}`
	if o := Classify(json.RawMessage(`"req-1"`), 400, "application/json", []byte(body)); string(o.Body) != body {
		t.Error("a correct body was rewritten")
	}
}

// Design §5.5: rewriting the id changes no other value's bytes; HTML
// characters are not escaped (json.Marshal wrote them as \u003c and the like).
func TestClassifyKeepsHTMLCharacters(t *testing.T) {
	body := `{"jsonrpc":"2.0","id":null,"error":{"code":-32600,"message":"a<b & c>d"}}`
	o := Classify(json.RawMessage(`"req-1"`), 400, "application/json", []byte(body))
	if !strings.Contains(string(o.Body), `"message":"a<b & c>d"`) || !strings.Contains(string(o.Body), `"id":"req-1"`) {
		t.Errorf("delivered %s", o.Body)
	}
	if strings.HasSuffix(string(o.Body), "\n") {
		t.Error("the body ends in a newline")
	}
	o = Classify(json.RawMessage(`1`), 502, "text/html", []byte("<p>a & b</p>"))
	if !strings.Contains(string(o.Body), "<p>a & b</p>") {
		t.Errorf("synthesized %s", o.Body)
	}
}

// Design §5.5: an id that is not JSON makes an error with a null id, not an
// empty body.
func TestClassifyUnreadableIDBecomesNull(t *testing.T) {
	o := Classify(json.RawMessage(`{bad`), 502, "text/plain", []byte("x"))
	var m struct {
		ID    json.RawMessage
		Error struct{ Code int }
	}
	if o.Kind != Synthesized || json.Unmarshal(o.Body, &m) != nil || string(m.ID) != "null" || m.Error.Code != -32603 {
		t.Errorf("got %v %s", o.Kind, o.Body)
	}
}

func TestClassifySnippetIsBounded(t *testing.T) {
	o := Classify(json.RawMessage(`1`), 502, "text/plain", []byte(strings.Repeat("é", 500)))
	var m struct{ Error struct{ Message string } }
	_ = json.Unmarshal(o.Body, &m)
	if len(m.Error.Message) > len("upstream answered HTTP 502: ")+maxSnippet {
		t.Errorf("message of %d bytes", len(m.Error.Message))
	}
}
