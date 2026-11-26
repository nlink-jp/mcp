// Package probe holds the probe servers and probe clients of ADR-030 §7
// (design §6): three servers (legacy, dual-era, modern only) and three
// clients (legacy only, dual-era, modern only), and Expect, the outcome the
// specification's compatibility matrix gives for each pairing.
//
// The probes are written straight from the MCP specification text
// (2026-07-28 and 2025-11-25) and use no other package of this module — not
// even its version constants — so that the module is never checked against
// itself (architecture §4 decision 7).
package probe

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"sync"
	"time"
)

// ServerKind is the era a probe server speaks.
type ServerKind int

const (
	ServerLegacy ServerKind = iota
	ServerDual
	ServerModernOnly
)

func (k ServerKind) String() string {
	if k < 0 || k > ServerModernOnly {
		return "unknown"
	}
	return [...]string{"legacy", "dual", "modern"}[k]
}

// Versions, spelled out from the specification text.
const (
	modernVersion = "2026-07-28"
	latestLegacy  = "2025-11-25"
	keyVersion    = "io.modelcontextprotocol/protocolVersion"
	keyCaps       = "io.modelcontextprotocol/clientCapabilities"
	keyServerInfo = "io.modelcontextprotocol/serverInfo"
)

var legacyVersions = []string{"2025-11-25", "2025-06-18", "2024-11-05"}

// ServerOptions configure a probe server.
type ServerOptions struct {
	// UnknownBeforeInit is how ServerLegacy answers an unknown method
	// (server/discover included): "method-not-found" (default, -32601),
	// "invalid-params" (-32602) or "silent" (no answer).
	UnknownBeforeInit string
	// Log receives one JSON line per line received or written; nil records
	// nothing.
	Log io.Writer
}

// recorder writes the probe's line log.
type recorder struct {
	mu sync.Mutex
	w  io.Writer
}

func (r *recorder) record(dir, line string) {
	if r == nil || r.w == nil {
		return
	}
	b, _ := json.Marshal(struct {
		T    string `json:"t"`
		Dir  string `json:"dir"`
		Line string `json:"line"`
	}{time.Now().UTC().Format(time.RFC3339Nano), dir, line})
	r.mu.Lock()
	defer r.mu.Unlock()
	_, _ = r.w.Write(append(b, '\n'))
}

var echoTool = json.RawMessage(`{"name":"probe_echo","description":"Returns its text argument.","inputSchema":{"type":"object","properties":{"text":{"type":"string"}}}}`)

type request struct {
	ID     json.RawMessage `json:"id"`
	Method *string         `json:"method"`
	Params json.RawMessage `json:"params"`
}

// Serve runs a probe server of the given kind on in and out until in ends or
// ctx is cancelled.
func Serve(ctx context.Context, kind ServerKind, in io.Reader, out io.Writer, opts ServerOptions) error {
	rec := &recorder{w: opts.Log}
	var wmu sync.Mutex
	write := func(v any) {
		b, err := json.Marshal(v)
		if err != nil {
			return
		}
		rec.record("out", string(b))
		wmu.Lock()
		defer wmu.Unlock()
		_, _ = out.Write(append(b, '\n'))
	}
	s := &probeServer{kind: kind, opts: opts, write: write}

	lines := make(chan string)
	errc := make(chan error, 1)
	go func() {
		sc := bufio.NewScanner(in)
		sc.Buffer(make([]byte, 64<<10), 16<<20)
		for sc.Scan() {
			select {
			case lines <- sc.Text():
			case <-ctx.Done():
				return
			}
		}
		errc <- sc.Err()
	}()
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-errc:
			return err
		case line := <-lines:
			rec.record("in", line)
			s.handle(line)
		}
	}
}

type probeServer struct {
	kind  ServerKind
	opts  ServerOptions
	write func(any)
}

func result(id json.RawMessage, v any) map[string]any {
	return map[string]any{"jsonrpc": "2.0", "id": id, "result": v}
}

func rpcErr(id json.RawMessage, code int, msg string, data any) map[string]any {
	e := map[string]any{"code": code, "message": msg}
	if data != nil {
		e["data"] = data
	}
	return map[string]any{"jsonrpc": "2.0", "id": id, "error": e}
}

func (s *probeServer) handle(line string) {
	var r request
	if json.Unmarshal([]byte(line), &r) != nil || r.Method == nil || len(r.ID) == 0 {
		return // notifications and anything unreadable get no answer
	}
	meta := readMeta(r.Params)
	_, modern := meta[keyVersion]
	if _, caps := meta[keyCaps]; caps {
		modern = true
	}
	method := *r.Method
	switch s.kind {
	case ServerLegacy:
		s.legacy(r, method)
	case ServerDual:
		if method == "initialize" {
			s.write(result(r.ID, initializeResult(r.Params, "probe-dual")))
		} else if modern {
			s.modern(r, method, meta, "probe-dual")
		} else {
			s.legacyServing(r, method)
		}
	case ServerModernOnly:
		switch {
		case method == "initialize":
			// Spec versioning: a modern-only server SHOULD name the versions
			// it supports in its answer to initialize.
			s.write(rpcErr(r.ID, -32602, "initialize is not supported; this server speaks only "+modernVersion,
				map[string]any{"supported": []string{modernVersion}}))
		case !modern:
			s.write(rpcErr(r.ID, -32602, "missing "+keyVersion+" in _meta", nil))
		default:
			s.modern(r, method, meta, "probe-modern")
		}
	}
}

func (s *probeServer) legacy(r request, method string) {
	switch method {
	case "initialize":
		s.write(result(r.ID, initializeResult(r.Params, "probe-legacy")))
	case "ping", "tools/list", "tools/call":
		// A lenient legacy server: it answers even before initialize (spec
		// versioning, the Modern × Legacy note).
		s.legacyServing(r, method)
	default:
		switch s.opts.UnknownBeforeInit {
		case "silent":
		case "invalid-params":
			s.write(rpcErr(r.ID, -32602, "invalid params", nil))
		default:
			s.write(rpcErr(r.ID, -32601, "method not found", nil))
		}
	}
}

func (s *probeServer) legacyServing(r request, method string) {
	switch method {
	case "ping":
		s.write(result(r.ID, map[string]any{}))
	case "tools/list":
		s.write(result(r.ID, map[string]any{"tools": []json.RawMessage{echoTool}}))
	case "tools/call":
		if res, ok := echo(r.Params); ok {
			s.write(result(r.ID, res))
		} else {
			s.write(rpcErr(r.ID, -32602, "unknown tool", nil))
		}
	case "server/discover":
		s.write(rpcErr(r.ID, -32602, "server/discover needs "+keyVersion+" in _meta", nil))
	default:
		s.write(rpcErr(r.ID, -32601, "method not found", nil))
	}
}

func (s *probeServer) modern(r request, method string, meta map[string]json.RawMessage, name string) {
	var v string
	if json.Unmarshal(meta[keyVersion], &v) != nil {
		s.write(rpcErr(r.ID, -32602, "missing or invalid "+keyVersion, nil))
		return
	}
	if v != modernVersion {
		s.write(rpcErr(r.ID, -32022, "Unsupported protocol version",
			map[string]any{"supported": []string{modernVersion}, "requested": v}))
		return
	}
	if raw, ok := meta[keyCaps]; !ok || len(raw) == 0 || raw[0] != '{' {
		s.write(rpcErr(r.ID, -32602, "missing "+keyCaps, nil))
		return
	}
	serverMeta := map[string]any{keyServerInfo: map[string]string{"name": name, "version": "0"}}
	switch method {
	case "server/discover":
		s.write(result(r.ID, map[string]any{"resultType": "complete", "supportedVersions": []string{modernVersion},
			"capabilities": map[string]any{"tools": map[string]any{}}, "ttlMs": 0, "cacheScope": "public", "_meta": serverMeta}))
	case "tools/list":
		s.write(result(r.ID, map[string]any{"resultType": "complete", "tools": []json.RawMessage{echoTool},
			"ttlMs": 0, "cacheScope": "public", "_meta": serverMeta}))
	case "tools/call":
		res, ok := echo(r.Params)
		if !ok {
			s.write(rpcErr(r.ID, -32602, "unknown tool", nil))
			return
		}
		res["resultType"] = "complete"
		res["_meta"] = serverMeta
		s.write(result(r.ID, res))
	default: // ping included: removed in 2026-07-28
		s.write(rpcErr(r.ID, -32601, "method not found", nil))
	}
}

func initializeResult(params json.RawMessage, name string) map[string]any {
	var p struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	_ = json.Unmarshal(params, &p)
	version := latestLegacy
	for _, v := range legacyVersions {
		if v == p.ProtocolVersion {
			version = v
		}
	}
	return map[string]any{"protocolVersion": version, "capabilities": map[string]any{"tools": map[string]any{}},
		"serverInfo": map[string]string{"name": name, "version": "0"}}
}

func echo(params json.RawMessage) (map[string]any, bool) {
	var p struct {
		Name      string `json:"name"`
		Arguments struct {
			Text string `json:"text"`
		} `json:"arguments"`
	}
	if json.Unmarshal(params, &p) != nil || p.Name != "probe_echo" {
		return nil, false
	}
	return map[string]any{"content": []map[string]string{{"type": "text", "text": p.Arguments.Text}}}, true
}

func readMeta(params json.RawMessage) map[string]json.RawMessage {
	var p struct {
		Meta map[string]json.RawMessage `json:"_meta"`
	}
	_ = json.Unmarshal(params, &p)
	return p.Meta
}
