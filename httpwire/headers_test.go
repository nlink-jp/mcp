package httpwire

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
)

const modernMeta = `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}`

type staticSchemas map[string][]Mark

func (s staticSchemas) Marks(tool string) ([]Mark, bool) { m, ok := s[tool]; return m, ok }

// Oracle: the two examples of spec streamable-http §Standard Request Headers
// and §Custom Headers from Tool Parameters.
func TestRequestHeadersSpecExamples(t *testing.T) {
	h, err := RequestHeaders([]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{`+modernMeta+`,"name":"execute_sql","arguments":{"region":"us-west1","query":"SELECT * FROM users"}}}`),
		"", staticSchemas{"execute_sql": {{Path: []string{"region"}, Header: "Region"}}})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"MCP-Protocol-Version": "2026-07-28", "Mcp-Method": "tools/call", "Mcp-Name": "execute_sql", "Mcp-Param-Region": "us-west1"}
	for k, v := range want {
		if h.Get(k) != v {
			t.Errorf("%s = %q, want %q", k, h.Get(k), v)
		}
	}
	if len(h) != 4 {
		t.Errorf("headers %v", h)
	}
	h, err = RequestHeaders([]byte(`{"jsonrpc":"2.0","id":2,"method":"resources/read","params":{"uri":"file:///projects/myapp/config.json",`+modernMeta+`}}`), "", nil)
	if err != nil || h.Get("Mcp-Name") != "file:///projects/myapp/config.json" || h.Get("Mcp-Method") != "resources/read" {
		t.Errorf("%v %v", h, err)
	}
}

func TestRequestHeadersLegacy(t *testing.T) {
	h, err := RequestHeaders([]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`), "2025-06-18", nil)
	if err != nil || h.Get("MCP-Protocol-Version") != "2025-06-18" || len(h) != 1 {
		t.Errorf("%v %v", h, err)
	}
	h, _ = RequestHeaders([]byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`), "2025-06-18", nil)
	if len(h) != 0 {
		t.Errorf("initialize got %v", h)
	}
	h, _ = RequestHeaders([]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`), "", nil)
	if len(h) != 0 {
		t.Errorf("before negotiation got %v", h)
	}
	h, _ = RequestHeaders([]byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`), "2025-11-25", nil)
	if h.Get("MCP-Protocol-Version") != "2025-11-25" {
		t.Errorf("notification got %v", h)
	}
}

func TestRequestHeadersParamValues(t *testing.T) {
	marks := staticSchemas{"t": {
		{Path: []string{"s"}, Header: "S"},
		{Path: []string{"n"}, Header: "N"},
		{Path: []string{"b"}, Header: "B"},
		{Path: []string{"o", "inner"}, Header: "Inner"},
		{Path: []string{"missing"}, Header: "Missing"},
		{Path: []string{"nul"}, Header: "Nul"},
	}}
	h, err := RequestHeaders([]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{`+modernMeta+`,"name":"t","arguments":{"s":"Hello, 世界","n":42,"b":false,"o":{"inner":"x"},"nul":null}}}`), "", marks)
	if err != nil {
		t.Fatal(err)
	}
	if h.Get("Mcp-Param-S") != "=?base64?SGVsbG8sIOS4lueVjA==?=" || h.Get("Mcp-Param-N") != "42" || h.Get("Mcp-Param-B") != "false" || h.Get("Mcp-Param-Inner") != "x" {
		t.Errorf("%v", h)
	}
	if _, ok := h["Mcp-Param-Missing"]; ok {
		t.Error("absent value sent a header")
	}
	if _, ok := h["Mcp-Param-Nul"]; ok {
		t.Error("null value sent a header")
	}
	_, err = RequestHeaders([]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{`+modernMeta+`,"name":"t","arguments":{"n":1.5}}}`), "", marks)
	if !errors.Is(err, ErrUnmirrorable) {
		t.Errorf("fraction: %v", err)
	}
	h, _ = RequestHeaders([]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{`+modernMeta+`,"name":"bad name\n","arguments":{}}}`), "", nil)
	if h.Get("Mcp-Name") != EncodeValue("bad name\n") {
		t.Errorf("unsafe name not encoded: %v", h)
	}
}

func TestRequestHeadersErrors(t *testing.T) {
	for _, body := range []string{
		`[]`, `not json`,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{` + modernMeta + `}}`,     // no name
		`{"jsonrpc":"2.0","id":1,"method":"resources/read","params":{` + modernMeta + `}}`, // no uri
		`{"jsonrpc":"2.0","id":1,"method":"a\nb","params":{` + modernMeta + `}}`,           // unsafe method
	} {
		if _, err := RequestHeaders([]byte(body), "", nil); err == nil {
			t.Errorf("accepted %s", body)
		}
	}
}

func TestTrackerLearnsTheLegacyVersion(t *testing.T) {
	tr := NewTracker()
	h, _ := tr.Outgoing([]byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`))
	if len(h) != 0 {
		t.Errorf("initialize headers %v", h)
	}
	out, _, _ := tr.Incoming([]byte(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-06-18"}}`))
	if !strings.Contains(string(out), "2025-06-18") || tr.LegacyVersion() != "2025-06-18" {
		t.Errorf("version %q", tr.LegacyVersion())
	}
	h, _ = tr.Outgoing([]byte(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`))
	if h.Get("MCP-Protocol-Version") != "2025-06-18" {
		t.Errorf("headers %v", h)
	}
}

// Design §5.4 (ADR-031 §4): a relay learns that the request a legacy upstream
// refused was the era probe without reading the method itself.
func TestTrackerIsEraProbe(t *testing.T) {
	tr := NewTracker()
	_, _ = tr.Outgoing([]byte(`{"jsonrpc":"2.0","id":"p","method":"server/discover","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}}`))
	_, _ = tr.Outgoing([]byte(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`))
	if !tr.IsEraProbe(json.RawMessage(`"p"`)) {
		t.Error("the probe's id is not the probe")
	}
	if !tr.IsEraProbe(json.RawMessage(` "p" `)) {
		t.Error("the probe's id with spaces is not the probe")
	}
	if tr.IsEraProbe(json.RawMessage(`2`)) {
		t.Error("tools/list is the probe")
	}
	if tr.IsEraProbe(json.RawMessage(`99`)) || tr.IsEraProbe(nil) {
		t.Error("an unknown id is the probe")
	}
	if !tr.IsEraProbe(json.RawMessage(`"p"`)) {
		t.Error("IsEraProbe removed what it read")
	}
	_, _, _ = tr.Incoming([]byte(`{"jsonrpc":"2.0","id":"p","error":{"code":-32601,"message":"nf"}}`))
	if tr.IsEraProbe(json.RawMessage(`"p"`)) {
		t.Error("still the probe after Incoming removed it")
	}
}

func TestTrackerFiltersAndRemembersMarks(t *testing.T) {
	tr := NewTracker()
	tr.Outgoing([]byte(`{"jsonrpc":"2.0","id":"l1","method":"tools/list","params":{` + modernMeta + `}}`))
	out, rej, err := tr.Incoming([]byte(`{"jsonrpc":"2.0","id":"l1","result":{"resultType":"complete","ttlMs":5,"cacheScope":"public","tools":[
		{"name":"good","inputSchema":{"type":"object","properties":{"owner":{"type":"string","x-mcp-header":"Owner"}}}},
		{"name":"bad","inputSchema":{"type":"object","properties":{"n":{"type":"number","x-mcp-header":"N"}}}},
		{"name":"plain","inputSchema":{"type":"object"}}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(rej) != 1 || rej[0].Tool != "bad" {
		t.Errorf("rejected %v", rej)
	}
	var m struct {
		Result struct {
			Tools      []struct{ Name string } `json:"tools"`
			TTLMs      int                     `json:"ttlMs"`
			CacheScope string                  `json:"cacheScope"`
			ResultType string                  `json:"resultType"`
		} `json:"result"`
	}
	_ = json.Unmarshal(out, &m)
	if len(m.Result.Tools) != 2 || m.Result.Tools[0].Name != "good" || m.Result.Tools[1].Name != "plain" || m.Result.TTLMs != 5 || m.Result.CacheScope != "public" || m.Result.ResultType != "complete" {
		t.Errorf("filtered result %s", out)
	}
	// Without a rejection the body is returned byte for byte.
	tr.Outgoing([]byte(`{"jsonrpc":"2.0","id":"l2","method":"tools/list","params":{` + modernMeta + `}}`))
	clean := `{"jsonrpc":"2.0","id":"l2","result":{"tools":[{"name":"good","inputSchema":{"type":"object","properties":{"owner":{"type":"string","x-mcp-header":"Owner"}}}}],"resultType":"complete"}}`
	if out, rej, _ := tr.Incoming([]byte(clean)); string(out) != clean || len(rej) != 0 {
		t.Errorf("clean result changed: %s", out)
	}
	h, err := tr.Outgoing([]byte(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{` + modernMeta + `,"name":"good","arguments":{"owner":"nlink-jp"}}}`))
	if err != nil || h.Get("Mcp-Param-Owner") != "nlink-jp" {
		t.Errorf("%v %v", h, err)
	}

	// A next page adds; a fresh first page replaces.
	tr.Outgoing([]byte(`{"jsonrpc":"2.0","id":4,"method":"tools/list","params":{"cursor":"c",` + modernMeta + `}}`))
	tr.Incoming([]byte(`{"jsonrpc":"2.0","id":4,"result":{"tools":[{"name":"p2","inputSchema":{"type":"object","properties":{"r":{"type":"string","x-mcp-header":"R"}}}}]}}`))
	if _, ok := tr.Marks("good"); !ok {
		t.Error("a next page dropped earlier marks")
	}
	if _, ok := tr.Marks("p2"); !ok {
		t.Error("a next page was not learned")
	}
	tr.Outgoing([]byte(`{"jsonrpc":"2.0","id":5,"method":"tools/list","params":{` + modernMeta + `}}`))
	tr.Incoming([]byte(`{"jsonrpc":"2.0","id":5,"result":{"tools":[]}}`))
	if _, ok := tr.Marks("good"); ok {
		t.Error("a first page did not replace the marks")
	}
}

// Design §1: a tools/list rebuilt after a rejection keeps the other tools'
// text as it came.
func TestTrackerRebuildKeepsHTMLCharacters(t *testing.T) {
	tr := NewTracker()
	_, _ = tr.Outgoing([]byte(`{"jsonrpc":"2.0","id":"l1","method":"tools/list","params":{` + modernMeta + `}}`))
	out, rej, err := tr.Incoming([]byte(`{"jsonrpc":"2.0","id":"l1","result":{"tools":[
		{"name":"bad","inputSchema":{"type":"object","properties":{"n":{"type":"number","x-mcp-header":"N"}}}},
		{"name":"kept","description":"a<b & c>d","inputSchema":{"type":"object"}}]}}`))
	if err != nil || len(rej) != 1 {
		t.Fatalf("rejected %v, err %v", rej, err)
	}
	if !strings.Contains(string(out), `"description":"a<b & c>d"`) {
		t.Errorf("rebuilt %s", out)
	}
}

func TestTrackerLeavesLegacyToolsListAlone(t *testing.T) {
	tr := NewTracker()
	tr.Outgoing([]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	in := `{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"bad","inputSchema":{"type":"object","properties":{"n":{"type":"number","x-mcp-header":"N"}}}}]}}`
	out, rej, _ := tr.Incoming([]byte(in))
	if string(out) != in || len(rej) != 0 {
		t.Errorf("legacy result changed: %s %v", out, rej)
	}
}

func TestTrackerLimit(t *testing.T) {
	tr := NewTracker()
	var b strings.Builder
	b.WriteString(`{"jsonrpc":"2.0","id":1,"result":{"tools":[`)
	for i := 0; i < maxTrackedTools+3; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(`{"name":"t` + itoa(i) + `","inputSchema":{"type":"object"}}`)
	}
	b.WriteString(`]}}`)
	tr.Outgoing([]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{` + modernMeta + `}}`))
	_, rej, err := tr.Incoming([]byte(b.String()))
	if err != nil || len(rej) != 3 || rej[0].Reason != "limit" {
		t.Errorf("rejected %d, err %v", len(rej), err)
	}
}

func itoa(i int) string { b, _ := json.Marshal(i); return string(b) }

func TestTrackerPendingEvictsTheOldest(t *testing.T) {
	tr := NewTracker()
	for i := 0; i < maxPending+10; i++ {
		tr.Outgoing([]byte(`{"jsonrpc":"2.0","id":` + itoa(i) + `,"method":"initialize"}`))
	}
	tr.Incoming([]byte(`{"jsonrpc":"2.0","id":0,"result":{"protocolVersion":"x-old"}}`))
	if tr.LegacyVersion() != "" {
		t.Error("an evicted id was still answered")
	}
	tr.Incoming([]byte(`{"jsonrpc":"2.0","id":` + itoa(maxPending+9) + `,"result":{"protocolVersion":"2025-11-25"}}`))
	if tr.LegacyVersion() != "2025-11-25" {
		t.Error("a recent id was evicted")
	}
	tr.mu.Lock()
	n := len(tr.pending)
	tr.mu.Unlock()
	if n > maxPending {
		t.Errorf("pending grew to %d", n)
	}
}

func TestTrackerConcurrent(t *testing.T) {
	tr := NewTracker()
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			tr.Outgoing([]byte(`{"jsonrpc":"2.0","id":` + itoa(i) + `,"method":"tools/list","params":{` + modernMeta + `}}`))
			tr.Incoming([]byte(`{"jsonrpc":"2.0","id":` + itoa(i) + `,"result":{"tools":[{"name":"a","inputSchema":{"type":"object"}}]}}`))
		}(i)
	}
	wg.Wait()
}
