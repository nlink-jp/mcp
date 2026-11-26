package mcp_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nlink-jp/mcp"
	"github.com/nlink-jp/mcp/client"
	"github.com/nlink-jp/mcp/httpwire"
)

// httpConn fits an HTTP upstream to client.Conn the way design §5.5
// describes a relay doing it: Send POSTs with Tracker.Outgoing's headers, and
// the answer goes through Classify and Tracker.Incoming to Recv.
type httpConn struct {
	tracker  *httpwire.Tracker
	upstream func(h http.Header, body []byte) (status int, ctype string, answer []byte)
	recv     chan []byte
	mu       sync.Mutex
	seen     []http.Header
}

func newHTTPConn(up func(h http.Header, body []byte) (int, string, []byte)) *httpConn {
	return &httpConn{tracker: httpwire.NewTracker(), upstream: up, recv: make(chan []byte, 16)}
}

func (c *httpConn) Send(_ context.Context, msg []byte) error {
	h, err := c.tracker.Outgoing(msg)
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.seen = append(c.seen, h)
	c.mu.Unlock()
	var m struct{ ID json.RawMessage }
	_ = json.Unmarshal(msg, &m)
	status, ctype, answer := c.upstream(h, msg)
	o := httpwire.Classify(m.ID, status, ctype, answer)
	switch o.Kind {
	case httpwire.Deliver, httpwire.Synthesized:
		out, _, err := c.tracker.Incoming(o.Body)
		if err != nil {
			return err
		}
		c.recv <- out
	}
	return nil
}

func (c *httpConn) Recv() ([]byte, error) { return <-c.recv, nil }
func (c *httpConn) Close() error          { return nil }

func rpcResult(body []byte, result string) []byte {
	var m struct{ ID json.RawMessage }
	_ = json.Unmarshal(body, &m)
	return []byte(`{"jsonrpc":"2.0","id":` + string(m.ID) + `,"result":` + result + `}`)
}

func method(body []byte) string {
	var m struct{ Method string }
	_ = json.Unmarshal(body, &m)
	return m.Method
}

// Spec Versioning §Compatibility Matrix, Dual-era × Legacy on HTTP: the
// modern request gets a 4xx without a recognized modern error, and the
// client falls back.
func TestHTTPLegacyUpstreamFallsBack(t *testing.T) {
	conn := newHTTPConn(func(h http.Header, body []byte) (int, string, []byte) {
		switch method(body) {
		case "server/discover":
			return 400, "text/plain", []byte("Bad Request: no session")
		case "initialize":
			return 200, "application/json", rpcResult(body, `{"protocolVersion":"2025-06-18","capabilities":{"tools":{}},"serverInfo":{"name":"up","version":"1"}}`)
		case "notifications/initialized":
			return 202, "", nil
		case "tools/list":
			if h.Get("MCP-Protocol-Version") != "2025-06-18" {
				return 400, "", nil
			}
			return 200, "application/json", rpcResult(body, `{"tools":[]}`)
		}
		return 404, "", nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := client.Open(ctx, conn, client.Options{Client: mcp.Implementation{Name: "relay-inspect", Version: "0"}})
	if err != nil {
		t.Fatal(err)
	}
	if c.Era() != mcp.EraLegacy || c.Version() != "2025-06-18" {
		t.Fatalf("era %v version %q", c.Era(), c.Version())
	}
	if _, err := c.ListTools(ctx); err != nil {
		t.Errorf("tools/list with the negotiated version header: %v", err)
	}
}

// A modern upstream that validates the headers (spec streamable-http §Server
// Validation), and marks a tool parameter with x-mcp-header.
func TestHTTPModernUpstreamWithMarks(t *testing.T) {
	conn := newHTTPConn(func(h http.Header, body []byte) (int, string, []byte) {
		m := method(body)
		if h.Get("Mcp-Method") != m || h.Get("MCP-Protocol-Version") != "2026-07-28" {
			return 400, "application/json", []byte(`{"jsonrpc":"2.0","id":null,"error":{"code":-32020,"message":"header mismatch"}}`)
		}
		switch m {
		case "server/discover":
			return 200, "application/json", rpcResult(body, `{"resultType":"complete","supportedVersions":["2026-07-28"],"capabilities":{"tools":{}},"ttlMs":0,"cacheScope":"public"}`)
		case "tools/list":
			return 200, "application/json", rpcResult(body, `{"resultType":"complete","ttlMs":0,"cacheScope":"public","tools":[
				{"name":"get_repo","inputSchema":{"type":"object","properties":{"owner":{"type":"string","x-mcp-header":"Owner"}}}},
				{"name":"broken","inputSchema":{"type":"object","properties":{"n":{"type":"number","x-mcp-header":"N"}}}}]}`)
		case "tools/call":
			var p struct {
				Params struct {
					Name      string
					Arguments struct{ Owner string }
				}
			}
			_ = json.Unmarshal(body, &p)
			if h.Get("Mcp-Name") != p.Params.Name || h.Get("Mcp-Param-Owner") != p.Params.Arguments.Owner {
				return 400, "application/json", []byte(`{"jsonrpc":"2.0","id":null,"error":{"code":-32020,"message":"param mismatch"}}`)
			}
			return 200, "application/json", rpcResult(body, `{"resultType":"complete","content":[{"type":"text","text":"ok"}]}`)
		}
		return 404, "application/json", []byte(`{"jsonrpc":"2.0","id":null,"error":{"code":-32601,"message":"nf"}}`)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := client.Open(ctx, conn, client.Options{Client: mcp.Implementation{Name: "relay-inspect", Version: "0"}})
	if err != nil {
		t.Fatal(err)
	}
	if c.Era() != mcp.EraModern {
		t.Fatalf("era %v", c.Era())
	}
	l, err := c.ListTools(ctx)
	if err != nil || len(l.Tools) != 1 || l.Tools[0].Name != "get_repo" {
		t.Fatalf("the tool with an invalid mark was not dropped: %+v %v", l, err)
	}
	r, err := c.CallTool(ctx, "get_repo", map[string]any{"owner": "nlink-jp"}, nil)
	if err != nil || len(r.Content) != 1 || !strings.Contains(string(r.Content[0]), "ok") {
		t.Fatalf("%+v %v", r, err)
	}
}
