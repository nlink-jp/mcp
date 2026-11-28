package client

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nlink-jp/mcp"
)

// msg is a message the fake server received.
type msg struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Raw    string          `json:"-"`
}

func (m msg) meta() map[string]json.RawMessage {
	var p struct {
		Meta map[string]json.RawMessage `json:"_meta"`
	}
	_ = json.Unmarshal(m.Params, &p)
	return p.Meta
}

// fake is a scripted server over pipes. handle returns the lines to write
// for each message received (nil for none).
type fake struct {
	t        *testing.T
	stdinR   *io.PipeReader // the server's stdin
	stdinW   *io.PipeWriter
	stdoutR  *io.PipeReader // the server's stdout
	stdoutW  *io.PipeWriter
	mu       sync.Mutex
	received []msg
	aborted  atomic.Int32
}

func newFake(t *testing.T, read bool, handle func(f *fake, m msg) []string) *fake {
	t.Helper()
	f := &fake{t: t}
	f.stdinR, f.stdinW = io.Pipe()
	f.stdoutR, f.stdoutW = io.Pipe()
	if read {
		go func() {
			sc := bufio.NewScanner(f.stdinR)
			sc.Buffer(make([]byte, 1<<20), 1<<24)
			for sc.Scan() {
				var m msg
				_ = json.Unmarshal(sc.Bytes(), &m)
				m.Raw = sc.Text()
				f.mu.Lock()
				f.received = append(f.received, m)
				f.mu.Unlock()
				for _, l := range handle(f, m) {
					if _, err := io.WriteString(f.stdoutW, l+"\n"); err != nil {
						return
					}
				}
			}
		}()
	}
	t.Cleanup(f.kill)
	return f
}

// kill models killing the process: both pipes close.
func (f *fake) kill() {
	f.aborted.Add(1)
	f.stdinR.CloseWithError(errors.New("process killed"))
	f.stdoutW.Close()
}

func (f *fake) write(line string) { _, _ = io.WriteString(f.stdoutW, line+"\n") }

func (f *fake) methods() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, m := range f.received {
		out = append(out, m.Method)
	}
	return out
}

func (f *fake) last(method string) (msg, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.received) - 1; i >= 0; i-- {
		if f.received[i].Method == method {
			return f.received[i], true
		}
	}
	return msg{}, false
}

func (f *fake) conn(t *testing.T) Conn {
	t.Helper()
	c, err := NewLineConn(f.stdoutR, f.stdinW, f.kill, LineOptions{MaxLine: 1 << 16})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func result(id json.RawMessage, res string) string {
	return `{"jsonrpc":"2.0","id":` + string(id) + `,"result":` + res + `}`
}

func rpcError(id json.RawMessage, code int, data string) string {
	d := ""
	if data != "" {
		d = `,"data":` + data
	}
	return `{"jsonrpc":"2.0","id":` + string(id) + `,"error":{"code":` + itoa(code) + `,"message":"m"` + d + `}}`
}

func itoa(i int) string { b, _ := json.Marshal(i); return string(b) }

const discoverOK = `{"resultType":"complete","supportedVersions":["2026-07-28"],"capabilities":{"tools":{}},"instructions":"hi","ttlMs":1,"cacheScope":"private","_meta":{"io.modelcontextprotocol/serverInfo":{"name":"srv","version":"9"}}}`
const initOK = `{"protocolVersion":"2025-11-25","capabilities":{"tools":{}},"serverInfo":{"name":"old","version":"1"},"instructions":"legacy"}`

// legacyFake answers discover with probeAnswer (or nothing), and initialize.
func legacyFake(t *testing.T, probeAnswer func(id json.RawMessage) []string, initResult string) *fake {
	return newFake(t, true, func(f *fake, m msg) []string {
		switch m.Method {
		case "server/discover":
			return probeAnswer(m.ID)
		case "initialize":
			return []string{result(m.ID, initResult)}
		case "tools/list":
			return []string{result(m.ID, `{"tools":[]}`)}
		}
		return nil
	})
}

var testOpts = Options{Client: mcp.Implementation{Name: "cli", Version: "1"}, ProbeTimeout: 300 * time.Millisecond}

func open(t *testing.T, f *fake, opts Options) (*Client, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return Open(ctx, f.conn(t), opts)
}

// Design §4.2 table, row 1.
func TestOpenModern(t *testing.T) {
	f := newFake(t, true, func(f *fake, m msg) []string {
		if m.Method == "server/discover" {
			return []string{result(m.ID, discoverOK)}
		}
		return nil
	})
	c, err := open(t, f, testOpts)
	if err != nil {
		t.Fatal(err)
	}
	if c.Era() != mcp.EraModern || c.Version() != "2026-07-28" || c.Server().Name != "srv" || c.Instructions() != "hi" || string(c.Capabilities()) != `{"tools":{}}` {
		t.Errorf("era %v version %q server %+v", c.Era(), c.Version(), c.Server())
	}
	probe, _ := f.last("server/discover")
	meta := probe.meta()
	if string(meta[mcp.MetaProtocolVersion]) != `"2026-07-28"` || string(meta[mcp.MetaClientCapabilities]) != `{}` || !strings.Contains(string(meta[mcp.MetaClientInfo]), `"cli"`) {
		t.Errorf("probe _meta: %v", meta)
	}
	if got := f.methods(); len(got) != 1 {
		t.Errorf("sent %v, want only the probe", got)
	}
}

// Rows 3 and 4 (spec stdio §Backward Compatibility: not keyed to one code).
func TestOpenFallsBackToLegacy(t *testing.T) {
	cases := map[string]func(id json.RawMessage) []string{
		"-32601":                  func(id json.RawMessage) []string { return []string{rpcError(id, -32601, "")} },
		"-32602":                  func(id json.RawMessage) []string { return []string{rpcError(id, -32602, "")} },
		"-32000":                  func(id json.RawMessage) []string { return []string{rpcError(id, -32000, "")} },
		"undefined reserved code": func(id json.RawMessage) []string { return []string{rpcError(id, -32050, "")} },
		"silent":                  func(id json.RawMessage) []string { return nil },
		"result without versions": func(id json.RawMessage) []string { return []string{result(id, `{}`)} },
		"versions not strings":    func(id json.RawMessage) []string { return []string{result(id, `{"supportedVersions":[1]}`)} },
		"input_required result": func(id json.RawMessage) []string {
			return []string{result(id, `{"resultType":"input_required","supportedVersions":["2026-07-28"]}`)}
		},
		"only legacy versions": func(id json.RawMessage) []string { return []string{result(id, `{"supportedVersions":["2025-06-18"]}`)} },
	}
	for name, probe := range cases {
		t.Run(name, func(t *testing.T) {
			f := legacyFake(t, probe, initOK)
			c, err := open(t, f, testOpts)
			if err != nil {
				t.Fatal(err)
			}
			if c.Era() != mcp.EraLegacy || c.Version() != "2025-11-25" || c.Server().Name != "old" || c.Instructions() != "legacy" {
				t.Errorf("era %v version %q", c.Era(), c.Version())
			}
			got := strings.Join(f.methods(), ",")
			if !strings.HasPrefix(got, "server/discover,initialize") {
				t.Errorf("sent %s", got)
			}
			waitFor(t, func() bool { return strings.Contains(strings.Join(f.methods(), ","), "notifications/initialized") })
			in, _ := f.last("initialize")
			if !strings.Contains(string(in.Params), `"protocolVersion":"2025-11-25"`) || !strings.Contains(string(in.Params), `"clientInfo":{"name":"cli"`) {
				t.Errorf("initialize params %s", in.Params)
			}
		})
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("condition not met in time")
}

// Row 2.
func TestOpenUnsupportedVersionRetriesWithoutFallback(t *testing.T) {
	var probes atomic.Int32
	f := newFake(t, true, func(f *fake, m msg) []string {
		if m.Method != "server/discover" {
			return nil
		}
		if probes.Add(1) == 1 {
			return []string{rpcError(m.ID, -32022, `{"supported":["2099-01-01","2026-07-28"],"requested":"2026-07-28"}`)}
		}
		return []string{result(m.ID, discoverOK)}
	})
	c, err := open(t, f, testOpts)
	if err != nil {
		t.Fatal(err)
	}
	if c.Era() != mcp.EraModern || probes.Load() != 2 {
		t.Errorf("era %v probes %d", c.Era(), probes.Load())
	}
}

func TestOpenUnsupportedVersionWithNothingInCommon(t *testing.T) {
	f := newFake(t, true, func(f *fake, m msg) []string {
		return []string{rpcError(m.ID, -32022, `{"supported":["2099-01-01","2025-11-25"]}`)}
	})
	if _, err := open(t, f, testOpts); !errors.Is(err, ErrNoCommonVersion) {
		t.Errorf("got %v", err)
	}
	for _, m := range f.methods() {
		if m == "initialize" {
			t.Error("fell back after a modern error")
		}
	}
}

func TestOpenSecondProbeFails(t *testing.T) {
	f := newFake(t, true, func(f *fake, m msg) []string {
		return []string{rpcError(m.ID, -32022, `{"supported":["2026-07-28"]}`)}
	})
	_, err := open(t, f, testOpts)
	var e *mcp.Error
	if !errors.As(err, &e) || e.Code != -32022 || len(f.methods()) != 2 {
		t.Errorf("got %v after %v", err, f.methods())
	}
}

// Recognized modern errors: no fallback.
func TestOpenModernErrorDoesNotFallBack(t *testing.T) {
	for _, code := range []int{-32020, -32021} {
		f := legacyFake(t, func(id json.RawMessage) []string { return []string{rpcError(id, code, "")} }, initOK)
		_, err := open(t, f, testOpts)
		var e *mcp.Error
		if !errors.As(err, &e) || e.Code != code {
			t.Errorf("code %d: got %v", code, err)
		}
		for _, m := range f.methods() {
			if m == "initialize" {
				t.Errorf("code %d: fell back", code)
			}
		}
	}
}

func TestOpenNoCommonVersionInResult(t *testing.T) {
	f := legacyFake(t, func(id json.RawMessage) []string { return []string{result(id, `{"supportedVersions":["2099-01-01"]}`)} }, initOK)
	if _, err := open(t, f, testOpts); !errors.Is(err, ErrNoCommonVersion) {
		t.Errorf("got %v", err)
	}
}

func TestOpenPeerExitsDuringProbe(t *testing.T) {
	f := newFake(t, true, func(f *fake, m msg) []string {
		f.stdoutW.Close()
		return nil
	})
	_, err := open(t, f, testOpts)
	if !errors.Is(err, ErrClosed) {
		t.Errorf("got %v", err)
	}
	for _, m := range f.methods() {
		if m == "initialize" {
			t.Error("fell back after the peer exited")
		}
	}
}

func TestOpenConsumerDeadlineIsNotAProbeTimeout(t *testing.T) {
	f := legacyFake(t, func(json.RawMessage) []string { return nil }, initOK)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := Open(ctx, f.conn(t), Options{ProbeTimeout: 5 * time.Second})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("got %v", err)
	}
}

// Architecture decision 9: any legacy version string is accepted.
func TestOpenAcceptsAnyAnsweredLegacyVersion(t *testing.T) {
	for _, v := range []string{"2025-03-26", "2030-01-01", "2024-11-05"} {
		f := legacyFake(t, func(id json.RawMessage) []string { return []string{rpcError(id, -32601, "")} },
			`{"protocolVersion":"`+v+`","capabilities":{},"serverInfo":{"name":"x","version":"1"}}`)
		c, err := open(t, f, testOpts)
		if err != nil || c.Version() != v {
			t.Errorf("%s: %v %v", v, err, c)
		}
	}
	f := legacyFake(t, func(id json.RawMessage) []string { return []string{rpcError(id, -32601, "")} }, `{"capabilities":{}}`)
	if _, err := open(t, f, testOpts); err == nil {
		t.Error("an initialize result without protocolVersion was accepted")
	}
}

func TestOpenDropsALateProbeAnswer(t *testing.T) {
	f := newFake(t, true, func(f *fake, m msg) []string {
		switch m.Method {
		case "server/discover":
			id := m.ID
			go func() {
				time.Sleep(400 * time.Millisecond) // after ProbeTimeout (300ms)
				f.write(rpcError(id, -32601, ""))
			}()
		case "initialize":
			return []string{result(m.ID, initOK)}
		case "tools/list":
			return []string{result(m.ID, `{"tools":[{"name":"a","inputSchema":{"type":"object"}}]}`)}
		}
		return nil
	})
	c, err := open(t, f, testOpts)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond) // let the late answer arrive
	l, err := c.ListTools(context.Background())
	if err != nil || len(l.Tools) != 1 {
		t.Errorf("%v %v", l, err)
	}
}

// Legacy spec Cancellation: initialize MUST NOT be cancelled.
func TestOpenNeverCancelsInitialize(t *testing.T) {
	f := newFake(t, true, func(f *fake, m msg) []string {
		if m.Method == "server/discover" {
			return []string{rpcError(m.ID, -32601, "")}
		}
		return nil // initialize never answered
	})
	ctx, cancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
	defer cancel()
	o := testOpts
	o.CancelNotice = true
	if _, err := Open(ctx, f.conn(t), o); err == nil {
		t.Fatal("Open succeeded")
	}
	time.Sleep(100 * time.Millisecond)
	for _, m := range f.methods() {
		if m == "notifications/cancelled" {
			t.Error("initialize was cancelled")
		}
	}
}

func modernFake(t *testing.T, handle func(f *fake, m msg) []string) *fake {
	return newFake(t, true, func(f *fake, m msg) []string {
		if m.Method == "server/discover" {
			return []string{result(m.ID, discoverOK)}
		}
		return handle(f, m)
	})
}

func TestCallsCarryTheEraMeta(t *testing.T) {
	f := modernFake(t, func(f *fake, m msg) []string {
		return []string{result(m.ID, `{"resultType":"complete","content":[{"type":"text","text":"ok"}]}`)}
	})
	c, err := open(t, f, testOpts)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.CallTool(context.Background(), "echo", map[string]any{"text": "x"}, map[string]any{"jp.nlink/work_dir": "/w"}); err != nil {
		t.Fatal(err)
	}
	call, _ := f.last("tools/call")
	meta := call.meta()
	if string(meta[mcp.MetaProtocolVersion]) != `"2026-07-28"` || string(meta["jp.nlink/work_dir"]) != `"/w"` || meta[mcp.MetaClientCapabilities] == nil {
		t.Errorf("modern call _meta %v", meta)
	}
	if _, err := c.CallTool(context.Background(), "echo", nil, map[string]any{mcp.MetaProtocolVersion: "x"}); !errors.Is(err, ErrNotSent) {
		t.Errorf("reserved key: %v", err)
	}

	lf2 := newFake(t, true, func(f *fake, m msg) []string {
		switch m.Method {
		case "server/discover":
			return []string{rpcError(m.ID, -32601, "")}
		case "initialize":
			return []string{result(m.ID, initOK)}
		default:
			return []string{result(m.ID, `{"content":[]}`)}
		}
	})
	lc, err := open(t, lf2, testOpts)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lc.CallTool(context.Background(), "echo", nil, map[string]any{"jp.nlink/work_dir": "/w"}); err != nil {
		t.Fatal(err)
	}
	call, _ = lf2.last("tools/call")
	meta = call.meta()
	if len(meta) != 1 || string(meta["jp.nlink/work_dir"]) != `"/w"` || !strings.Contains(string(call.Params), `"arguments":{}`) {
		t.Errorf("legacy call params %s", call.Params)
	}
	if _, err := lc.CallTool(context.Background(), "echo", nil, nil); err != nil {
		t.Fatal(err)
	}
	call, _ = lf2.last("tools/call")
	if strings.Contains(string(call.Params), "_meta") {
		t.Errorf("legacy call without extras carries _meta: %s", call.Params)
	}
}

// Spec Messages §ResultType.
func TestResultType(t *testing.T) {
	answers := map[string]string{
		"absent":         `{"content":[{"type":"text","text":"a"}]}`,
		"complete":       `{"resultType":"complete","content":[]}`,
		"input_required": `{"resultType":"input_required","inputRequests":{}}`,
	}
	var which atomic.Value
	f := modernFake(t, func(f *fake, m msg) []string {
		return []string{result(m.ID, answers[which.Load().(string)])}
	})
	c, err := open(t, f, testOpts)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"absent", "complete"} {
		which.Store(k)
		if _, err := c.CallTool(context.Background(), "x", nil, nil); err != nil {
			t.Errorf("%s: %v", k, err)
		}
	}
	which.Store("input_required")
	if _, err := c.CallTool(context.Background(), "x", nil, nil); !errors.Is(err, ErrUnknownResultType) {
		t.Errorf("input_required: %v", err)
	}
}

func TestCallToolResultAndError(t *testing.T) {
	f := modernFake(t, func(f *fake, m msg) []string {
		if strings.Contains(string(m.Params), `"bad"`) {
			return []string{rpcError(m.ID, -32602, "")}
		}
		return []string{result(m.ID, `{"resultType":"complete","content":[{"type":"image","data":"AA==","mimeType":"image/png"}],"structuredContent":{"k":1},"isError":true}`)}
	})
	c, err := open(t, f, testOpts)
	if err != nil {
		t.Fatal(err)
	}
	r, err := c.CallTool(context.Background(), "good", json.RawMessage(`{"a":1}`), nil)
	if err != nil || !r.IsError || string(r.StructuredContent) != `{"k":1}` || len(r.Content) != 1 || !strings.Contains(string(r.Content[0]), "image/png") {
		t.Errorf("%+v %v", r, err)
	}
	call, _ := f.last("tools/call")
	if !strings.Contains(string(call.Params), `"arguments":{"a":1}`) {
		t.Errorf("raw args: %s", call.Params)
	}
	_, err = c.CallTool(context.Background(), "bad", nil, nil)
	var e *mcp.Error
	if !errors.As(err, &e) || e.Code != -32602 || errors.Is(err, ErrNotSent) {
		t.Errorf("got %v", err)
	}
}

func TestListTools(t *testing.T) {
	pages := map[string]string{
		"":   `{"tools":[{"name":"a","title":"A","description":"d","inputSchema":{"type":"object"}}],"nextCursor":"p2","ttlMs":-5}`,
		"p2": `{"tools":[{"name":"b","inputSchema":{"type":"object"}}]}`,
	}
	f := modernFake(t, func(f *fake, m msg) []string {
		var p struct{ Cursor string }
		_ = json.Unmarshal(m.Params, &p)
		return []string{result(m.ID, pages[p.Cursor])}
	})
	c, err := open(t, f, testOpts)
	if err != nil {
		t.Fatal(err)
	}
	l, err := c.ListTools(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Tools) != 2 || l.Tools[0].Title != "A" || l.Tools[1].Name != "b" || !l.HasTTL || l.TTLMillis != 0 || !strings.Contains(string(l.Tools[0].Raw), `"title":"A"`) {
		t.Errorf("%+v", l)
	}
}

func TestListToolsBounds(t *testing.T) {
	repeat := modernFake(t, func(f *fake, m msg) []string {
		return []string{result(m.ID, `{"tools":[],"nextCursor":"same"}`)}
	})
	c, _ := open(t, repeat, testOpts)
	if _, err := c.ListTools(context.Background()); err == nil || !strings.Contains(err.Error(), "repeated cursor") {
		t.Errorf("repeated cursor: %v", err)
	}
	var n atomic.Int32
	endless := modernFake(t, func(f *fake, m msg) []string {
		return []string{result(m.ID, `{"tools":[],"nextCursor":"c`+itoa(int(n.Add(1)))+`"}`)}
	})
	o := testOpts
	o.MaxToolPages = 3
	c, _ = open(t, endless, o)
	if _, err := c.ListTools(context.Background()); err == nil || !strings.Contains(err.Error(), "pages") {
		t.Errorf("pages: %v", err)
	}
	many := modernFake(t, func(f *fake, m msg) []string {
		return []string{result(m.ID, `{"tools":[{"name":"a"},{"name":"b"},{"name":"c"}]}`)}
	})
	o = testOpts
	o.MaxTools = 2
	c, _ = open(t, many, o)
	if _, err := c.ListTools(context.Background()); err == nil || !strings.Contains(err.Error(), "more than") {
		t.Errorf("tools: %v", err)
	}
}

func TestPendingCallsFailWhenThePeerExits(t *testing.T) {
	f := modernFake(t, func(f *fake, m msg) []string { return nil })
	c, err := open(t, f, testOpts)
	if err != nil {
		t.Fatal(err)
	}
	errs := make(chan error, 3)
	for i := 0; i < 3; i++ {
		go func() {
			_, err := c.CallTool(context.Background(), "x", nil, nil)
			errs <- err
		}()
	}
	waitFor(t, func() bool { return len(f.methods()) == 4 })
	f.stdoutW.Close()
	for i := 0; i < 3; i++ {
		if err := <-errs; !errors.Is(err, ErrClosed) {
			t.Errorf("got %v", err)
		}
	}
	<-c.Done()
	if !errors.Is(c.Err(), ErrClosed) {
		t.Errorf("Err() = %v", c.Err())
	}
}

func TestOverlongLineEndsTheConnection(t *testing.T) {
	f := modernFake(t, func(f *fake, m msg) []string {
		return []string{result(m.ID, `{"content":[{"type":"text","text":"`+strings.Repeat("x", 1<<17)+`"}]}`)}
	})
	c, err := open(t, f, testOpts)
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.CallTool(context.Background(), "x", nil, nil)
	if !errors.Is(err, ErrClosed) || !strings.Contains(err.Error(), "length cap") {
		t.Errorf("got %v", err)
	}
}

// Legacy spec Ping; spec stdio (the client MUST NOT write responses to a
// modern server).
func TestPeerRequests(t *testing.T) {
	lf := newFake(t, true, func(f *fake, m msg) []string {
		switch m.Method {
		case "server/discover":
			return []string{rpcError(m.ID, -32601, "")}
		case "initialize":
			return []string{result(m.ID, initOK)}
		}
		return nil
	})
	if _, err := open(t, lf, testOpts); err != nil {
		t.Fatal(err)
	}
	lf.write(`{"jsonrpc":"2.0","id":"p1","method":"ping"}`)
	lf.write(`{"jsonrpc":"2.0","id":"s1","method":"sampling/createMessage","params":{}}`)
	waitFor(t, func() bool {
		lf.mu.Lock()
		defer lf.mu.Unlock()
		n := 0
		for _, m := range lf.received {
			if string(m.ID) == `"p1"` && strings.Contains(m.Raw, `"result":{}`) {
				n++
			}
			if string(m.ID) == `"s1"` && strings.Contains(m.Raw, `-32601`) {
				n++
			}
		}
		return n == 2
	})

	mf := modernFake(t, func(f *fake, m msg) []string { return nil })
	if _, err := open(t, mf, testOpts); err != nil {
		t.Fatal(err)
	}
	mf.write(`{"jsonrpc":"2.0","id":"p2","method":"ping"}`)
	time.Sleep(150 * time.Millisecond)
	if got := len(mf.methods()); got != 1 {
		t.Errorf("the client wrote to a modern server's request: %d messages", got)
	}
}

// Design §1: the client answers a server's request with the id as it came.
func TestPeerRequestIDKeepsHTMLCharacters(t *testing.T) {
	lf := newFake(t, true, func(f *fake, m msg) []string {
		switch m.Method {
		case "server/discover":
			return []string{rpcError(m.ID, -32601, "")}
		case "initialize":
			return []string{result(m.ID, initOK)}
		}
		return nil
	})
	if _, err := open(t, lf, testOpts); err != nil {
		t.Fatal(err)
	}
	lf.write(`{"jsonrpc":"2.0","id":"p<1&2>","method":"ping"}`)
	lf.write(`{"jsonrpc":"2.0","id":"s<1>","method":"sampling/createMessage","params":{}}`)
	waitFor(t, func() bool {
		lf.mu.Lock()
		defer lf.mu.Unlock()
		n := 0
		for _, m := range lf.received {
			if strings.Contains(m.Raw, `"id":"p<1&2>"`) || strings.Contains(m.Raw, `"id":"s<1>"`) {
				n++
			}
		}
		return n == 2
	})
}

// Knowledge "a synchronous write to a child's stdin is unbounded": a server
// that stops reading must not hold the client past its deadline.
func TestStuckServerDoesNotHoldTheClient(t *testing.T) {
	f := newFake(t, false, nil)
	// Read and answer the opening, then stop reading stdin.
	go func() {
		sc := bufio.NewScanner(f.stdinR)
		for sc.Scan() {
			var m msg
			_ = json.Unmarshal(sc.Bytes(), &m)
			if m.Method == "server/discover" {
				f.write(result(m.ID, discoverOK))
				return // stop reading
			}
		}
	}()
	c, err := open(t, f, testOpts)
	if err != nil {
		t.Fatal(err)
	}
	big := strings.Repeat("z", 1<<20) // larger than the pipe can hold unread
	errs := make(chan error, 2)
	begin := time.Now()
	for i := 0; i < 2; i++ {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
			defer cancel()
			_, err := c.CallTool(ctx, "x", map[string]any{"v": big}, nil)
			errs <- err
		}()
	}
	for i := 0; i < 2; i++ {
		if err := <-errs; !errors.Is(err, ErrNotSent) {
			t.Errorf("got %v", err)
		}
	}
	if d := time.Since(begin); d > 2*time.Second {
		t.Errorf("calls took %v", d)
	}
	if f.aborted.Load() == 0 {
		t.Error("abort was not called")
	}
}

func TestCancelNotice(t *testing.T) {
	f := modernFake(t, func(f *fake, m msg) []string { return nil })
	o := testOpts
	o.CancelNotice = true
	c, err := open(t, f, o)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := c.CallTool(ctx, "x", nil, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("got %v", err)
	}
	waitFor(t, func() bool {
		m, ok := f.last("notifications/cancelled")
		return ok && strings.Contains(string(m.Params), `"requestId":2`) && strings.Contains(string(m.Params), `"timeout"`)
	})

	f2 := modernFake(t, func(f *fake, m msg) []string { return nil })
	c2, _ := open(t, f2, testOpts) // CancelNotice false
	ctx2, cancel2 := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel2()
	_, _ = c2.CallTool(ctx2, "x", nil, nil)
	time.Sleep(100 * time.Millisecond)
	if _, ok := f2.last("notifications/cancelled"); ok {
		t.Error("cancelled sent by default")
	}
}

func TestNewLineConnNeedsAbort(t *testing.T) {
	r, w := io.Pipe()
	defer r.Close()
	if _, err := NewLineConn(r, w, nil, LineOptions{}); err == nil {
		t.Error("nil abort accepted")
	}
}

func TestSendAfterAbortIsNotSent(t *testing.T) {
	r, w := io.Pipe() // nothing reads r
	aborted := 0
	c, _ := NewLineConn(strings.NewReader(""), w, func() { aborted++; r.CloseWithError(errors.New("killed")) }, LineOptions{})
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := c.Send(ctx, []byte(`{}`)); !errors.Is(err, ErrNotSent) {
		t.Fatalf("got %v", err)
	}
	if err := c.Send(context.Background(), []byte(`{}`)); !errors.Is(err, ErrNotSent) {
		t.Errorf("after abort: %v", err)
	}
	if aborted != 1 {
		t.Errorf("abort called %d times", aborted)
	}
}

// Review F3: an answer that arrived before the peer exited is the answer.
func TestAnswerBeforeExitIsNotClosed(t *testing.T) {
	for i := 0; i < 200; i++ {
		f := newFake(t, true, func(f *fake, m msg) []string {
			if m.Method == "server/discover" {
				f.write(result(m.ID, discoverOK))
				f.stdoutW.Close()
			}
			return nil
		})
		if _, err := open(t, f, testOpts); err != nil {
			t.Fatalf("run %d: %v", i, err)
		}
	}
}

// Review F4: ErrClosed wraps its cause.
func TestErrClosedWrapsTheCause(t *testing.T) {
	f := modernFake(t, func(f *fake, m msg) []string {
		return []string{result(m.ID, `{"content":[{"type":"text","text":"`+strings.Repeat("x", 1<<17)+`"}]}`)}
	})
	c, err := open(t, f, testOpts)
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.CallTool(context.Background(), "x", nil, nil)
	if !errors.Is(err, ErrClosed) || !errors.Is(err, ErrLineTooLong) {
		t.Errorf("got %v", err)
	}
}

// Review F8: "supportedVersions": null is not a DiscoverResult.
func TestNullSupportedVersionsFallsBack(t *testing.T) {
	f := legacyFake(t, func(id json.RawMessage) []string { return []string{result(id, `{"supportedVersions":null}`)} }, initOK)
	c, err := open(t, f, testOpts)
	if err != nil || c.Era() != mcp.EraLegacy {
		t.Errorf("%v %v", c, err)
	}
}

// Review F2: a flood of server requests costs bounded goroutines.
func TestPeerRequestFloodIsBounded(t *testing.T) {
	f := newFake(t, false, nil)
	go func() { // answer the opening, then flood without reading stdin
		sc := bufio.NewScanner(f.stdinR)
		for sc.Scan() {
			var m msg
			_ = json.Unmarshal(sc.Bytes(), &m)
			switch m.Method {
			case "server/discover":
				f.write(rpcError(m.ID, -32601, ""))
			case "initialize":
				f.write(result(m.ID, initOK))
			case "notifications/initialized":
				for i := 0; i < 20000; i++ {
					f.write(`{"jsonrpc":"2.0","id":` + itoa(i) + `,"method":"ping"}`)
				}
				return // stop reading
			}
		}
	}()
	before := runtime.NumGoroutine()
	o := testOpts
	o.RefuseTimeout = 2 * time.Second
	if _, err := open(t, f, o); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if n := runtime.NumGoroutine() - before; n > 50 {
		t.Errorf("%d goroutines after the flood", n)
	}
}

// Design §4.6: a second call waiting for the lock returns at its deadline
// with ErrNotSent and without calling abort.
func TestLockWaitReturnsWithoutAbort(t *testing.T) {
	r, w := io.Pipe() // nobody reads r: the first write sticks
	var aborts atomic.Int32
	c, _ := NewLineConn(strings.NewReader(""), w, func() { aborts.Add(1) }, LineOptions{})
	first := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		first <- c.Send(ctx, []byte(`{"a":1}`))
	}()
	time.Sleep(50 * time.Millisecond) // the first write holds the lock
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	err := c.Send(ctx, []byte(`{"b":2}`))
	if !errors.Is(err, ErrNotSent) || !errors.Is(err, context.DeadlineExceeded) || aborts.Load() != 0 {
		t.Errorf("err %v aborts %d", err, aborts.Load())
	}
	r.CloseWithError(errors.New("killed")) // release the first write
	if err := <-first; !errors.Is(err, ErrNotSent) {
		t.Errorf("first: %v", err)
	}
}

// Design §4.4: while the era is not yet known (during Open), a server's ping
// is answered.
func TestPingDuringOpenIsAnswered(t *testing.T) {
	f := newFake(t, true, func(f *fake, m msg) []string {
		switch m.Method {
		case "server/discover":
			return []string{`{"jsonrpc":"2.0","id":"early","method":"ping"}`, result(m.ID, discoverOK)}
		}
		return nil
	})
	if _, err := open(t, f, testOpts); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, m := range f.received {
			if string(m.ID) == `"early"` && strings.Contains(m.Raw, `"result":{}`) {
				return true
			}
		}
		return false
	})
}

// Fix-diff L1 / design §4.1: a write that finishes as the deadline comes is
// not ErrNotSent, and abort is not called.
func TestWriteFinishingAtTheDeadlineIsSent(t *testing.T) {
	for i := 0; i < 100; i++ {
		release := make(chan struct{})
		w := &gatedWriter{release: release}
		var aborts atomic.Int32
		c, _ := NewLineConn(strings.NewReader(""), w, func() { aborts.Add(1) }, LineOptions{})
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		stop := context.AfterFunc(ctx, func() { close(release) })
		err := c.Send(ctx, []byte(`{}`))
		stop()
		cancel()
		if err == nil {
			if aborts.Load() != 0 {
				t.Fatalf("run %d: a sent write called abort", i)
			}
		} else if !errors.Is(err, ErrNotSent) || aborts.Load() != 1 {
			t.Fatalf("run %d: err %v aborts %d", i, err, aborts.Load())
		}
	}
}

// gatedWriter blocks each Write until release is closed.
type gatedWriter struct{ release chan struct{} }

func (g *gatedWriter) Write(p []byte) (int, error) { <-g.release; return len(p), nil }
func (g *gatedWriter) Close() error                { return nil }

// endlessLine yields 'x' for ever: a peer writing without a newline.
type endlessLine struct{}

func (endlessLine) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'x'
	}
	return len(p), nil
}

// LineConn reads with wire.NewEndingReader (design §4.1): against a peer
// that writes without ever writing a newline, Recv reports the over-long
// line at once rather than discarding until a newline that never comes.
func TestRecvEndsAtAnOverlongLineWithoutANewline(t *testing.T) {
	_, w := io.Pipe()
	c, err := NewLineConn(endlessLine{}, w, func() {}, LineOptions{MaxLine: 1 << 16})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := c.Recv()
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, ErrLineTooLong) {
			t.Fatalf("Recv = %v, want ErrLineTooLong", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Recv kept reading an endless line")
	}
	if _, err := c.Recv(); !errors.Is(err, ErrLineTooLong) {
		t.Errorf("Recv after the over-long line = %v, want ErrLineTooLong again", err)
	}
}
