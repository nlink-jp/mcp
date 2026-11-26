package server

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/nlink-jp/mcp"
)

// One case per row of the design §3.2 table, plus the params/_meta rules.
func TestInspect(t *testing.T) {
	cases := []struct {
		name   string
		line   string
		kind   Kind
		code   int    // for KindInvalid
		id     string // compacted id expected ("" = nil)
		method string
		modern bool
	}{
		{"row 1: not JSON", `{"jsonrpc":`, KindInvalid, -32700, "null", "", false},
		{"row 1: empty", ``, KindInvalid, -32700, "null", "", false},
		{"row 2: batch", `[{"jsonrpc":"2.0","id":1,"method":"ping"}]`, KindInvalid, -32600, "null", "", false},
		{"row 3: not an object", `"hello"`, KindInvalid, -32600, "null", "", false},
		{"row 3: jsonrpc missing, id kept", `{"id":7,"method":"ping"}`, KindInvalid, -32600, "7", "", false},
		{"row 3: jsonrpc 1.0", `{"jsonrpc":"1.0","id":"a","method":"ping"}`, KindInvalid, -32600, `"a"`, "", false},
		{"row 3a: method not a string", `{"jsonrpc":"2.0","id":3,"method":5}`, KindInvalid, -32600, "3", "", false},
		{"row 3a: notification with a bad method is dropped", `{"jsonrpc":"2.0","method":5}`, KindNotification, 0, "", "", false},
		{"row 4: notification", `{"jsonrpc":"2.0","method":"notifications/initialized"}`, KindNotification, 0, "", "notifications/initialized", false},
		{"row 5: null id", `{"jsonrpc":"2.0","id":null,"method":"ping"}`, KindInvalid, -32600, "null", "", false},
		{"row 5: fractional id", `{"jsonrpc":"2.0","id":1.5,"method":"ping"}`, KindInvalid, -32600, "null", "", false},
		{"row 5: boolean id", `{"jsonrpc":"2.0","id":true,"method":"ping"}`, KindInvalid, -32600, "null", "", false},
		{"row 6: request, integer id", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, KindRequest, 0, "1", "tools/list", false},
		{"row 6: request, string id", `{"jsonrpc":"2.0","id":"x-1","method":"tools/list"}`, KindRequest, 0, `"x-1"`, "tools/list", false},
		{"row 6: request, negative id", `{"jsonrpc":"2.0","id":-4,"method":"ping"}`, KindRequest, 0, "-4", "ping", false},
		{"row 7: response", `{"jsonrpc":"2.0","id":9,"result":{}}`, KindResponse, 0, "9", "", false},
		{"row 7: error response", `{"jsonrpc":"2.0","id":9,"error":{"code":1,"message":"x"}}`, KindResponse, 0, "9", "", false},
		{"row 8: neither", `{"jsonrpc":"2.0","id":2}`, KindInvalid, -32600, "2", "", false},
		{"params not an object", `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":[1]}`, KindInvalid, -32602, "1", "", false},
		{"params null", `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":null}`, KindInvalid, -32602, "1", "", false},
		{"initialize is exempt from the params check", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":null}`, KindRequest, 0, "1", "initialize", false},
		{"_meta not an object", `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{"_meta":3}}`, KindInvalid, -32602, "1", "", false},
		{"modern by protocolVersion", `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}}`, KindRequest, 0, "1", "tools/list", true},
		{"modern by clientCapabilities alone", `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{"_meta":{"io.modelcontextprotocol/clientCapabilities":{}}}}`, KindRequest, 0, "1", "tools/list", true},
		{"modern by logLevel alone", `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{"_meta":{"io.modelcontextprotocol/logLevel":"info"}}}`, KindRequest, 0, "1", "tools/list", true},
		{"other _meta keys are not modern", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"_meta":{"jp.nlink/work_dir":"/tmp"}}}`, KindRequest, 0, "1", "tools/call", false},
		{"white space around the line", "  {\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"ping\"}\t", KindRequest, 0, "1", "ping", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := Inspect([]byte(c.line))
			if in.Kind != c.kind {
				t.Fatalf("kind = %v, want %v (problem %+v)", in.Kind, c.kind, in.Problem)
			}
			if c.kind == KindInvalid {
				if in.Problem == nil || in.Problem.Code != c.code {
					t.Fatalf("problem = %+v, want code %d", in.Problem, c.code)
				}
			}
			if got := string(in.ID); got != c.id {
				t.Errorf("id = %q, want %q", got, c.id)
			}
			if in.Method != c.method && c.kind != KindInvalid {
				t.Errorf("method = %q, want %q", in.Method, c.method)
			}
			if in.Modern != c.modern {
				t.Errorf("modern = %v, want %v", in.Modern, c.modern)
			}
		})
	}
}

func TestInspectVersion(t *testing.T) {
	in := Inspect([]byte(`{"jsonrpc":"2.0","id":1,"method":"x","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}}`))
	if in.Version != "2026-07-28" {
		t.Errorf("version = %q", in.Version)
	}
	in = Inspect([]byte(`{"jsonrpc":"2.0","id":1,"method":"x","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":5}}}`))
	if !in.Modern || in.Version != "" {
		t.Errorf("modern %v version %q", in.Modern, in.Version)
	}
}

func TestErrorReply(t *testing.T) {
	got := string(ErrorReply(json.RawMessage(`7`), &mcp.Error{Code: -32601, Message: "m"}))
	if got != `{"jsonrpc":"2.0","id":7,"error":{"code":-32601,"message":"m"}}` {
		t.Errorf("got %s", got)
	}
	got = string(ErrorReply(nil, &mcp.Error{Code: -32700, Message: "p"}))
	if got != `{"jsonrpc":"2.0","id":null,"error":{"code":-32700,"message":"p"}}` {
		t.Errorf("got %s", got)
	}
}

func TestClip(t *testing.T) {
	if got := clip("a\nb\x00c"); got != "a?b?c" {
		t.Errorf("got %q", got)
	}
	long := strings.Repeat("é", 100) // 200 bytes
	got := clip(long)
	if len(got) > maxEcho || !strings.HasPrefix(long, got) {
		t.Errorf("clip cut %d bytes wrongly", len(got))
	}
}

// FuzzInspect: never panics; KindInvalid always carries a Problem; the error
// reply is one line of valid JSON (design §3.2).
func FuzzInspect(f *testing.F) {
	for _, s := range []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","id":"a","method":"tools/call","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}},"name":"x"}}`,
		`[1,2]`, `null`, `{"id":{}}`, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, line []byte) {
		in := Inspect(line)
		if in.Kind == KindInvalid {
			if in.Problem == nil {
				t.Fatal("invalid without a problem")
			}
			r := ErrorReply(in.ID, in.Problem)
			if !json.Valid(r) || bytes.ContainsAny(r, "\n") {
				t.Fatalf("bad reply %q", r)
			}
		}
	})
}
