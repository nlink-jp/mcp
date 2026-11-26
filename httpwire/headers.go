package httpwire

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// Header names (spec streamable-http §Request Metadata). net/http stores them
// in canonical form; header names are case-insensitive.
const (
	HeaderProtocolVersion = "MCP-Protocol-Version"
	HeaderMethod          = "Mcp-Method"
	HeaderName            = "Mcp-Name"
	HeaderParamPrefix     = "Mcp-Param-"
)

const metaProtocolVersion = "io.modelcontextprotocol/protocolVersion"

// Schemas gives the marks of a tool, when known.
type Schemas interface {
	Marks(tool string) ([]Mark, bool)
}

// RequestHeaders derives the headers for one POSTed message (design §5.3).
// A modern message (params._meta carries a protocolVersion string) gets
// MCP-Protocol-Version, Mcp-Method, Mcp-Name where required, and the
// Mcp-Param-* headers for the tool's marks. Anything else gets only
// MCP-Protocol-Version with legacyVersion, when that is known. s may be nil.
func RequestHeaders(body []byte, legacyVersion string, s Schemas) (http.Header, error) {
	if !isObject(body) {
		return nil, errors.New("httpwire: the body is not a JSON object")
	}
	var msg struct {
		Method *string         `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal(body, &msg); err != nil {
		return nil, fmt.Errorf("httpwire: the body: %w", err)
	}
	h := http.Header{}
	version, modern := modernVersion(msg.Params)
	if !modern || msg.Method == nil {
		if legacyVersion != "" && !(msg.Method != nil && *msg.Method == "initialize") {
			if !headerSafe(legacyVersion) {
				return nil, errors.New("httpwire: the negotiated version is not header-safe")
			}
			h.Set(HeaderProtocolVersion, legacyVersion)
		}
		return h, nil
	}
	method := *msg.Method
	if !headerSafe(version) {
		return nil, errors.New("httpwire: the protocol version is not header-safe")
	}
	if !headerSafe(method) {
		return nil, errors.New("httpwire: the method is not header-safe")
	}
	h.Set(HeaderProtocolVersion, version)
	h.Set(HeaderMethod, method)

	var p struct {
		Name      *string         `json:"name"`
		URI       *string         `json:"uri"`
		Arguments json.RawMessage `json:"arguments"`
	}
	_ = json.Unmarshal(msg.Params, &p)
	switch method {
	case "tools/call", "prompts/get":
		if p.Name == nil {
			return nil, fmt.Errorf("httpwire: %s without params.name", clip(method))
		}
		h.Set(HeaderName, EncodeValue(*p.Name))
	case "resources/read":
		if p.URI == nil {
			return nil, errors.New("httpwire: resources/read without params.uri")
		}
		h.Set(HeaderName, EncodeValue(*p.URI))
	}
	if method != "tools/call" || s == nil {
		return h, nil
	}
	marks, ok := s.Marks(*p.Name)
	if !ok {
		return h, nil
	}
	for _, m := range marks {
		v, found := valueAt(p.Arguments, m.Path)
		if !found {
			continue
		}
		str, present, err := ParamValue(v)
		if err != nil {
			return nil, fmt.Errorf("httpwire: argument %s of %s: %w", clip(strings.Join(m.Path, "/")), clip(*p.Name), err)
		}
		if present {
			h.Set(HeaderParamPrefix+m.Header, EncodeValue(str))
		}
	}
	return h, nil
}

// modernVersion returns params._meta's protocolVersion when it is a string.
func modernVersion(params json.RawMessage) (string, bool) {
	if !isObject(params) {
		return "", false
	}
	var p struct {
		Meta map[string]json.RawMessage `json:"_meta"`
	}
	if json.Unmarshal(params, &p) != nil {
		return "", false
	}
	raw, ok := p.Meta[metaProtocolVersion]
	if !ok {
		return "", false
	}
	var v string
	if json.Unmarshal(raw, &v) != nil {
		return "", false
	}
	return v, true
}

// valueAt reads the value at a chain of object keys.
func valueAt(args json.RawMessage, path []string) (json.RawMessage, bool) {
	cur := args
	for _, k := range path {
		if !isObject(cur) {
			return nil, false
		}
		var m map[string]json.RawMessage
		if json.Unmarshal(cur, &m) != nil {
			return nil, false
		}
		next, ok := m[k]
		if !ok {
			return nil, false
		}
		cur = next
	}
	return bytes.TrimSpace(cur), true
}
