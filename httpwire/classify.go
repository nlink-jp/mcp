package httpwire

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime"
	"strings"
	"unicode/utf8"
)

// OutcomeKind is what a relay does with an upstream HTTP answer.
type OutcomeKind int

const (
	// Deliver: pass Body (through Tracker.Incoming) to the client.
	Deliver OutcomeKind = iota
	// Accepted: 202 or an empty 2xx; nothing to deliver.
	Accepted
	// Stream: an SSE stream; the relay reads it and passes each event's body
	// through Tracker.Incoming.
	Stream
	// Synthesized: Body is a JSON-RPC error made here, for a failure the
	// upstream did not describe in JSON-RPC.
	Synthesized
	// Drop: a failed notification POST; there is no request to answer.
	Drop
)

// Outcome is the classification of one upstream answer.
type Outcome struct {
	Kind OutcomeKind
	Body []byte
	// Modern is true for a recognized modern error (and for a 404 with
	// -32601); it is for the relay's logs and never changes Body.
	Modern bool
}

const (
	codeInternalError  = -32603
	codeMethodNotFound = -32601
	maxSnippet         = 200
)

// Classify sorts an upstream answer to the message with the given id (design
// §5.5). id is empty or null for a notification.
func Classify(id json.RawMessage, status int, contentType string, body []byte) Outcome {
	mediaType := ""
	if contentType != "" {
		if mt, _, err := mime.ParseMediaType(contentType); err == nil {
			mediaType = strings.ToLower(mt)
		}
	}
	noID := len(bytes.TrimSpace(id)) == 0 || string(bytes.TrimSpace(id)) == "null"
	if status >= 200 && status < 300 {
		switch {
		case status == 202 || len(bytes.TrimSpace(body)) == 0:
			return Outcome{Kind: Accepted}
		case mediaType == "text/event-stream":
			return Outcome{Kind: Stream}
		case mediaType == "application/json":
			return Outcome{Kind: Deliver, Body: body}
		}
		if noID {
			return Outcome{Kind: Drop}
		}
		return Outcome{Kind: Synthesized, Body: synthesize(id, fmt.Sprintf("upstream answered HTTP %d with %s", status, describeType(contentType)))}
	}
	if noID {
		return Outcome{Kind: Drop}
	}
	var msg map[string]json.RawMessage
	if json.Unmarshal(bytes.TrimSpace(body), &msg) == nil {
		var version string
		var e struct {
			Code *int `json:"code"`
		}
		if json.Unmarshal(msg["jsonrpc"], &version) == nil && version == "2.0" &&
			json.Unmarshal(msg["error"], &e) == nil && e.Code != nil {
			modern := isModernCode(*e.Code) || (status == 404 && *e.Code == codeMethodNotFound)
			out := body
			if idKey(msg["id"]) != idKey(id) {
				// Answer the request the relay forwarded, whatever id the
				// upstream put (legacy servers answer a sessionless request
				// with id null).
				msg["id"] = id
				if b, err := marshal(msg); err == nil {
					out = b
				}
			}
			return Outcome{Kind: Deliver, Body: out, Modern: modern}
		}
	}
	return Outcome{Kind: Synthesized, Body: synthesize(id, fmt.Sprintf("upstream answered HTTP %d%s", status, snippet(body)))}
}

func isModernCode(code int) bool { return code == -32020 || code == -32021 || code == -32022 }

// synthesize builds a JSON-RPC error with a code that is not a recognized
// modern error, so a dual-era client falls back.
func synthesize(id json.RawMessage, message string) []byte {
	b, _ := marshal(struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Error   struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}{JSONRPC: "2.0", ID: id, Error: struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}{codeInternalError, message}})
	return b
}

// marshal is json.Marshal without HTML escaping: the bytes of an upstream's
// message stay as they came (design §5.5; json.Marshal writes < as \u003c).
func marshal(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

func describeType(contentType string) string {
	if contentType == "" {
		return "no content type"
	}
	return sanitize(contentType, 64)
}

// snippet is ": " and the start of the body, control characters removed.
func snippet(body []byte) string {
	s := sanitize(string(bytes.TrimSpace(body)), maxSnippet)
	if s == "" {
		return ""
	}
	return ": " + s
}

func sanitize(s string, max int) string {
	if len(s) > max {
		cut := max
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		s = s[:cut]
	}
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == utf8.RuneError {
			return -1
		}
		return r
	}, s)
}
