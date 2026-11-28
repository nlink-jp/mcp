package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nlink-jp/mcp"
	"github.com/nlink-jp/mcp/internal/jsonw"
)

// Errors a Client returns besides ErrNotSent, *mcp.Error and context errors.
var (
	// ErrClosed reports that reading from the server ended (it exited, or sent
	// an over-long line); it wraps the cause.
	ErrClosed = errors.New("mcp: connection closed")
	// ErrNoCommonVersion reports a server that speaks no version this client
	// speaks.
	ErrNoCommonVersion = errors.New("mcp: no protocol version in common with the server")
	// ErrUnknownResultType reports a result whose resultType this client does
	// not recognize (input_required included: multi round-trip is not
	// supported).
	ErrUnknownResultType = errors.New("mcp: unrecognized resultType")
)

// Options configure a Client. Zero values take the defaults.
type Options struct {
	Client        mcp.Implementation
	ProbeTimeout  time.Duration // default 5s
	RefuseTimeout time.Duration // deadline for answering the server's requests; default 5s
	CancelNotice  bool          // send notifications/cancelled for expired calls; default false
	CancelTimeout time.Duration // deadline for that write; default 1s
	MaxToolPages  int           // default 100
	MaxTools      int           // default 5000
	Logger        *slog.Logger
}

func (o Options) withDefaults() Options {
	if o.ProbeTimeout <= 0 {
		o.ProbeTimeout = 5 * time.Second
	}
	if o.RefuseTimeout <= 0 {
		o.RefuseTimeout = 5 * time.Second
	}
	if o.CancelTimeout <= 0 {
		o.CancelTimeout = time.Second
	}
	if o.MaxToolPages <= 0 {
		o.MaxToolPages = 100
	}
	if o.MaxTools <= 0 {
		o.MaxTools = 5000
	}
	if o.Logger == nil {
		o.Logger = slog.New(discardHandler{})
	}
	return o
}

// Client is an open connection to one server process (design §4.2–4.4).
type Client struct {
	conn Conn
	opts Options
	log  *slog.Logger

	mu           sync.Mutex
	eraKnown     bool
	era          mcp.Era
	version      string
	server       mcp.Implementation
	instructions string
	caps         json.RawMessage
	nextID       int64
	pending      map[int64]chan answer

	done    chan struct{}
	cause   error
	answers chan []byte // answers to the server's requests (answerLoop)
}

// maxQueuedAnswers bounds the answers to server requests waiting to be
// written.
const maxQueuedAnswers = 16

type answer struct {
	result json.RawMessage
	err    *mcp.Error
}

// Open probes the server and opens the connection in the era it speaks
// (design §4.2). On error the Client is not usable; the consumer closes or
// kills the process.
func Open(ctx context.Context, conn Conn, opts Options) (*Client, error) {
	o := opts.withDefaults()
	c := &Client{conn: conn, opts: o, log: o.Logger, pending: map[int64]chan answer{}, done: make(chan struct{}),
		answers: make(chan []byte, maxQueuedAnswers)}
	go c.readLoop()
	go c.answerLoop()
	if err := c.open(ctx); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *Client) open(ctx context.Context) error {
	res, rpcErr, err := c.probe(ctx, mcp.VersionModern2026_07_28)
	switch {
	case err != nil:
		return err
	case rpcErr != nil && rpcErr.Code == mcp.CodeUnsupportedProtocolVersion:
		return c.retryProbe(ctx, rpcErr)
	case rpcErr != nil && mcp.IsModernErrorCode(rpcErr.Code):
		return rpcErr // modern, but this probe was refused: do not fall back
	case rpcErr != nil:
		return c.initialize(ctx) // any other error: legacy
	case res == nil:
		return c.initialize(ctx) // no answer within ProbeTimeout: legacy
	}
	d, ok := readDiscover(res)
	if !ok {
		return c.initialize(ctx) // not a DiscoverResult: legacy
	}
	if v := commonModern(d.SupportedVersions); v != "" {
		c.setModern(v, d)
		return nil
	}
	if anyLegacy(d.SupportedVersions) {
		return c.initialize(ctx)
	}
	return ErrNoCommonVersion
}

// probe sends server/discover with version and waits up to ProbeTimeout. It
// returns (nil, nil, nil) when the wait ran out without an answer.
func (c *Client) probe(ctx context.Context, version string) (json.RawMessage, *mcp.Error, error) {
	pctx, cancel := context.WithTimeout(ctx, c.opts.ProbeTimeout)
	defer cancel()
	res, err := c.call(pctx, "server/discover", map[string]any{"_meta": c.modernMeta(version, nil)}, false)
	if err == nil {
		return res, nil, nil
	}
	var rpcErr *mcp.Error
	if errors.As(err, &rpcErr) {
		return nil, rpcErr, nil
	}
	if ctx.Err() != nil {
		return nil, nil, ctx.Err() // the consumer's deadline, not the probe's
	}
	if errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, ErrNotSent) {
		return nil, nil, nil // the probe's own wait ran out
	}
	return nil, nil, err
}

func (c *Client) retryProbe(ctx context.Context, first *mcp.Error) error {
	var data struct {
		Supported []string `json:"supported"`
	}
	_ = json.Unmarshal(first.Data, &data)
	v := commonModern(data.Supported)
	if v == "" {
		return ErrNoCommonVersion
	}
	res, rpcErr, err := c.probe(ctx, v)
	switch {
	case err != nil:
		return err
	case rpcErr != nil:
		return rpcErr
	case res == nil:
		return fmt.Errorf("mcp: server/discover with %s was not answered", v)
	}
	d, ok := readDiscover(res)
	if !ok {
		return errors.New("mcp: malformed server/discover result")
	}
	c.setModern(v, d)
	return nil
}

type discoverResult struct {
	SupportedVersions []string        `json:"supportedVersions"`
	Capabilities      json.RawMessage `json:"capabilities"`
	Instructions      string          `json:"instructions"`
	Meta              struct {
		ServerInfo mcp.Implementation `json:"io.modelcontextprotocol/serverInfo"`
	} `json:"_meta"`
}

// readDiscover accepts a DiscoverResult: resultType absent or complete, and
// supportedVersions an array of strings.
func readDiscover(res json.RawMessage) (discoverResult, bool) {
	var d discoverResult
	var shape struct {
		ResultType        *string         `json:"resultType"`
		SupportedVersions json.RawMessage `json:"supportedVersions"`
	}
	if json.Unmarshal(res, &shape) != nil || shape.SupportedVersions == nil || string(shape.SupportedVersions) == "null" {
		return d, false
	}
	if shape.ResultType != nil && *shape.ResultType != "complete" {
		return d, false
	}
	if json.Unmarshal(res, &d) != nil {
		var loose struct {
			SupportedVersions []string `json:"supportedVersions"`
		}
		if json.Unmarshal(res, &loose) != nil {
			return d, false
		}
		d = discoverResult{SupportedVersions: loose.SupportedVersions}
	}
	return d, true
}

func commonModern(theirs []string) string {
	for _, ours := range mcp.ModernVersions() { // newest first
		for _, v := range theirs {
			if v == ours {
				return ours
			}
		}
	}
	return ""
}

func anyLegacy(theirs []string) bool {
	for _, ours := range mcp.LegacyVersions() {
		for _, v := range theirs {
			if v == ours {
				return true
			}
		}
	}
	return false
}

func (c *Client) setModern(version string, d discoverResult) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.eraKnown, c.era, c.version = true, mcp.EraModern, version
	c.server, c.instructions, c.caps = d.Meta.ServerInfo, d.Instructions, d.Capabilities
}

func (c *Client) initialize(ctx context.Context) error {
	params := map[string]any{
		"protocolVersion": mcp.VersionLegacy2025_11_25,
		"capabilities":    map[string]any{},
		"clientInfo":      c.opts.Client,
	}
	res, err := c.call(ctx, "initialize", params, false)
	if err != nil {
		return fmt.Errorf("mcp: initialize: %w", err)
	}
	var r struct {
		ProtocolVersion json.RawMessage    `json:"protocolVersion"`
		Capabilities    json.RawMessage    `json:"capabilities"`
		ServerInfo      mcp.Implementation `json:"serverInfo"`
		Instructions    string             `json:"instructions"`
	}
	var version string
	if json.Unmarshal(res, &r) != nil || json.Unmarshal(r.ProtocolVersion, &version) != nil {
		return errors.New("mcp: initialize: the result has no protocolVersion string")
	}
	if !knownLegacy(version) {
		// Accepted anyway (architecture §4 decision 9).
		c.log.Warn("mcp: the server answered a protocol version this client does not know", "version", clip(version))
	}
	c.mu.Lock()
	c.eraKnown, c.era, c.version = true, mcp.EraLegacy, version
	c.server, c.instructions, c.caps = r.ServerInfo, r.Instructions, r.Capabilities
	c.mu.Unlock()
	note, _ := jsonw.Marshal(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	if err := c.conn.Send(ctx, note); err != nil {
		return fmt.Errorf("mcp: notifications/initialized: %w", err)
	}
	return nil
}

func knownLegacy(v string) bool {
	if v == "2025-03-26" {
		return true
	}
	for _, l := range mcp.LegacyVersions() {
		if l == v {
			return true
		}
	}
	return false
}

// modernMeta builds a modern request's _meta: the protocol keys win over the
// consumer's extra keys (which were already checked).
func (c *Client) modernMeta(version string, extra map[string]any) map[string]any {
	m := map[string]any{}
	for k, v := range extra {
		m[k] = v
	}
	m[mcp.MetaProtocolVersion] = version
	m[mcp.MetaClientCapabilities] = map[string]any{}
	if c.opts.Client.Name != "" {
		m[mcp.MetaClientInfo] = c.opts.Client
	}
	return m
}

// call sends one request and waits for its answer. One ctx covers the write
// and the wait. A JSON-RPC error comes back as *mcp.Error.
func (c *Client) call(ctx context.Context, method string, params map[string]any, cancelNotice bool) (json.RawMessage, error) {
	select {
	case <-c.done:
		return nil, c.closedErr()
	default:
	}
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	ch := make(chan answer, 1)
	c.pending[id] = ch
	c.mu.Unlock()
	forget := func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}

	msg, err := jsonw.Marshal(struct {
		JSONRPC string         `json:"jsonrpc"`
		ID      int64          `json:"id"`
		Method  string         `json:"method"`
		Params  map[string]any `json:"params,omitempty"`
	}{"2.0", id, method, params})
	if err != nil {
		forget()
		return nil, fmt.Errorf("%w: %v", ErrNotSent, err)
	}
	if err := c.conn.Send(ctx, msg); err != nil {
		forget()
		return nil, err
	}
	select {
	case a := <-ch:
		if a.err != nil {
			return nil, a.err
		}
		return a.result, nil
	case <-c.done:
		// An answer that arrived before reading ended is still the answer.
		select {
		case a := <-ch:
			if a.err != nil {
				return nil, a.err
			}
			return a.result, nil
		default:
		}
		forget()
		return nil, c.closedErr()
	case <-ctx.Done():
		forget()
		if cancelNotice && c.opts.CancelNotice {
			c.sendCancelled(id, ctx.Err())
		}
		return nil, ctx.Err()
	}
}

func (c *Client) sendCancelled(id int64, cause error) {
	reason := "cancelled"
	if errors.Is(cause, context.DeadlineExceeded) {
		reason = "timeout"
	}
	note, _ := jsonw.Marshal(map[string]any{"jsonrpc": "2.0", "method": "notifications/cancelled",
		"params": map[string]any{"requestId": id, "reason": reason}})
	cctx, cancel := context.WithTimeout(context.Background(), c.opts.CancelTimeout)
	defer cancel()
	if err := c.conn.Send(cctx, note); err != nil {
		c.log.Debug("mcp: notifications/cancelled was not sent", "err", err)
	}
}

func (c *Client) closedErr() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cause == nil {
		return ErrClosed
	}
	return fmt.Errorf("%w: %w", ErrClosed, c.cause)
}

// readLoop is the reader goroutine (design §4.4).
func (c *Client) readLoop() {
	dropped := 0
	for {
		line, err := c.conn.Recv()
		if err != nil {
			c.mu.Lock()
			c.cause = err
			c.mu.Unlock()
			close(c.done)
			if dropped > 0 {
				c.log.Debug("mcp: dropped unreadable lines", "count", dropped)
			}
			return
		}
		t := bytes.TrimSpace(line)
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method *string         `json:"method"`
			Result json.RawMessage `json:"result"`
			Error  *mcp.Error      `json:"error"`
		}
		if len(t) == 0 || t[0] != '{' || json.Unmarshal(t, &m) != nil {
			dropped++ // batches included: they are not read
			continue
		}
		switch {
		case m.Method != nil && m.ID != nil:
			c.peerRequest(*m.Method, m.ID)
		case m.Method != nil:
			// a notification: dropped
		case m.ID != nil:
			id, err := strconv.ParseInt(string(bytes.TrimSpace(m.ID)), 10, 64)
			if err != nil {
				continue
			}
			c.mu.Lock()
			ch := c.pending[id]
			delete(c.pending, id)
			c.mu.Unlock()
			if ch != nil {
				ch <- answer{result: m.Result, err: m.Error}
			}
		}
	}
}

// peerRequest answers a request from the server: in legacy (or while the era
// is not known), ping gets {} and anything else -32601; in modern nothing is
// written. Answers go to one writer goroutine through a small queue, never
// from the read loop, each under RefuseTimeout; when the queue is full the
// answer is dropped (design §4.4), so a flood of requests costs no memory.
func (c *Client) peerRequest(method string, id json.RawMessage) {
	c.mu.Lock()
	modern := c.eraKnown && c.era == mcp.EraModern
	c.mu.Unlock()
	if modern {
		c.log.Debug("mcp: dropped a request from a modern server", "method", clip(method))
		return
	}
	var msg []byte
	if method == "ping" {
		msg, _ = jsonw.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{}})
	} else {
		msg, _ = jsonw.Marshal(map[string]any{"jsonrpc": "2.0", "id": id,
			"error": &mcp.Error{Code: mcp.CodeMethodNotFound, Message: "method not supported"}})
	}
	select {
	case c.answers <- msg:
	default:
		c.log.Debug("mcp: dropped the answer to a server request (queue full)", "method", clip(method))
	}
}

// answerLoop writes the answers to the server's requests, one at a time.
func (c *Client) answerLoop() {
	for {
		select {
		case <-c.done:
			return
		case msg := <-c.answers:
			ctx, cancel := context.WithTimeout(context.Background(), c.opts.RefuseTimeout)
			_ = c.conn.Send(ctx, msg)
			cancel()
		}
	}
}

// Era is the era found by Open.
func (c *Client) Era() mcp.Era { c.mu.Lock(); defer c.mu.Unlock(); return c.era }

// Version is the protocol version in use.
func (c *Client) Version() string { c.mu.Lock(); defer c.mu.Unlock(); return c.version }

// Server is the server's self-reported identity.
func (c *Client) Server() mcp.Implementation { c.mu.Lock(); defer c.mu.Unlock(); return c.server }

// Instructions is the server's instructions, if any.
func (c *Client) Instructions() string { c.mu.Lock(); defer c.mu.Unlock(); return c.instructions }

// Capabilities is the server's capabilities object as sent.
func (c *Client) Capabilities() json.RawMessage {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.caps
}

// Done is closed when reading from the server has ended.
func (c *Client) Done() <-chan struct{} { return c.done }

// Err is why reading ended, or nil while it has not.
func (c *Client) Err() error {
	select {
	case <-c.done:
		return c.closedErr()
	default:
		return nil
	}
}

// Close closes the server's stdin; the server ends on EOF.
func (c *Client) Close() error { return c.conn.Close() }

// clip bounds a peer string quoted in a log or an error (design §1).
func clip(s string) string {
	if len(s) > 128 {
		s = s[:128]
	}
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return '?'
		}
		return r
	}, s)
}

type discardHandler struct{}

func (discardHandler) Enabled(context.Context, slog.Level) bool  { return false }
func (discardHandler) Handle(context.Context, slog.Record) error { return nil }
func (d discardHandler) WithAttrs([]slog.Attr) slog.Handler      { return d }
func (d discardHandler) WithGroup(string) slog.Handler           { return d }
