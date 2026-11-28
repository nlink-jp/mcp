// Package server is the server side of the MCP protocol layer (design §3).
//
// It has two layers. The lower layer — Inspect, Frontend and ShapeResult —
// reads a line, decides its era, answers what the protocol itself answers
// (initialize, server/discover, ping, malformed requests) and shapes results
// for the request's era; relays use it directly. ToolServer is built on it and
// is what the in-house tool servers use: it owns tools/list, tools/call,
// cancellation and shutdown.
package server

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/nlink-jp/mcp"
	"github.com/nlink-jp/mcp/internal/jsonw"
)

// Kind is what a line holds.
type Kind int

const (
	KindInvalid Kind = iota
	KindRequest
	KindNotification
	KindResponse
)

// Incoming is one inspected line (design §3.2).
type Incoming struct {
	Kind    Kind
	ID      json.RawMessage            // requests and responses
	Method  string                     // requests and notifications
	Params  json.RawMessage            // nil when absent
	Meta    map[string]json.RawMessage // params._meta; nil when absent
	Modern  bool                       // _meta holds a modern request key
	Version string                     // for modern, the version in _meta (before the check)
	Problem *mcp.Error                 // for KindInvalid, the error to return
}

// maxEcho bounds a peer value quoted in an error message (design §1).
const maxEcho = 128

// clip cuts s at maxEcho bytes (on a rune boundary) and replaces control
// characters with '?', so a peer cannot make a message huge or multi-line.
func clip(s string) string {
	if len(s) > maxEcho {
		cut := maxEcho
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		s = s[:cut]
	}
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return '?'
		}
		return r
	}, s)
}

func problem(code int, msg string) *mcp.Error { return &mcp.Error{Code: code, Message: msg} }

var nullID = json.RawMessage("null")

// Inspect reads one line. It never panics; a line it cannot accept comes back
// as KindInvalid with the error to return (design §3.2, the table's rows in
// order).
func Inspect(line []byte) Incoming {
	trimmed := bytes.TrimSpace(line)
	if !json.Valid(trimmed) { // row 1
		return Incoming{Kind: KindInvalid, ID: nullID, Problem: problem(mcp.CodeParseError, "parse error")}
	}
	switch trimmed[0] {
	case '[': // row 2
		return Incoming{Kind: KindInvalid, ID: nullID, Problem: problem(mcp.CodeInvalidRequest, "batches are not supported")}
	case '{':
	default: // row 3: not an object
		return Incoming{Kind: KindInvalid, ID: nullID, Problem: problem(mcp.CodeInvalidRequest, "a message must be a JSON object")}
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return Incoming{Kind: KindInvalid, ID: nullID, Problem: problem(mcp.CodeInvalidRequest, "a message must be a JSON object")}
	}

	rawID, hasID := obj["id"]
	validID := hasID && isValidID(rawID)
	replyID := nullID
	if validID {
		replyID = compact(rawID)
	}

	var version string
	if v, ok := obj["jsonrpc"]; !ok || json.Unmarshal(v, &version) != nil || version != "2.0" { // row 3
		return Incoming{Kind: KindInvalid, ID: replyID, Problem: problem(mcp.CodeInvalidRequest, `"jsonrpc" must be "2.0"`)}
	}

	rawMethod, hasMethod := obj["method"]
	if hasMethod {
		var method string
		if json.Unmarshal(rawMethod, &method) != nil { // row 3a
			if !hasID {
				// A notification gets no answer, not even an error: drop it.
				return Incoming{Kind: KindNotification}
			}
			return Incoming{Kind: KindInvalid, ID: replyID, Problem: problem(mcp.CodeInvalidRequest, `"method" must be a string`)}
		}
		if !hasID { // row 4
			in := Incoming{Kind: KindNotification, Method: method}
			if p, ok := obj["params"]; ok && isObject(p) {
				in.Params = p
				in.Meta, _ = readMeta(p)
			}
			return in
		}
		if !validID { // row 5
			return Incoming{Kind: KindInvalid, ID: nullID, Problem: problem(mcp.CodeInvalidRequest, `"id" must be a string or an integer`)}
		}
		// row 6: a request.
		in := Incoming{Kind: KindRequest, ID: replyID, Method: method}
		if p, ok := obj["params"]; ok {
			if !isObject(p) {
				if method == "initialize" {
					// Broken params on initialize get the latest legacy
					// version (design §3.3-4), not an error.
					return in
				}
				return Incoming{Kind: KindInvalid, ID: replyID, Problem: problem(mcp.CodeInvalidParams, `"params" must be an object`)}
			}
			in.Params = p
			meta, ok := readMeta(p)
			if !ok {
				if method == "initialize" {
					return in
				}
				return Incoming{Kind: KindInvalid, ID: replyID, Problem: problem(mcp.CodeInvalidParams, `"_meta" must be an object`)}
			}
			in.Meta = meta
			in.Modern, in.Version = modernMeta(meta)
		}
		return in
	}

	_, hasResult := obj["result"]
	_, hasError := obj["error"]
	if hasResult || hasError { // row 7
		id := json.RawMessage(nil)
		if hasID {
			id = compact(rawID)
		}
		return Incoming{Kind: KindResponse, ID: id}
	}
	return Incoming{Kind: KindInvalid, ID: replyID, Problem: problem(mcp.CodeInvalidRequest, "not a request, a notification or a response")} // row 8
}

// readMeta returns params._meta. ok is false when _meta is present and not an
// object.
func readMeta(params json.RawMessage) (map[string]json.RawMessage, bool) {
	var p struct {
		Meta json.RawMessage `json:"_meta"`
	}
	if json.Unmarshal(params, &p) != nil || p.Meta == nil {
		return nil, true
	}
	if !isObject(p.Meta) {
		return nil, false
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(p.Meta, &m) != nil {
		return nil, false
	}
	return m, true
}

// modernMeta reports whether meta holds a modern request key, and the version
// when protocolVersion is a string (design §3.2, architecture decision 2).
func modernMeta(meta map[string]json.RawMessage) (bool, string) {
	modern := false
	for _, k := range []string{mcp.MetaProtocolVersion, mcp.MetaClientCapabilities, mcp.MetaClientInfo, mcp.MetaLogLevel} {
		if _, ok := meta[k]; ok {
			modern = true
		}
	}
	var v string
	if raw, ok := meta[mcp.MetaProtocolVersion]; ok {
		_ = json.Unmarshal(raw, &v)
	}
	return modern, v
}

func isObject(raw json.RawMessage) bool {
	t := bytes.TrimSpace(raw)
	return len(t) > 0 && t[0] == '{'
}

// isValidID reports whether raw is a string or an integer (spec Messages:
// string or integer, never null).
func isValidID(raw json.RawMessage) bool {
	t := bytes.TrimSpace(raw)
	if len(t) == 0 {
		return false
	}
	switch {
	case t[0] == '"':
		var s string
		return json.Unmarshal(t, &s) == nil
	case t[0] == '-' || (t[0] >= '0' && t[0] <= '9'):
		return !bytes.ContainsAny(t, ".eE")
	}
	return false
}

func compact(raw json.RawMessage) json.RawMessage {
	var b bytes.Buffer
	if json.Compact(&b, raw) != nil {
		return raw
	}
	return b.Bytes()
}

// ErrorReply builds the one-line JSON-RPC error response for id. A nil or
// empty id becomes null.
func ErrorReply(id json.RawMessage, e *mcp.Error) []byte {
	if len(id) == 0 {
		id = nullID
	}
	b, err := jsonw.Marshal(struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Error   *mcp.Error      `json:"error"`
	}{"2.0", id, e})
	if err != nil {
		// Only an invalid id or Data can fail; fall back to the plainest form.
		b, _ = jsonw.Marshal(struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id"`
			Error   *mcp.Error      `json:"error"`
		}{"2.0", nullID, &mcp.Error{Code: e.Code, Message: e.Message}})
	}
	return b
}

// resultReply builds a one-line JSON-RPC result response.
func resultReply(id json.RawMessage, result json.RawMessage) []byte {
	b, err := jsonw.Marshal(struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Result  json.RawMessage `json:"result"`
	}{"2.0", id, result})
	if err != nil {
		return ErrorReply(id, problem(mcp.CodeInternalError, "internal error"))
	}
	return b
}
