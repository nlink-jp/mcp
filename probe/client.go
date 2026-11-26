package probe

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"time"
)

// ClientKind is the era a probe client speaks.
type ClientKind int

const (
	ClientLegacyOnly ClientKind = iota
	ClientDual
	ClientModernOnly
)

func (k ClientKind) String() string {
	if k < 0 || k > ClientModernOnly {
		return "unknown"
	}
	return [...]string{"legacy", "dual", "modern"}[k]
}

// ClientOptions configure a probe client.
type ClientOptions struct {
	StepTimeout    time.Duration // per step, covering its write and its wait; default 5s
	RequestVersion string        // the version LegacyOnly asks for in initialize; default 2025-11-25
}

// Step is one exchange.
type Step struct {
	Sent     string `json:"sent"`
	Received string `json:"received,omitempty"`
	Millis   int64  `json:"ms"`
	Note     string `json:"note,omitempty"`
}

// Report is what a probe client found.
type Report struct {
	Kind       string   `json:"kind"`
	Outcome    string   `json:"outcome"` // "modern", "legacy" or "failed"
	Version    string   `json:"version,omitempty"`
	Steps      []Step   `json:"steps"`
	Violations []string `json:"violations"`
	Warnings   []string `json:"warnings"`
	Error      string   `json:"error,omitempty"`
}

// Real MCP revisions, from the specification's history; a version not on
// this list that comes back unchanged from initialize is an echo.
var realLegacyVersions = map[string]bool{"2024-11-05": true, "2025-03-26": true, "2025-06-18": true, "2025-11-25": true}

type answer struct {
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	} `json:"error"`
}

type prober struct {
	out     io.Writer
	lines   chan string
	readErr chan error
	timeout time.Duration
	nextID  int
	report  *Report
}

// errTimeout is a step that got no answer in time.
var errTimeout = errors.New("no answer within the step timeout")

// Run drives one probe client against a server whose stdout is in and whose
// stdin is out (design §6.2).
func Run(ctx context.Context, kind ClientKind, in io.Reader, out io.Writer, opts ClientOptions) Report {
	if opts.StepTimeout <= 0 {
		opts.StepTimeout = 5 * time.Second
	}
	if opts.RequestVersion == "" {
		opts.RequestVersion = latestLegacy
	}
	rep := Report{Kind: kind.String(), Steps: []Step{}, Violations: []string{}, Warnings: []string{}}
	p := &prober{out: out, lines: make(chan string, 64), readErr: make(chan error, 1), timeout: opts.StepTimeout, report: &rep}
	finished := make(chan struct{})
	defer close(finished)
	go func() {
		sc := bufio.NewScanner(in)
		sc.Buffer(make([]byte, 64<<10), 16<<20)
		for sc.Scan() {
			select {
			case p.lines <- sc.Text():
			case <-finished:
				// Run is over: keep draining, so a chatty server never
				// blocks on its stdout, and drop what it says.
			}
		}
		select {
		case p.readErr <- errors.New("the server closed its stdout, or sent a line over 16 MiB"):
		default:
		}
		// A line over the scanner's cap stops it: drain the rest unread, so
		// the server never blocks on its stdout.
		_, _ = io.Copy(io.Discard, in)
	}()

	var err error
	switch kind {
	case ClientLegacyOnly:
		err = p.legacy(ctx, opts.RequestVersion)
	case ClientDual:
		err = p.dual(ctx, true)
	case ClientModernOnly:
		err = p.dual(ctx, false)
	}
	if err != nil {
		rep.Outcome = "failed"
		rep.Error = err.Error()
	}
	return rep
}

// call sends one request and waits for the answer with its id. Lines that
// are not that answer (notifications, requests from the server) are skipped.
func (p *prober) call(ctx context.Context, method string, params map[string]any) (answer, error) {
	p.nextID++
	id := p.nextID
	msg, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	step := Step{Sent: string(msg)}
	begin := time.Now()
	defer func() {
		step.Millis = time.Since(begin).Milliseconds()
		p.report.Steps = append(p.report.Steps, step)
	}()
	sctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	if err := p.send(sctx, msg); err != nil {
		step.Note = err.Error()
		return answer{}, err
	}
	want := strconv.Itoa(id)
	for {
		select {
		case <-sctx.Done():
			if ctx.Err() != nil {
				return answer{}, ctx.Err()
			}
			step.Note = errTimeout.Error()
			return answer{}, errTimeout
		case err := <-p.readErr:
			p.readErr <- err // later steps see it too
			step.Note = err.Error()
			return answer{}, err
		case line := <-p.lines:
			var m struct {
				ID     json.RawMessage `json:"id"`
				Method *string         `json:"method"`
			}
			if json.Unmarshal([]byte(line), &m) != nil || m.Method != nil || string(m.ID) != want {
				continue
			}
			step.Received = line
			var a answer
			if err := json.Unmarshal([]byte(line), &a); err != nil {
				return answer{}, fmt.Errorf("unreadable answer: %v", err)
			}
			return a, nil
		}
	}
}

func (p *prober) notify(ctx context.Context, method string) error {
	msg, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": method})
	p.report.Steps = append(p.report.Steps, Step{Sent: string(msg)})
	sctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	return p.send(sctx, msg)
}

// send writes one line; the step timeout covers the write too (a server that
// stops reading its stdin must not hold the probe).
func (p *prober) send(ctx context.Context, msg []byte) error {
	done := make(chan error, 1)
	go func() {
		_, err := p.out.Write(append(msg, '\n'))
		done <- err
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return errors.New("the write did not finish within the step timeout")
	}
}

func (p *prober) violation(s string) { p.report.Violations = append(p.report.Violations, s) }
func (p *prober) warning(s string)   { p.report.Warnings = append(p.report.Warnings, s) }

func (p *prober) legacy(ctx context.Context, requested string) error {
	a, err := p.call(ctx, "initialize", map[string]any{"protocolVersion": requested, "capabilities": map[string]any{},
		"clientInfo": map[string]string{"name": "mcpprobe", "version": "0"}})
	if err != nil {
		return fmt.Errorf("initialize: %w", err)
	}
	if a.Error != nil {
		return fmt.Errorf("initialize: error %d: %s", a.Error.Code, a.Error.Message)
	}
	var r struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if json.Unmarshal(a.Result, &r) != nil || r.ProtocolVersion == "" {
		p.violation("initialize: the result has no protocolVersion")
		return errors.New("initialize: no protocolVersion")
	}
	if !realLegacyVersions[requested] && r.ProtocolVersion == requested {
		p.violation("echo: initialize answered the requested version " + requested + ", which is not a real legacy revision")
	}
	p.report.Version = r.ProtocolVersion
	if err := p.notify(ctx, "notifications/initialized"); err != nil {
		return fmt.Errorf("notifications/initialized: %w", err)
	}
	a, err = p.call(ctx, "tools/list", map[string]any{})
	if err != nil {
		return fmt.Errorf("tools/list: %w", err)
	}
	if a.Error != nil {
		return fmt.Errorf("tools/list: error %d: %s", a.Error.Code, a.Error.Message)
	}
	var l struct {
		Tools []json.RawMessage `json:"tools"`
	}
	if json.Unmarshal(a.Result, &l) != nil || l.Tools == nil {
		return errors.New("tools/list: the result has no tools array")
	}
	p.report.Outcome = "legacy"
	return nil
}

func modernMeta() map[string]any {
	return map[string]any{keyVersion: modernVersion, keyCaps: map[string]any{},
		"io.modelcontextprotocol/clientInfo": map[string]string{"name": "mcpprobe", "version": "0"}}
}

// dual runs the dual-era client (fallback true) or the modern-only client.
func (p *prober) dual(ctx context.Context, fallback bool) error {
	a, err := p.call(ctx, "server/discover", map[string]any{"_meta": modernMeta()})
	if err != nil && !errors.Is(err, errTimeout) {
		return fmt.Errorf("server/discover: %w", err)
	}
	switch {
	case err == nil && a.Error == nil:
		var d struct {
			SupportedVersions []string `json:"supportedVersions"`
		}
		if json.Unmarshal(a.Result, &d) != nil || d.SupportedVersions == nil {
			// A result to server/discover is a modern server's answer, and a
			// DiscoverResult's supportedVersions MUST be an array of strings.
			p.violation("server/discover: supportedVersions is not an array of strings")
		}
		if json.Unmarshal(a.Result, &d) == nil && d.SupportedVersions != nil && contains(d.SupportedVersions, modernVersion) {
			p.checkModern("server/discover", a.Result, true)
			return p.modernList(ctx)
		}
		if !fallback {
			return errors.New("server/discover: no DiscoverResult offering " + modernVersion)
		}
	case err == nil && a.Error.Code == -32022:
		var d struct {
			Supported []string `json:"supported"`
		}
		_ = json.Unmarshal(a.Error.Data, &d)
		if contains(d.Supported, modernVersion) {
			return p.modernList(ctx)
		}
		return errors.New("server/discover: -32022 and no version in common")
	case err == nil && (a.Error.Code == -32020 || a.Error.Code == -32021):
		return fmt.Errorf("server/discover: modern error %d: %s", a.Error.Code, a.Error.Message)
	}
	// Any other error, or no answer: a legacy server.
	if !fallback {
		if err != nil {
			return fmt.Errorf("server/discover: %w (the server is not modern)", err)
		}
		return fmt.Errorf("server/discover: error %d (the server is not modern)", a.Error.Code)
	}
	return p.legacy(ctx, latestLegacy)
}

func (p *prober) modernList(ctx context.Context) error {
	a, err := p.call(ctx, "tools/list", map[string]any{"_meta": modernMeta()})
	if err != nil {
		return fmt.Errorf("tools/list: %w", err)
	}
	if a.Error != nil {
		return fmt.Errorf("tools/list: error %d: %s", a.Error.Code, a.Error.Message)
	}
	var l struct {
		Tools []json.RawMessage `json:"tools"`
	}
	if json.Unmarshal(a.Result, &l) != nil || l.Tools == nil {
		return errors.New("tools/list: the result has no tools array")
	}
	p.checkModern("tools/list", a.Result, true)
	p.report.Outcome = "modern"
	p.report.Version = modernVersion
	return nil
}

// checkModern applies the MUSTs (violations) and SHOULDs (warnings) of a
// modern result (spec basic §ResultType, caching §Cacheable Results, _meta
// §Per-response protocol fields).
func (p *prober) checkModern(what string, res json.RawMessage, cacheable bool) {
	var r struct {
		ResultType *string                    `json:"resultType"`
		TTLMs      *float64                   `json:"ttlMs"`
		CacheScope *string                    `json:"cacheScope"`
		Meta       map[string]json.RawMessage `json:"_meta"`
	}
	if json.Unmarshal(res, &r) != nil {
		p.violation(what + ": the result is not an object")
		return
	}
	if r.ResultType == nil || *r.ResultType != "complete" {
		p.violation(what + `: resultType is not "complete"`)
	}
	if cacheable {
		if r.TTLMs == nil || *r.TTLMs < 0 {
			p.violation(what + ": ttlMs is missing or negative")
		}
		if r.CacheScope == nil || (*r.CacheScope != "public" && *r.CacheScope != "private") {
			p.violation(what + ": cacheScope is not public or private")
		}
	}
	if _, ok := r.Meta[keyServerInfo]; !ok {
		p.warning(what + ": no serverInfo in _meta")
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// Expect is the outcome the compatibility matrix of spec versioning gives for
// a client kind against a server kind (design §6.3).
func Expect(c ClientKind, s ServerKind) string {
	table := [3][3]string{
		ClientLegacyOnly: {ServerLegacy: "legacy", ServerDual: "legacy", ServerModernOnly: "failed"},
		ClientDual:       {ServerLegacy: "legacy", ServerDual: "modern", ServerModernOnly: "modern"},
		ClientModernOnly: {ServerLegacy: "failed", ServerDual: "modern", ServerModernOnly: "modern"},
	}
	return table[c][s]
}
