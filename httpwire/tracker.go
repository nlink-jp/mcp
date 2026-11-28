package httpwire

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"sync"

	"github.com/nlink-jp/mcp/internal/jsonw"
)

// Rejection is a tool removed from a tools/list result, and why.
type Rejection struct {
	Tool   string
	Reason string
}

const (
	maxPending      = 1024
	maxTrackedTools = 5000
)

type pendingReq struct {
	method string
	modern bool
	cursor bool
}

// Tracker is the state of a relay's upstream face (design §5.4): the ids of
// outgoing requests, the legacy version negotiated by initialize, and the
// marks of the tools a modern tools/list returned. It is safe for concurrent
// use.
type Tracker struct {
	mu            sync.Mutex
	pending       map[string]pendingReq
	order         []string // insertion order, for evicting the oldest
	legacyVersion string
	marks         map[string][]Mark
}

// NewTracker returns an empty Tracker.
func NewTracker() *Tracker {
	return &Tracker{pending: map[string]pendingReq{}, marks: map[string][]Mark{}}
}

// LegacyVersion is the version the latest initialize result named.
func (t *Tracker) LegacyVersion() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.legacyVersion
}

// IsEraProbe reports whether the remembered request with this id is the
// modern era probe (server/discover), so a relay can tell a legacy upstream's
// refusal of the probe from another failure without reading the method
// itself (design §5.4, organization ADR-031 §4). It removes nothing; call it
// before Incoming.
func (t *Tracker) IsEraProbe(id json.RawMessage) bool {
	key := idKey(id)
	t.mu.Lock()
	defer t.mu.Unlock()
	req, ok := t.pending[key]
	return ok && req.method == "server/discover"
}

// Marks implements Schemas.
func (t *Tracker) Marks(tool string) ([]Mark, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	m, ok := t.marks[tool]
	return m, ok
}

// Outgoing remembers an outgoing request and returns the headers to POST it
// with.
func (t *Tracker) Outgoing(body []byte) (http.Header, error) {
	var msg struct {
		ID     json.RawMessage `json:"id"`
		Method *string         `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if !isObject(body) || json.Unmarshal(body, &msg) != nil {
		return nil, errors.New("httpwire: the body is not a JSON-RPC object")
	}
	if msg.Method != nil && len(msg.ID) > 0 && string(msg.ID) != "null" {
		_, modern := modernVersion(msg.Params)
		var p struct {
			Cursor json.RawMessage `json:"cursor"`
		}
		_ = json.Unmarshal(msg.Params, &p)
		key := idKey(msg.ID)
		t.mu.Lock()
		if _, exists := t.pending[key]; !exists {
			t.order = append(t.order, key)
		}
		t.pending[key] = pendingReq{method: *msg.Method, modern: modern, cursor: p.Cursor != nil}
		for len(t.pending) > maxPending && len(t.order) > 0 {
			delete(t.pending, t.order[0])
			t.order = t.order[1:]
		}
		t.mu.Unlock()
	}
	return RequestHeaders(body, t.LegacyVersion(), t)
}

// Incoming reads one message from the upstream. An answer to a remembered
// initialize teaches the legacy version; an answer to a remembered modern
// tools/list has its tools with invalid marks removed (returned as
// rejections) and the marks of the rest remembered. Anything else is
// returned unchanged.
func (t *Tracker) Incoming(body []byte) ([]byte, []Rejection, error) {
	var msg map[string]json.RawMessage
	if !isObject(body) || json.Unmarshal(body, &msg) != nil {
		return body, nil, nil
	}
	id, hasID := msg["id"]
	_, hasMethod := msg["method"]
	result, hasResult := msg["result"]
	_, hasError := msg["error"]
	if !hasID || hasMethod || (!hasResult && !hasError) {
		return body, nil, nil
	}
	key := idKey(id)
	t.mu.Lock()
	req, ok := t.pending[key]
	if ok {
		delete(t.pending, key)
		for i, k := range t.order {
			if k == key {
				t.order = append(t.order[:i], t.order[i+1:]...)
				break
			}
		}
	}
	t.mu.Unlock()
	if !ok || !hasResult {
		return body, nil, nil
	}
	switch {
	case req.method == "initialize":
		var r struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if json.Unmarshal(result, &r) == nil && r.ProtocolVersion != "" {
			t.mu.Lock()
			t.legacyVersion = r.ProtocolVersion
			t.mu.Unlock()
		}
		return body, nil, nil
	case req.method == "tools/list" && req.modern:
		return t.filterTools(body, msg, result, !req.cursor)
	}
	return body, nil, nil
}

func (t *Tracker) filterTools(body []byte, msg map[string]json.RawMessage, result json.RawMessage, firstPage bool) ([]byte, []Rejection, error) {
	var res map[string]json.RawMessage
	if !isObject(result) || json.Unmarshal(result, &res) != nil {
		return body, nil, nil
	}
	var tools []json.RawMessage
	if json.Unmarshal(res["tools"], &tools) != nil {
		return body, nil, nil
	}
	t.mu.Lock()
	if firstPage {
		t.marks = map[string][]Mark{}
	}
	tracked := len(t.marks)
	t.mu.Unlock()

	kept := make([]json.RawMessage, 0, len(tools))
	var rejected []Rejection
	learned := map[string][]Mark{}
	for _, raw := range tools {
		var def struct {
			Name        string          `json:"name"`
			InputSchema json.RawMessage `json:"inputSchema"`
		}
		_ = json.Unmarshal(raw, &def)
		if tracked+len(learned) >= maxTrackedTools {
			rejected = append(rejected, Rejection{Tool: def.Name, Reason: "limit"})
			continue
		}
		var marks []Mark
		if isObject(def.InputSchema) {
			m, err := ValidateMarks(def.InputSchema)
			if err != nil {
				rejected = append(rejected, Rejection{Tool: def.Name, Reason: err.Error()})
				continue
			}
			marks = m
		}
		learned[def.Name] = marks
		kept = append(kept, raw)
	}
	t.mu.Lock()
	for name, m := range learned {
		t.marks[name] = m
	}
	t.mu.Unlock()
	if len(rejected) == 0 {
		return body, nil, nil
	}
	k, err := jsonw.Marshal(kept)
	if err != nil {
		return nil, nil, err
	}
	res["tools"] = k
	r, err := jsonw.Marshal(res)
	if err != nil {
		return nil, nil, err
	}
	msg["result"] = r
	out, err := jsonw.Marshal(msg)
	return out, rejected, err
}

func idKey(id json.RawMessage) string {
	var b bytes.Buffer
	if json.Compact(&b, id) != nil {
		return string(id)
	}
	return b.String()
}
