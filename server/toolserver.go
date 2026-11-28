package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"regexp"
	"sync"
	"time"

	"github.com/nlink-jp/mcp"
	"github.com/nlink-jp/mcp/httpwire"
	"github.com/nlink-jp/mcp/internal/jsonw"
	"github.com/nlink-jp/mcp/wire"
)

// Tool is one tool definition (design §3.5).
type Tool struct {
	Name         string
	Title        string // optional
	Description  string
	InputSchema  json.RawMessage // required: a JSON object with "type": "object"
	OutputSchema json.RawMessage // optional
	Annotations  json.RawMessage // optional
}

// Request is what a handler receives.
type Request struct {
	Name      string
	Arguments json.RawMessage            // {} when the call had none
	Meta      map[string]json.RawMessage // the request's whole _meta (jp.nlink/work_dir included)
	Era       mcp.Era
	Version   string
}

// Result is what a handler returns. A tool failure is a Result with IsError
// set, never a Go error.
type Result struct {
	Content           []json.RawMessage // each block's JSON; the server builds them
	StructuredContent json.RawMessage   // any JSON; omitted when nil
	IsError           bool
}

// Handler runs one tool call. ctx is cancelled on notifications/cancelled and
// at shutdown. A returned error is an internal server failure and becomes
// -32603; so does a panic.
type Handler func(ctx context.Context, req *Request) (*Result, error)

// Options bound a ToolServer. Zero values take the defaults.
type Options struct {
	MaxLine       int           // default 16 MiB
	Workers       int           // default 1, at most 64
	QueueDepth    int           // default 256
	ShutdownGrace time.Duration // default 5s; only after ctx cancellation or a failed write, not at EOF
	Logger        *slog.Logger
}

const (
	maxWorkers           = 64
	defaultQueueDepth    = 256
	defaultShutdownGrace = 5 * time.Second
)

// ToolServer is a dual-era stdio tool server (design §3.5).
type ToolServer struct {
	fe   *Frontend
	info Info
	opts Options
	log  *slog.Logger

	mu       sync.Mutex
	tools    []json.RawMessage
	handlers map[string]Handler
	served   bool
}

// New returns a ToolServer answering with info.
func New(info Info, opts Options) (*ToolServer, error) {
	n, err := info.normalized()
	if err != nil {
		return nil, err
	}
	fe, err := NewFrontend(n)
	if err != nil {
		return nil, err
	}
	switch {
	case opts.Workers < 0, opts.Workers > maxWorkers:
		return nil, fmt.Errorf("server: Workers must be between 1 and %d", maxWorkers)
	case opts.Workers == 0:
		opts.Workers = 1
	}
	if opts.QueueDepth < 0 {
		return nil, errors.New("server: QueueDepth must not be negative")
	}
	if opts.QueueDepth == 0 {
		opts.QueueDepth = defaultQueueDepth
	}
	if opts.ShutdownGrace <= 0 {
		opts.ShutdownGrace = defaultShutdownGrace
	}
	if opts.MaxLine <= 0 {
		opts.MaxLine = wire.DefaultMaxLine
	}
	log := opts.Logger
	if log == nil {
		log = slog.New(discardHandler{})
	}
	return &ToolServer{fe: fe, info: n, opts: opts, log: log, handlers: map[string]Handler{}}, nil
}

var toolName = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)

// AddTool registers a tool. It refuses a definition that breaks the checks of
// design §3.5 (architecture decision 14), and any call after Serve.
func (s *ToolServer) AddTool(t Tool, h Handler) error {
	if h == nil {
		return errors.New("server: nil handler")
	}
	if !toolName.MatchString(t.Name) {
		return fmt.Errorf("server: tool name %q must be 1-128 characters of A-Z a-z 0-9 _ - .", t.Name)
	}
	var schema struct {
		Type json.RawMessage `json:"type"`
	}
	if !isObject(t.InputSchema) || json.Unmarshal(t.InputSchema, &schema) != nil || string(schema.Type) != `"object"` {
		return fmt.Errorf("server: tool %q: inputSchema must be a JSON object with \"type\": \"object\"", t.Name)
	}
	if _, err := httpwire.ValidateMarks(t.InputSchema); err != nil {
		// An HTTP client would drop this tool (spec streamable-http §Schema
		// Extension); none of our servers ships one.
		return fmt.Errorf("server: tool %q: %w", t.Name, err)
	}
	if t.OutputSchema != nil && (!isObject(t.OutputSchema) || !json.Valid(t.OutputSchema)) {
		return fmt.Errorf("server: tool %q: outputSchema must be a JSON object", t.Name)
	}
	if t.Annotations != nil && (!isObject(t.Annotations) || !json.Valid(t.Annotations)) {
		return fmt.Errorf("server: tool %q: annotations must be a JSON object", t.Name)
	}
	def, err := jsonw.Marshal(struct {
		Name         string          `json:"name"`
		Title        string          `json:"title,omitempty"`
		Description  string          `json:"description"`
		InputSchema  json.RawMessage `json:"inputSchema"`
		OutputSchema json.RawMessage `json:"outputSchema,omitempty"`
		Annotations  json.RawMessage `json:"annotations,omitempty"`
	}{t.Name, t.Title, t.Description, t.InputSchema, t.OutputSchema, t.Annotations})
	if err != nil {
		return fmt.Errorf("server: tool %q: %w", t.Name, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.served {
		return errors.New("server: AddTool after Serve")
	}
	if _, dup := s.handlers[t.Name]; dup {
		return fmt.Errorf("server: tool %q is already registered", t.Name)
	}
	s.tools = append(s.tools, def)
	s.handlers[t.Name] = h
	return nil
}

// job is one queued or running tools/call.
type job struct {
	key       string
	in        Incoming
	req       *Request
	handler   Handler
	ctx       context.Context
	cancel    context.CancelFunc
	cancelled bool // guarded by serve.mu
}

// serve is the state of one Serve call.
type serve struct {
	s      *ToolServer
	w      *wire.Writer
	ctx    context.Context
	cancel context.CancelFunc

	mu       sync.Mutex
	cond     *sync.Cond      // on mu: a job was queued, or the server is stopping
	waiting  []*job          // queued, not yet started; at most QueueDepth
	jobs     map[string]*job // queued or running, by id
	stopping bool
	// draining: stdin reached EOF; the workers run the queue empty and end,
	// and results are still written (design §3.5 step 5).
	draining bool
	writeErr error
}

// Serve reads requests from in and writes answers to out until in reaches
// EOF, ctx is cancelled, or a write fails (design §3.5). At EOF no more
// requests will come: the queued and running calls are answered before Serve
// returns. On cancellation or a failed write they are cancelled and not
// answered, and Serve waits up to ShutdownGrace for them. It returns nil for
// EOF and cancellation, and the write error otherwise. A read blocked on in
// cannot be interrupted; it ends when in is closed. A nil in or out is an
// error.
func (s *ToolServer) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	if in == nil || out == nil {
		return errors.New("server: Serve needs both streams")
	}
	s.mu.Lock()
	if s.served {
		s.mu.Unlock()
		return errors.New("server: Serve called twice")
	}
	s.served = true
	s.mu.Unlock()

	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	sv := &serve{s: s, w: wire.NewWriter(out), ctx: sctx, cancel: cancel, jobs: map[string]*job{}}
	sv.cond = sync.NewCond(&sv.mu)

	var workers sync.WaitGroup
	for i := 0; i < s.opts.Workers; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			sv.work()
		}()
	}

	lines := make(chan []byte)
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		r := wire.NewReader(in, s.opts.MaxLine)
		for {
			line, err := r.Next()
			if errors.Is(err, wire.ErrLineTooLong) {
				sv.write(ErrorReply(nil, problem(mcp.CodeInvalidRequest, fmt.Sprintf("message exceeds %d bytes", s.opts.MaxLine))))
				continue
			}
			if err != nil {
				if !errors.Is(err, io.EOF) {
					s.log.Warn("mcp: reading stdin failed", "err", err)
				}
				return
			}
			select {
			case lines <- line:
			case <-sctx.Done():
				return
			}
		}
	}()

loop:
	for {
		select {
		case <-sctx.Done():
			break loop
		case <-readDone:
			break loop
		case line := <-lines:
			sv.dispatch(line)
			if sv.failed() {
				break loop
			}
		}
	}

	done := make(chan struct{})
	go func() {
		workers.Wait()
		close(done)
	}()

	// EOF: no more requests. Run the queue empty and answer everything that
	// arrived. A cancelled ctx or a failed write (write cancels sctx) moves to
	// the shutdown below. The wait has no bound of its own: the client bounds
	// it by terminating the process (design §3.5 step 5).
	if sctx.Err() == nil && !sv.failed() {
		sv.mu.Lock()
		sv.draining = true
		sv.cond.Broadcast()
		sv.mu.Unlock()
		select {
		case <-done:
			sv.mu.Lock()
			defer sv.mu.Unlock()
			return sv.writeErr
		case <-sctx.Done():
		}
	}

	// Shutdown: stop writing, drop the queue, cancel running handlers, wait
	// up to ShutdownGrace for them.
	sv.mu.Lock()
	sv.stopping = true
	for _, j := range sv.waiting {
		j.cancel()
	}
	sv.waiting = nil
	sv.cond.Broadcast()
	sv.mu.Unlock()
	cancel()
	timer := time.NewTimer(s.opts.ShutdownGrace)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
		s.log.Warn("mcp: handlers still running after the shutdown grace", "grace", s.opts.ShutdownGrace)
	}
	sv.mu.Lock()
	defer sv.mu.Unlock()
	return sv.writeErr
}

func (sv *serve) failed() bool {
	sv.mu.Lock()
	defer sv.mu.Unlock()
	return sv.writeErr != nil
}

// write writes one message unless the server is stopping. A failed write
// stops the server.
func (sv *serve) write(msg []byte) {
	sv.mu.Lock()
	if sv.stopping || sv.writeErr != nil {
		sv.mu.Unlock()
		return
	}
	sv.mu.Unlock()
	if err := sv.w.Write(msg); err != nil {
		sv.mu.Lock()
		if sv.writeErr == nil {
			sv.writeErr = err
			sv.s.log.Warn("mcp: writing stdout failed", "err", err)
		}
		sv.mu.Unlock()
		sv.cancel()
	}
}

func (sv *serve) dispatch(line []byte) {
	s := sv.s
	out, reply, mine := s.fe.Route(Inspect(line))
	if reply != nil {
		sv.write(reply)
		return
	}
	if !mine {
		if out.Kind == KindResponse {
			s.log.Debug("mcp: dropped a response from the client", "id", string(out.ID))
		}
		return
	}
	switch {
	case out.Kind == KindNotification: // notifications/cancelled
		sv.cancelRequest(out)
	case out.Method == "tools/list":
		sv.write(s.toolsList(out))
	case out.Method == "tools/call":
		sv.enqueue(out)
	default:
		sv.write(ErrorReply(out.ID, problem(mcp.CodeMethodNotFound, "method not found: "+clip(out.Method))))
	}
}

func (s *ToolServer) toolsList(in Incoming) []byte {
	if in.Params != nil {
		var p struct {
			Cursor json.RawMessage `json:"cursor"`
		}
		if json.Unmarshal(in.Params, &p) == nil && p.Cursor != nil {
			return ErrorReply(in.ID, problem(mcp.CodeInvalidParams, "invalid cursor"))
		}
	}
	s.mu.Lock()
	tools := append([]json.RawMessage{}, s.tools...)
	s.mu.Unlock()
	var res []byte
	var err error
	if in.Modern {
		res, err = jsonw.Marshal(struct {
			Tools      []json.RawMessage `json:"tools"`
			TTLMs      int64             `json:"ttlMs"`
			CacheScope string            `json:"cacheScope"`
		}{tools, s.info.TTLMillis, s.info.CacheScope})
	} else {
		res, err = jsonw.Marshal(struct {
			Tools []json.RawMessage `json:"tools"`
		}{tools})
	}
	if err == nil {
		res, err = ShapeResult(in, s.info, res)
	}
	if err != nil {
		return ErrorReply(in.ID, problem(mcp.CodeInternalError, "internal error"))
	}
	return resultReply(in.ID, res)
}

func (sv *serve) enqueue(in Incoming) {
	s := sv.s
	var p struct {
		Name      json.RawMessage `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	_ = json.Unmarshal(in.Params, &p)
	var name string
	if json.Unmarshal(p.Name, &name) != nil {
		sv.write(ErrorReply(in.ID, problem(mcp.CodeInvalidParams, `"name" must be a string`)))
		return
	}
	s.mu.Lock()
	h, ok := s.handlers[name]
	s.mu.Unlock()
	if !ok {
		sv.write(ErrorReply(in.ID, problem(mcp.CodeInvalidParams, "unknown tool: "+clip(name))))
		return
	}
	args := p.Arguments
	if args == nil || string(args) == "null" {
		args = json.RawMessage(`{}`)
	} else if !isObject(args) {
		sv.write(ErrorReply(in.ID, problem(mcp.CodeInvalidParams, `"arguments" must be an object`)))
		return
	}
	era := mcp.EraLegacy
	if in.Modern {
		era = mcp.EraModern
	}
	ctx, cancel := context.WithCancel(sv.ctx)
	j := &job{key: string(in.ID), in: in, handler: h, ctx: ctx, cancel: cancel,
		req: &Request{Name: name, Arguments: args, Meta: in.Meta, Era: era, Version: in.Version}}
	sv.mu.Lock()
	if len(sv.waiting) >= s.opts.QueueDepth {
		sv.mu.Unlock()
		cancel()
		sv.write(ErrorReply(in.ID, problem(mcp.CodeInternalError, "server busy")))
		return
	}
	sv.jobs[j.key] = j
	sv.waiting = append(sv.waiting, j)
	sv.cond.Signal()
	sv.mu.Unlock()
}

func (sv *serve) cancelRequest(in Incoming) {
	if in.Params == nil {
		return
	}
	var p struct {
		RequestID json.RawMessage `json:"requestId"`
	}
	if json.Unmarshal(in.Params, &p) != nil || !isValidID(p.RequestID) {
		return
	}
	key := string(compact(p.RequestID))
	sv.mu.Lock()
	j, ok := sv.jobs[key]
	if ok {
		j.cancelled = true
		delete(sv.jobs, key)
		for i, w := range sv.waiting { // a queued request is removed, freeing its place
			if w == j {
				copy(sv.waiting[i:], sv.waiting[i+1:])
				sv.waiting[len(sv.waiting)-1] = nil // keep no finished job alive
				sv.waiting = sv.waiting[:len(sv.waiting)-1]
				break
			}
		}
	}
	sv.mu.Unlock()
	if ok {
		j.cancel()
	}
}

func (sv *serve) work() {
	for {
		sv.mu.Lock()
		for len(sv.waiting) == 0 && !sv.stopping && !sv.draining {
			sv.cond.Wait()
		}
		if sv.stopping || len(sv.waiting) == 0 {
			// Stopping, or draining with the queue empty.
			sv.mu.Unlock()
			return
		}
		j := sv.waiting[0]
		sv.waiting[0] = nil // keep no finished job alive in the backing array
		sv.waiting = sv.waiting[1:]
		sv.mu.Unlock()
		reply := sv.run(j)
		sv.mu.Lock()
		cancelled := j.cancelled
		if !cancelled {
			delete(sv.jobs, j.key)
		}
		sv.mu.Unlock()
		j.cancel()
		if !cancelled {
			sv.write(reply)
		}
	}
}

// run calls the handler and builds the answer, turning an error or a panic
// into -32603.
func (sv *serve) run(j *job) (reply []byte) {
	s := sv.s
	defer func() {
		if r := recover(); r != nil {
			s.log.Error("mcp: tool handler panicked", "tool", j.req.Name, "panic", fmt.Sprint(r))
			reply = ErrorReply(j.in.ID, problem(mcp.CodeInternalError, "internal error"))
		}
	}()
	res, err := j.handler(j.ctx, j.req)
	if err != nil {
		s.log.Warn("mcp: tool handler failed", "tool", j.req.Name, "err", err)
		return ErrorReply(j.in.ID, problem(mcp.CodeInternalError, "internal error"))
	}
	if res == nil {
		res = &Result{}
	}
	content := res.Content
	if content == nil {
		content = []json.RawMessage{}
	}
	raw, err := jsonw.Marshal(struct {
		Content           []json.RawMessage `json:"content"`
		StructuredContent json.RawMessage   `json:"structuredContent,omitempty"`
		IsError           bool              `json:"isError,omitempty"`
	}{content, res.StructuredContent, res.IsError})
	if err == nil {
		raw, err = ShapeResult(j.in, s.info, raw)
	}
	if err != nil {
		s.log.Warn("mcp: tool result could not be encoded", "tool", j.req.Name, "err", err)
		return ErrorReply(j.in.ID, problem(mcp.CodeInternalError, "internal error"))
	}
	return resultReply(j.in.ID, raw)
}

// discardHandler is a slog.Handler that writes nothing (slog.DiscardHandler
// is Go 1.24; this module targets 1.23).
type discardHandler struct{}

func (discardHandler) Enabled(context.Context, slog.Level) bool  { return false }
func (discardHandler) Handle(context.Context, slog.Record) error { return nil }
func (d discardHandler) WithAttrs([]slog.Attr) slog.Handler      { return d }
func (d discardHandler) WithGroup(string) slog.Handler           { return d }
