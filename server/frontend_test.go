package server

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/nlink-jp/mcp"
)

const modernMetaJSON = `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{},"io.modelcontextprotocol/clientInfo":{"name":"t","version":"1"}}`

func newFrontend(t *testing.T) *Frontend {
	t.Helper()
	f, err := NewFrontend(Info{Server: mcp.Implementation{Name: "srv", Version: "1.2.3"}, Instructions: "use it"})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

type answer struct {
	ID     json.RawMessage `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *mcp.Error      `json:"error"`
}

func decode(t *testing.T, reply []byte) answer {
	t.Helper()
	var a answer
	if err := json.Unmarshal(reply, &a); err != nil {
		t.Fatalf("reply %q: %v", reply, err)
	}
	return a
}

func route(t *testing.T, f *Frontend, line string) (Incoming, []byte, bool) {
	t.Helper()
	return f.Route(Inspect([]byte(line)))
}

func mustCode(t *testing.T, reply []byte, code int) answer {
	t.Helper()
	if reply == nil {
		t.Fatalf("no reply, want error %d", code)
	}
	a := decode(t, reply)
	if a.Error == nil || a.Error.Code != code {
		t.Fatalf("reply %s, want error %d", reply, code)
	}
	return a
}

func initializeLine(version string) string {
	return `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":` + version + `,"capabilities":{},"clientInfo":{"name":"c","version":"1"}}}`
}

// Design §3.3-4: the legacy version rule (ADR-030 §3; knowledge: no echo).
func TestRouteInitializeVersionRule(t *testing.T) {
	cases := []struct{ requested, want string }{
		{`"2025-11-25"`, "2025-11-25"},
		{`"2025-06-18"`, "2025-06-18"},
		{`"2024-11-05"`, "2024-11-05"},
		{`"2025-03-26"`, "2025-11-25"}, // not offered
		{`"2026-07-28"`, "2025-11-25"}, // modern is not an initialize version
		{`"1900-01-01"`, "2025-11-25"},
		{`""`, "2025-11-25"},
		{`5`, "2025-11-25"},
	}
	for _, c := range cases {
		f := newFrontend(t)
		_, reply, mine := route(t, f, initializeLine(c.requested))
		if mine {
			t.Fatal("initialize handed to the caller")
		}
		var res struct {
			ProtocolVersion string             `json:"protocolVersion"`
			ServerInfo      mcp.Implementation `json:"serverInfo"`
			Instructions    string             `json:"instructions"`
			Capabilities    json.RawMessage    `json:"capabilities"`
			ResultType      *string            `json:"resultType"`
		}
		if err := json.Unmarshal(decode(t, reply).Result, &res); err != nil {
			t.Fatal(err)
		}
		if res.ProtocolVersion != c.want {
			t.Errorf("requested %s: answered %q, want %q", c.requested, res.ProtocolVersion, c.want)
		}
		if res.ServerInfo.Name != "srv" || res.Instructions != "use it" || string(res.Capabilities) != `{"tools":{}}` || res.ResultType != nil {
			t.Errorf("initialize result shape: %s", decode(t, reply).Result)
		}
		if ok, v := f.Initialized(); !ok || v != c.want {
			t.Errorf("Initialized() = %v %q", ok, v)
		}
	}
}

func TestRouteInitializeBrokenParams(t *testing.T) {
	for _, params := range []string{`null`, `[1]`, `"x"`, `{"protocolVersion":{}}`} {
		f := newFrontend(t)
		_, reply, _ := route(t, f, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":`+params+`}`)
		a := decode(t, reply)
		if a.Error != nil || !strings.Contains(string(a.Result), `"protocolVersion":"2025-11-25"`) {
			t.Errorf("params %s: %s", params, reply)
		}
	}
	f := newFrontend(t)
	_, reply, _ := route(t, f, `{"jsonrpc":"2.0","id":1,"method":"initialize"}`)
	if !strings.Contains(string(reply), `"protocolVersion":"2025-11-25"`) {
		t.Errorf("no params: %s", reply)
	}
}

func TestRouteSecondInitializeOverwrites(t *testing.T) {
	f := newFrontend(t)
	route(t, f, initializeLine(`"2025-06-18"`))
	route(t, f, initializeLine(`"2024-11-05"`))
	if _, v := f.Initialized(); v != "2024-11-05" {
		t.Errorf("version %q", v)
	}
}

func TestRouteInitializeWithModernMetaIsLegacy(t *testing.T) {
	f := newFrontend(t)
	_, reply, _ := route(t, f, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18",`+modernMetaJSON+`}}`)
	if !strings.Contains(string(reply), `"protocolVersion":"2025-06-18"`) {
		t.Errorf("got %s", reply)
	}
}

// Design §3.3-5: modern requests.
func TestRouteModern(t *testing.T) {
	f := newFrontend(t)
	cases := []struct {
		name string
		meta string
		code int // 0 = handed to the caller
	}{
		{"no protocolVersion", `"_meta":{"io.modelcontextprotocol/clientCapabilities":{}}`, -32602},
		{"protocolVersion not a string", `"_meta":{"io.modelcontextprotocol/protocolVersion":1,"io.modelcontextprotocol/clientCapabilities":{}}`, -32602},
		{"unsupported version", `"_meta":{"io.modelcontextprotocol/protocolVersion":"2099-01-01","io.modelcontextprotocol/clientCapabilities":{}}`, -32022},
		// F6: the version is checked before the other fields.
		{"unsupported version and no capabilities", `"_meta":{"io.modelcontextprotocol/protocolVersion":"2099-01-01"}`, -32022},
		{"no clientCapabilities", `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}`, -32602},
		{"clientCapabilities not an object", `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":[]}`, -32602},
		{"clientInfo not an object", `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{},"io.modelcontextprotocol/clientInfo":"x"}`, -32602},
		{"valid", modernMetaJSON, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out, reply, mine := route(t, f, `{"jsonrpc":"2.0","id":5,"method":"tools/list","params":{`+c.meta+`}}`)
			if c.code == 0 {
				if !mine || reply != nil || out.Version != "2026-07-28" {
					t.Fatalf("mine %v reply %s version %q", mine, reply, out.Version)
				}
				return
			}
			if mine {
				t.Fatal("handed to the caller")
			}
			mustCode(t, reply, c.code)
		})
	}
}

// Spec Versioning §Protocol Version Negotiation: the -32022 data.
func TestRouteUnsupportedVersionData(t *testing.T) {
	f := newFrontend(t)
	long := strings.Repeat("9", 500)
	_, reply, _ := route(t, f, `{"jsonrpc":"2.0","id":5,"method":"tools/list","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"`+long+`","io.modelcontextprotocol/clientCapabilities":{}}}}`)
	a := mustCode(t, reply, -32022)
	var data struct {
		Supported []string `json:"supported"`
		Requested string   `json:"requested"`
	}
	if err := json.Unmarshal(a.Error.Data, &data); err != nil {
		t.Fatal(err)
	}
	if len(data.Supported) != 1 || data.Supported[0] != "2026-07-28" {
		t.Errorf("supported %v", data.Supported)
	}
	if len(data.Requested) != maxEcho {
		t.Errorf("requested not clipped: %d bytes", len(data.Requested))
	}
}

func TestRouteDiscover(t *testing.T) {
	f := newFrontend(t)
	_, reply, mine := route(t, f, `{"jsonrpc":"2.0","id":"d","method":"server/discover","params":{`+modernMetaJSON+`}}`)
	if mine {
		t.Fatal("discover handed to the caller")
	}
	a := decode(t, reply)
	var res struct {
		ResultType        string                     `json:"resultType"`
		SupportedVersions []string                   `json:"supportedVersions"`
		Capabilities      json.RawMessage            `json:"capabilities"`
		Instructions      string                     `json:"instructions"`
		TTLMs             *int64                     `json:"ttlMs"`
		CacheScope        string                     `json:"cacheScope"`
		Meta              map[string]json.RawMessage `json:"_meta"`
	}
	if err := json.Unmarshal(a.Result, &res); err != nil {
		t.Fatal(err)
	}
	if string(a.ID) != `"d"` || res.ResultType != "complete" || len(res.SupportedVersions) != 1 || res.SupportedVersions[0] != "2026-07-28" ||
		string(res.Capabilities) != `{"tools":{}}` || res.Instructions != "use it" || res.TTLMs == nil || *res.TTLMs != 300000 ||
		res.CacheScope != "private" || string(res.Meta[mcp.MetaServerInfo]) != `{"name":"srv","version":"1.2.3"}` {
		t.Errorf("discover result: %s", a.Result)
	}
}

func TestRouteModernPingIsRemoved(t *testing.T) {
	_, reply, _ := route(t, newFrontend(t), `{"jsonrpc":"2.0","id":1,"method":"ping","params":{`+modernMetaJSON+`}}`)
	mustCode(t, reply, -32601)
}

// Design §3.3-6: legacy requests.
func TestRouteLegacy(t *testing.T) {
	f := newFrontend(t)
	// 6.1: ping before initialize.
	_, reply, _ := route(t, f, `{"jsonrpc":"2.0","id":1,"method":"ping"}`)
	if a := decode(t, reply); a.Error != nil || string(a.Result) != `{}` {
		t.Errorf("ping: %s", reply)
	}
	// 6.2: discover without modern _meta.
	_, reply, _ = route(t, f, `{"jsonrpc":"2.0","id":2,"method":"server/discover"}`)
	mustCode(t, reply, -32602)
	// 6.3: before initialize.
	_, reply, mine := route(t, f, `{"jsonrpc":"2.0","id":3,"method":"tools/list"}`)
	if mine {
		t.Fatal("handed to the caller before initialize")
	}
	mustCode(t, reply, -32602)
	// 6.4: after initialize.
	route(t, f, initializeLine(`"2025-06-18"`))
	out, reply, mine := route(t, f, `{"jsonrpc":"2.0","id":4,"method":"tools/list"}`)
	if !mine || reply != nil || out.Version != "2025-06-18" {
		t.Errorf("mine %v reply %s version %q", mine, reply, out.Version)
	}
	// 6.1: ping after initialize.
	_, reply, _ = route(t, f, `{"jsonrpc":"2.0","id":5,"method":"ping"}`)
	if string(decode(t, reply).Result) != `{}` {
		t.Errorf("ping after initialize: %s", reply)
	}
}

// Spec Versioning: a dual-era server MAY serve both eras on one process.
func TestRouteBothErasInterleaved(t *testing.T) {
	f := newFrontend(t)
	route(t, f, initializeLine(`"2025-11-25"`))
	for i := 0; i < 3; i++ {
		out, _, mine := route(t, f, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
		if !mine || out.Modern || out.Version != "2025-11-25" {
			t.Fatalf("legacy: %+v", out)
		}
		out, _, mine = route(t, f, `{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{`+modernMetaJSON+`}}`)
		if !mine || !out.Modern || out.Version != "2026-07-28" {
			t.Fatalf("modern: %+v", out)
		}
	}
}

func TestRouteNotificationsAndResponses(t *testing.T) {
	f := newFrontend(t)
	if _, reply, mine := route(t, f, `{"jsonrpc":"2.0","method":"notifications/initialized"}`); reply != nil || mine {
		t.Error("initialized notification")
	}
	if _, reply, mine := route(t, f, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`); reply != nil || !mine {
		t.Error("cancelled notification must be the caller's")
	}
	if _, reply, mine := route(t, f, `{"jsonrpc":"2.0","method":"notifications/roots/list_changed"}`); reply != nil || mine {
		t.Error("unknown notification must be dropped")
	}
	if _, reply, mine := route(t, f, `{"jsonrpc":"2.0","id":3,"result":{}}`); reply != nil || mine {
		t.Error("a response must be dropped")
	}
	_, reply, _ := route(t, f, `not json`)
	mustCode(t, reply, -32700)
}

func TestInfoNormalization(t *testing.T) {
	if _, err := NewFrontend(Info{TTLMillis: -1}); err == nil {
		t.Error("negative TTL accepted")
	}
	if _, err := NewFrontend(Info{CacheScope: "shared"}); err == nil {
		t.Error("bad cache scope accepted")
	}
	if _, err := NewFrontend(Info{Capabilities: json.RawMessage(`[]`)}); err == nil {
		t.Error("non-object capabilities accepted")
	}
	f, err := NewFrontend(Info{})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.SetInfo(Info{TTLMillis: 5, CacheScope: "public", Capabilities: json.RawMessage(`{"tools":{},"x":{}}`)}); err != nil {
		t.Fatal(err)
	}
	_, reply, _ := route(t, f, `{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{`+modernMetaJSON+`}}`)
	r := string(decode(t, reply).Result)
	if !strings.Contains(r, `"ttlMs":5`) || !strings.Contains(r, `"cacheScope":"public"`) || !strings.Contains(r, `"x":{}`) {
		t.Errorf("SetInfo not used: %s", r)
	}
	if err := f.SetInfo(Info{TTLMillis: -3}); err == nil {
		t.Error("SetInfo accepted a negative TTL")
	}
}

// Design §3.4.
func TestShapeResult(t *testing.T) {
	info := Info{Server: mcp.Implementation{Name: "s", Version: "2"}}
	modern := Incoming{Modern: true}
	legacy := Incoming{}

	got, err := ShapeResult(legacy, info, json.RawMessage(`{ "content": [] }`))
	if err != nil || string(got) != `{"content":[]}` {
		t.Errorf("legacy: %s %v", got, err)
	}
	got, err = ShapeResult(modern, info, json.RawMessage(`{"content":[]}`))
	if err != nil || string(got) != `{"_meta":{"io.modelcontextprotocol/serverInfo":{"name":"s","version":"2"}},"content":[],"resultType":"complete"}` {
		t.Errorf("modern: %s %v", got, err)
	}
	got, err = ShapeResult(modern, info, json.RawMessage(`{"content":[],"_meta":{"k":1}}`))
	if err != nil || !strings.Contains(string(got), `"k":1`) || !strings.Contains(string(got), mcp.MetaServerInfo) {
		t.Errorf("modern with _meta: %s %v", got, err)
	}
	if _, err := ShapeResult(modern, info, json.RawMessage(`{"resultType":"complete"}`)); err == nil {
		t.Error("an existing resultType was accepted")
	}
	if _, err := ShapeResult(modern, info, json.RawMessage(`[]`)); err == nil {
		t.Error("a non-object result was accepted")
	}
	if _, err := ShapeResult(modern, info, json.RawMessage(`{"_meta":2}`)); err == nil {
		t.Error("a non-object _meta was accepted")
	}
}
