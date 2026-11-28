package server

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nlink-jp/mcp"
)

var objSchema = json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}}}`)

func text(s string) json.RawMessage {
	b, _ := json.Marshal(map[string]string{"type": "text", "text": s})
	return b
}

// harness runs a ToolServer over pipes.
type harness struct {
	t      *testing.T
	in     *io.PipeWriter
	lines  chan string
	done   chan error
	cancel context.CancelFunc
}

func start(t *testing.T, s *ToolServer) *harness {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	h := &harness{t: t, in: inW, lines: make(chan string, 100), done: make(chan error, 1), cancel: cancel}
	go func() {
		err := s.Serve(ctx, inR, outW)
		outW.Close()
		h.done <- err
	}()
	go func() {
		sc := bufio.NewScanner(outR)
		sc.Buffer(make([]byte, 1<<20), 1<<24)
		for sc.Scan() {
			h.lines <- sc.Text()
		}
		close(h.lines)
	}()
	t.Cleanup(func() {
		cancel()
		inW.Close()
		inR.Close()
	})
	return h
}

func (h *harness) send(line string) {
	h.t.Helper()
	if _, err := io.WriteString(h.in, line+"\n"); err != nil {
		h.t.Fatalf("send: %v", err)
	}
}

func (h *harness) next() answer {
	h.t.Helper()
	select {
	case l, ok := <-h.lines:
		if !ok {
			h.t.Fatal("server closed its output")
		}
		var a answer
		if err := json.Unmarshal([]byte(l), &a); err != nil {
			h.t.Fatalf("bad line %q: %v", l, err)
		}
		return a
	case <-time.After(5 * time.Second):
		h.t.Fatal("no answer within 5s")
	}
	return answer{}
}

func (h *harness) none(d time.Duration) {
	h.t.Helper()
	select {
	case l, ok := <-h.lines:
		if ok {
			h.t.Fatalf("unexpected line %q", l)
		}
	case <-time.After(d):
	}
}

func newServer(t *testing.T, opts Options) *ToolServer {
	t.Helper()
	s, err := New(Info{Server: mcp.Implementation{Name: "srv", Version: "1"}}, opts)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func echoHandler(_ context.Context, r *Request) (*Result, error) {
	var a struct{ Text string }
	_ = json.Unmarshal(r.Arguments, &a)
	return &Result{Content: []json.RawMessage{text(a.Text)}}, nil
}

func legacyCall(id, tool, args string) string {
	return `{"jsonrpc":"2.0","id":` + id + `,"method":"tools/call","params":{"name":"` + tool + `","arguments":` + args + `}}`
}

// Design §3.5: what AddTool checks.
func TestAddTool(t *testing.T) {
	s := newServer(t, Options{})
	ok := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	bad := func(name string, err error) {
		t.Helper()
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	ok(s.AddTool(Tool{Name: "get_usage", InputSchema: objSchema}, echoHandler))
	ok(s.AddTool(Tool{Name: "DATA_EXPORT_v2.x-y", InputSchema: objSchema, OutputSchema: json.RawMessage(`{"type":"object"}`), Annotations: json.RawMessage(`{"readOnlyHint":true}`)}, echoHandler))
	bad("duplicate", s.AddTool(Tool{Name: "get_usage", InputSchema: objSchema}, echoHandler))
	bad("empty name", s.AddTool(Tool{Name: "", InputSchema: objSchema}, echoHandler))
	bad("space in name", s.AddTool(Tool{Name: "a b", InputSchema: objSchema}, echoHandler))
	bad("129 characters", s.AddTool(Tool{Name: strings.Repeat("a", 129), InputSchema: objSchema}, echoHandler))
	ok(s.AddTool(Tool{Name: strings.Repeat("a", 128), InputSchema: objSchema}, echoHandler))
	bad("no schema", s.AddTool(Tool{Name: "x1"}, echoHandler))
	bad("schema not an object", s.AddTool(Tool{Name: "x2", InputSchema: json.RawMessage(`[]`)}, echoHandler))
	bad("schema type not object", s.AddTool(Tool{Name: "x3", InputSchema: json.RawMessage(`{"type":"string"}`)}, echoHandler))
	bad("output schema not an object", s.AddTool(Tool{Name: "x4", InputSchema: objSchema, OutputSchema: json.RawMessage(`1`)}, echoHandler))
	bad("annotations not an object", s.AddTool(Tool{Name: "x5", InputSchema: objSchema, Annotations: json.RawMessage(`"x"`)}, echoHandler))
	bad("nil handler", s.AddTool(Tool{Name: "x6", InputSchema: objSchema}, nil))
	// x-mcp-header marks (spec streamable-http §Schema Extension).
	ok(s.AddTool(Tool{Name: "marked", InputSchema: json.RawMessage(`{"type":"object","properties":{"region":{"type":"string","x-mcp-header":"Region"}}}`)}, echoHandler))
	bad("invalid mark", s.AddTool(Tool{Name: "x7", InputSchema: json.RawMessage(`{"type":"object","properties":{"n":{"type":"number","x-mcp-header":"N"}}}`)}, echoHandler))
	bad("mark under items", s.AddTool(Tool{Name: "x8", InputSchema: json.RawMessage(`{"type":"object","properties":{"a":{"type":"array","items":{"type":"string","x-mcp-header":"N"}}}}`)}, echoHandler))

	h := start(t, s)
	h.send(`{"jsonrpc":"2.0","id":1,"method":"ping"}`)
	h.next()
	bad("after Serve", s.AddTool(Tool{Name: "late", InputSchema: objSchema}, echoHandler))
}

func TestNewOptions(t *testing.T) {
	if _, err := New(Info{}, Options{Workers: 65}); err == nil {
		t.Error("65 workers accepted")
	}
	if _, err := New(Info{}, Options{Workers: -1}); err == nil {
		t.Error("negative workers accepted")
	}
	if _, err := New(Info{}, Options{QueueDepth: -1}); err == nil {
		t.Error("negative queue accepted")
	}
	if _, err := New(Info{CacheScope: "x"}, Options{}); err == nil {
		t.Error("bad info accepted")
	}
}

func TestToolsList(t *testing.T) {
	s := newServer(t, Options{})
	for _, n := range []string{"zeta", "alpha", "mid"} {
		if err := s.AddTool(Tool{Name: n, Description: "d", InputSchema: objSchema}, echoHandler); err != nil {
			t.Fatal(err)
		}
	}
	h := start(t, s)
	h.send(initializeLine(`"2025-11-25"`))
	h.next()

	// Legacy shape, registration order, the same on a second call.
	h.send(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	first := h.next()
	h.send(`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`)
	second := h.next()
	if string(first.Result) != string(second.Result) {
		t.Error("tools/list changed between calls")
	}
	var legacy map[string]json.RawMessage
	_ = json.Unmarshal(first.Result, &legacy)
	if _, ok := legacy["resultType"]; ok || legacy["ttlMs"] != nil {
		t.Errorf("legacy tools/list carries modern fields: %s", first.Result)
	}
	var list struct {
		Tools []struct{ Name string } `json:"tools"`
	}
	_ = json.Unmarshal(first.Result, &list)
	if len(list.Tools) != 3 || list.Tools[0].Name != "zeta" || list.Tools[1].Name != "alpha" || list.Tools[2].Name != "mid" {
		t.Errorf("order: %s", first.Result)
	}

	// Modern shape.
	h.send(`{"jsonrpc":"2.0","id":4,"method":"tools/list","params":{` + modernMetaJSON + `}}`)
	m := h.next()
	for _, want := range []string{`"resultType":"complete"`, `"ttlMs":300000`, `"cacheScope":"private"`, mcp.MetaServerInfo} {
		if !strings.Contains(string(m.Result), want) {
			t.Errorf("modern tools/list lacks %s: %s", want, m.Result)
		}
	}

	// A cursor we never issued.
	h.send(`{"jsonrpc":"2.0","id":5,"method":"tools/list","params":{"cursor":"x"}}`)
	if a := h.next(); a.Error == nil || a.Error.Code != -32602 {
		t.Errorf("cursor: %+v", a)
	}
}

func TestToolsCall(t *testing.T) {
	s := newServer(t, Options{})
	var got *Request
	var mu sync.Mutex
	_ = s.AddTool(Tool{Name: "echo", InputSchema: objSchema}, func(ctx context.Context, r *Request) (*Result, error) {
		mu.Lock()
		got = r
		mu.Unlock()
		return echoHandler(ctx, r)
	})
	_ = s.AddTool(Tool{Name: "fail", InputSchema: objSchema}, func(context.Context, *Request) (*Result, error) {
		return nil, errors.New("database exploded")
	})
	_ = s.AddTool(Tool{Name: "boom", InputSchema: objSchema}, func(context.Context, *Request) (*Result, error) {
		panic("boom")
	})
	_ = s.AddTool(Tool{Name: "empty", InputSchema: objSchema}, func(context.Context, *Request) (*Result, error) {
		return nil, nil
	})
	_ = s.AddTool(Tool{Name: "toolerr", InputSchema: objSchema}, func(context.Context, *Request) (*Result, error) {
		return &Result{Content: []json.RawMessage{text(`{"code":"x"}`)}, StructuredContent: json.RawMessage(`{"code":"x"}`), IsError: true}, nil
	})
	h := start(t, s)

	// Modern call: the handler sees the whole _meta, the era and the version.
	h.send(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"echo","arguments":{"text":"hi"},"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{},"jp.nlink/work_dir":"/w"}}}`)
	a := h.next()
	if !strings.Contains(string(a.Result), `"text":"hi"`) || !strings.Contains(string(a.Result), `"resultType":"complete"`) {
		t.Errorf("modern call: %s", a.Result)
	}
	mu.Lock()
	if got.Era != mcp.EraModern || got.Version != "2026-07-28" || string(got.Meta["jp.nlink/work_dir"]) != `"/w"` || got.Name != "echo" {
		t.Errorf("request: %+v", got)
	}
	mu.Unlock()

	// Legacy call without arguments: {} and today's shape.
	h.send(initializeLine(`"2025-06-18"`))
	h.next()
	h.send(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"echo"}}`)
	a = h.next()
	if strings.Contains(string(a.Result), "resultType") {
		t.Errorf("legacy call carries resultType: %s", a.Result)
	}
	mu.Lock()
	if string(got.Arguments) != `{}` || got.Era != mcp.EraLegacy || got.Version != "2025-06-18" {
		t.Errorf("legacy request: %+v", got)
	}
	mu.Unlock()

	for _, c := range []struct {
		line string
		code int
	}{
		{legacyCall("3", "nosuch", `{}`), -32602},                                                   // spec Tools §Error Handling
		{`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":5}}`, -32602},              // name not a string
		{legacyCall("5", "echo", `[1]`), -32602},                                                    // arguments not an object
		{legacyCall("6", "fail", `{}`), -32603},                                                     // handler error
		{legacyCall("7", "boom", `{}`), -32603},                                                     // panic
		{`{"jsonrpc":"2.0","id":8,"method":"resources/list"}`, -32601},                              // not served
		{`{"jsonrpc":"2.0","id":9,"method":"logging/setLevel","params":{"level":"debug"}}`, -32601}, // not served
	} {
		h.send(c.line)
		if a := h.next(); a.Error == nil || a.Error.Code != c.code {
			t.Errorf("%s: %+v", c.line, a)
		}
	}
	// The handler's error text must not reach the client.
	h.send(legacyCall("10", "fail", `{}`))
	if a := h.next(); strings.Contains(a.Error.Message, "exploded") {
		t.Error("internal error text leaked")
	}

	h.send(legacyCall("11", "empty", `{}`))
	if a := h.next(); string(a.Result) != `{"content":[]}` {
		t.Errorf("nil result: %s", a.Result)
	}
	h.send(legacyCall("12", "toolerr", `{}`))
	if a := h.next(); !strings.Contains(string(a.Result), `"isError":true`) || !strings.Contains(string(a.Result), `"structuredContent":{"code":"x"}`) {
		t.Errorf("tool error: %s", a.Result)
	}
}

// Spec Cancellation §Behavior Requirements: nothing is written for a
// cancelled request.
func TestCancellation(t *testing.T) {
	s := newServer(t, Options{Workers: 1})
	started := make(chan struct{}, 10)
	release := make(chan struct{})
	var sawCancel sync.WaitGroup
	sawCancel.Add(1)
	_ = s.AddTool(Tool{Name: "slow", InputSchema: objSchema}, func(ctx context.Context, r *Request) (*Result, error) {
		started <- struct{}{}
		select {
		case <-ctx.Done():
			sawCancel.Done()
			return &Result{Content: []json.RawMessage{text("late")}}, nil
		case <-release:
			return &Result{Content: []json.RawMessage{text("done")}}, nil
		}
	})
	h := start(t, s)
	h.send(initializeLine(`"2025-11-25"`))
	h.next()

	h.send(legacyCall("1", "slow", `{}`)) // runs
	<-started
	h.send(legacyCall(`"q"`, "slow", `{}`)) // queued behind it
	h.send(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":"q","reason":"x"}}`)
	h.send(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`)
	sawCancel.Wait() // the running handler's context was cancelled
	h.none(200 * time.Millisecond)

	// An unknown id is ignored, and the server still answers.
	h.send(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":99}}`)
	h.send(`{"jsonrpc":"2.0","id":2,"method":"ping"}`)
	if a := h.next(); string(a.ID) != "2" {
		t.Errorf("got %+v", a)
	}
	close(release)
}

func TestCancellationRacingCompletionWritesAtMostOnce(t *testing.T) {
	s := newServer(t, Options{Workers: 4})
	_ = s.AddTool(Tool{Name: "echo", InputSchema: objSchema}, echoHandler)
	h := start(t, s)
	h.send(initializeLine(`"2025-11-25"`))
	h.next()
	for i := 0; i < 200; i++ {
		h.send(legacyCall(itoa(i), "echo", `{"text":"x"}`))
		h.send(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":` + itoa(i) + `}}`)
	}
	h.send(`{"jsonrpc":"2.0","id":"end","method":"ping"}`)
	seen := map[string]int{}
	for {
		a := h.next()
		if string(a.ID) == `"end"` {
			break
		}
		seen[string(a.ID)]++
	}
	for id, n := range seen {
		if n > 1 {
			t.Errorf("id %s answered %d times", id, n)
		}
	}
}

func itoa(i int) string { b, _ := json.Marshal(i); return string(b) }

func TestConcurrentWritesNeverInterleave(t *testing.T) {
	s := newServer(t, Options{Workers: 4, QueueDepth: 64})
	big := strings.Repeat("y", 20000)
	_ = s.AddTool(Tool{Name: "big", InputSchema: objSchema}, func(context.Context, *Request) (*Result, error) {
		return &Result{Content: []json.RawMessage{text(big)}}, nil
	})
	h := start(t, s)
	h.send(initializeLine(`"2025-11-25"`))
	h.next()
	for i := 0; i < 40; i++ {
		h.send(legacyCall(itoa(i), "big", `{}`))
	}
	for i := 0; i < 40; i++ {
		a := h.next() // next fails the test on a line that is not JSON
		if !strings.Contains(string(a.Result), big) {
			t.Fatal("a result was cut")
		}
	}
}

func TestQueueFullIsBusyAndPingStillAnswered(t *testing.T) {
	s := newServer(t, Options{Workers: 1, QueueDepth: 1})
	block := make(chan struct{})
	started := make(chan struct{}, 1)
	_ = s.AddTool(Tool{Name: "block", InputSchema: objSchema}, func(ctx context.Context, r *Request) (*Result, error) {
		started <- struct{}{}
		<-block
		return &Result{}, nil
	})
	h := start(t, s)
	h.send(initializeLine(`"2025-11-25"`))
	h.next()
	h.send(legacyCall("1", "block", `{}`)) // running
	<-started
	h.send(legacyCall("2", "block", `{}`)) // queued
	h.send(legacyCall("3", "block", `{}`)) // queue full
	if a := h.next(); string(a.ID) != "3" || a.Error == nil || a.Error.Code != -32603 || a.Error.Message != "server busy" {
		t.Fatalf("got %+v", a)
	}
	h.send(`{"jsonrpc":"2.0","id":4,"method":"ping"}`)
	if a := h.next(); string(a.ID) != "4" || string(a.Result) != `{}` {
		t.Fatalf("ping while busy: %+v", a)
	}
	close(block)
}

// Design §3.5: QueueDepth defaults to 256 (it was 16; the 32 migrated servers
// all set 256). One call runs, 256 wait, and only the next one is busy.
func TestDefaultQueueDepthIs256(t *testing.T) {
	s := newServer(t, Options{})
	block := make(chan struct{})
	started := make(chan struct{}, 1)
	_ = s.AddTool(Tool{Name: "block", InputSchema: objSchema}, func(ctx context.Context, r *Request) (*Result, error) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-block
		return &Result{}, nil
	})
	h := start(t, s)
	var release sync.Once
	t.Cleanup(func() { release.Do(func() { close(block) }) }) // releases the handler when the test ends, pass or fail
	h.send(initializeLine(`"2025-11-25"`))
	h.next()
	h.send(legacyCall("0", "block", `{}`)) // running
	<-started
	// Sent from a goroutine: with a smaller depth the busy answers outrun the
	// harness's buffer, and a test that writes and reads in one goroutine
	// would hang instead of failing.
	go func() {
		for i := 1; i <= 257; i++ {
			if _, err := io.WriteString(h.in, legacyCall(strconv.Itoa(i), "block", `{}`)+"\n"); err != nil {
				return
			}
		}
	}()
	if a := h.next(); string(a.ID) != "257" || a.Error == nil || a.Error.Message != "server busy" {
		t.Fatalf("got %+v; a call within the default depth was refused, or none was", a)
	}
}

// Design §1: a received id and a tool's text go back as the bytes that
// arrived — json.Marshal wrote "a<b&c" as "a\u003cb\u0026c".
func TestIDAndContentKeepHTMLCharacters(t *testing.T) {
	s := newServer(t, Options{})
	_ = s.AddTool(Tool{Name: "html", InputSchema: objSchema}, func(ctx context.Context, r *Request) (*Result, error) {
		return &Result{Content: []json.RawMessage{json.RawMessage(`{"type":"text","text":"<b>x & y</b>"}`)}}, nil
	})
	h := start(t, s)
	h.send(initializeLine(`"2025-11-25"`))
	h.next()
	raw := func() string {
		t.Helper()
		select {
		case l := <-h.lines:
			return l
		case <-time.After(5 * time.Second):
			t.Fatal("no answer")
			return ""
		}
	}
	h.send(`{"jsonrpc":"2.0","id":"a<b&c","method":"ping"}`)
	if l := raw(); !strings.Contains(l, `"id":"a<b&c"`) {
		t.Errorf("ping answered %s", l)
	}
	h.send(legacyCall(`"t<1>"`, "html", `{}`))
	if l := raw(); !strings.Contains(l, `"id":"t<1>"`) || !strings.Contains(l, `<b>x & y</b>`) {
		t.Errorf("call answered %s", l)
	}
	h.send(`{"jsonrpc":"2.0","id":"e&1","method":"no/such"}`)
	if l := raw(); !strings.Contains(l, `"id":"e&1"`) {
		t.Errorf("error answered %s", l)
	}
}

func TestOverlongLineThenValidRequest(t *testing.T) {
	s := newServer(t, Options{MaxLine: 64})
	h := start(t, s)
	h.send(`{"jsonrpc":"2.0","id":1,"method":"ping","params":{"x":"` + strings.Repeat("z", 100) + `"}}`)
	if a := h.next(); a.Error == nil || a.Error.Code != -32600 || string(a.ID) != "null" {
		t.Fatalf("got %+v", a)
	}
	h.send(`{"jsonrpc":"2.0","id":2,"method":"ping"}`)
	if a := h.next(); string(a.ID) != "2" {
		t.Fatalf("got %+v", a)
	}
}

// Design §3.5 step 5: EOF means no more requests. The running call and the
// queued one are answered before Serve returns — piping requests in and
// closing gets every answer.
func TestEOFAnswersQueuedAndRunningCalls(t *testing.T) {
	s := newServer(t, Options{ShutdownGrace: 50 * time.Millisecond})
	_ = s.AddTool(Tool{Name: "slow", InputSchema: objSchema}, func(ctx context.Context, r *Request) (*Result, error) {
		time.Sleep(300 * time.Millisecond) // longer than ShutdownGrace, which EOF does not apply
		return &Result{Content: []json.RawMessage{json.RawMessage(`{"type":"text","text":"done"}`)}}, nil
	})
	h := start(t, s)
	h.send(initializeLine(`"2025-11-25"`))
	h.next()
	h.send(legacyCall("1", "slow", `{}`)) // running
	h.send(legacyCall("2", "slow", `{}`)) // queued behind it (Workers=1)
	time.Sleep(50 * time.Millisecond)
	h.in.Close()
	got := map[string]bool{}
	for i := 0; i < 2; i++ {
		a := h.next()
		if a.Error != nil {
			t.Fatalf("call %s: error %+v", a.ID, a.Error)
		}
		got[string(a.ID)] = true
	}
	if !got["1"] || !got["2"] {
		t.Errorf("answered %v, want both calls", got)
	}
	select {
	case err := <-h.done:
		if err != nil {
			t.Errorf("Serve returned %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Serve did not return after answering")
	}
}

// After EOF, a cancelled ctx still ends the drain: the running call is
// cancelled, nothing is written, and Serve returns within ShutdownGrace even
// though the handler ignores its ctx.
func TestCancelDuringTheDrainStopsIt(t *testing.T) {
	s := newServer(t, Options{ShutdownGrace: 300 * time.Millisecond})
	_ = s.AddTool(Tool{Name: "stubborn", InputSchema: objSchema}, func(ctx context.Context, r *Request) (*Result, error) {
		time.Sleep(2 * time.Second) // ignores ctx
		return &Result{}, nil
	})
	h := start(t, s)
	h.send(initializeLine(`"2025-11-25"`))
	h.next()
	h.send(legacyCall("1", "stubborn", `{}`))
	time.Sleep(50 * time.Millisecond)
	h.in.Close()
	time.Sleep(50 * time.Millisecond) // draining now
	begin := time.Now()
	h.cancel()
	select {
	case err := <-h.done:
		if err != nil {
			t.Errorf("Serve returned %v", err)
		}
		if d := time.Since(begin); d > time.Second {
			t.Errorf("Serve took %v after the cancel", d)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Serve did not return")
	}
	h.none(100 * time.Millisecond)
}

// A write failing during the drain ends it with the write error.
func TestWriteFailureDuringTheDrainEndsIt(t *testing.T) {
	s := newServer(t, Options{ShutdownGrace: 100 * time.Millisecond})
	release := make(chan struct{})
	_ = s.AddTool(Tool{Name: "late", InputSchema: objSchema}, func(ctx context.Context, r *Request) (*Result, error) {
		<-release
		return &Result{}, nil
	})
	inR, inW := io.Pipe()
	out := &failAfter{n: 1} // the initialize answer is written, then writes fail
	done := make(chan error, 1)
	go func() { done <- s.Serve(context.Background(), inR, out) }()
	_, _ = io.WriteString(inW, initializeLine(`"2025-11-25"`)+"\n")
	_, _ = io.WriteString(inW, legacyCall("1", "late", `{}`)+"\n")
	time.Sleep(50 * time.Millisecond)
	_ = inW.Close()
	close(release)
	select {
	case err := <-done:
		if err == nil {
			t.Error("Serve returned nil after a failed write")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Serve did not return")
	}
}

// failAfter accepts n writes, then fails.
type failAfter struct {
	mu sync.Mutex
	n  int
}

func (f *failAfter) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.n <= 0 {
		return 0, errors.New("broken pipe")
	}
	f.n--
	return len(p), nil
}

func TestServeRefusesNilStreams(t *testing.T) {
	s := newServer(t, Options{})
	if err := s.Serve(context.Background(), nil, io.Discard); err == nil {
		t.Error("Serve accepted a nil in")
	}
	s2 := newServer(t, Options{})
	if err := s2.Serve(context.Background(), strings.NewReader(""), nil); err == nil {
		t.Error("Serve accepted a nil out")
	}
}

func TestServeEndsOnContextCancel(t *testing.T) {
	s := newServer(t, Options{})
	h := start(t, s)
	h.cancel()
	select {
	case err := <-h.done:
		if err != nil {
			t.Errorf("Serve returned %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Serve did not return")
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("stdout closed") }

func TestServeReturnsTheWriteError(t *testing.T) {
	s := newServer(t, Options{})
	err := s.Serve(context.Background(), strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`+"\n"), failWriter{})
	if err == nil || !strings.Contains(err.Error(), "stdout closed") {
		t.Errorf("got %v", err)
	}
	if err := s.Serve(context.Background(), strings.NewReader(""), io.Discard); err == nil {
		t.Error("Serve ran twice")
	}
}

// Review F5 / design §3.5: a cancelled queued request is removed and frees
// its place in the queue.
func TestCancelledQueuedRequestFreesItsPlace(t *testing.T) {
	s := newServer(t, Options{Workers: 1, QueueDepth: 1})
	block := make(chan struct{})
	started := make(chan struct{}, 4)
	_ = s.AddTool(Tool{Name: "block", InputSchema: objSchema}, func(ctx context.Context, r *Request) (*Result, error) {
		started <- struct{}{}
		<-block
		return &Result{}, nil
	})
	h := start(t, s)
	h.send(initializeLine(`"2025-11-25"`))
	h.next()
	h.send(legacyCall("1", "block", `{}`)) // running
	<-started
	h.send(legacyCall("2", "block", `{}`)) // queued
	h.send(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":2}}`)
	h.send(legacyCall("3", "block", `{}`)) // takes the freed place
	h.send(`{"jsonrpc":"2.0","id":"p","method":"ping"}`)
	if a := h.next(); string(a.ID) != `"p"` {
		t.Fatalf("got %+v before the ping (want no busy answer)", a)
	}
	close(block)
	got := map[string]bool{}
	for i := 0; i < 2; i++ {
		got[string(h.next().ID)] = true
	}
	if !got["1"] || !got["3"] || got["2"] {
		t.Errorf("answered %v", got)
	}
}
