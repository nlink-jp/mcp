package probe

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// pair runs a probe client against a probe server over pipes.
func pair(t *testing.T, c ClientKind, s ServerKind, sopts ServerOptions, copts ClientOptions) Report {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		_ = Serve(ctx, s, inR, outW, sopts)
		outW.Close()
	}()
	defer inW.Close()
	return Run(ctx, c, outR, inW, copts)
}

// The nine pairings match the compatibility matrix (design §6.6).
func TestProbesAgreeWithTheMatrix(t *testing.T) {
	for _, c := range []ClientKind{ClientLegacyOnly, ClientDual, ClientModernOnly} {
		for _, s := range []ServerKind{ServerLegacy, ServerDual, ServerModernOnly} {
			r := pair(t, c, s, ServerOptions{}, ClientOptions{StepTimeout: 2 * time.Second})
			if want := Expect(c, s); r.Outcome != want {
				t.Errorf("%v client × %v server: %s (%s), want %s", c, s, r.Outcome, r.Error, want)
			}
			if r.Outcome != "failed" && len(r.Violations) != 0 {
				t.Errorf("%v × %v: violations %v", c, s, r.Violations)
			}
		}
	}
}

func TestLegacyUnknownMethodModes(t *testing.T) {
	for _, mode := range []string{"method-not-found", "invalid-params", "silent"} {
		r := pair(t, ClientDual, ServerLegacy, ServerOptions{UnknownBeforeInit: mode}, ClientOptions{StepTimeout: 300 * time.Millisecond})
		if r.Outcome != "legacy" {
			t.Errorf("%s: %s (%s)", mode, r.Outcome, r.Error)
		}
	}
	r := pair(t, ClientModernOnly, ServerLegacy, ServerOptions{UnknownBeforeInit: "silent"}, ClientOptions{StepTimeout: 300 * time.Millisecond})
	if r.Outcome != "failed" {
		t.Errorf("modern-only against a silent legacy server: %s", r.Outcome)
	}
}

func TestTheRecordHoldsEveryLine(t *testing.T) {
	log := &syncBuffer{}
	r := pair(t, ClientDual, ServerDual, ServerOptions{Log: log}, ClientOptions{})
	if r.Outcome != "modern" {
		t.Fatal(r.Error)
	}
	var in, out int
	sc := bufio.NewScanner(strings.NewReader(log.String()))
	for sc.Scan() {
		var e struct {
			T, Dir, Line string
		}
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil || e.T == "" {
			t.Fatalf("bad record %q", sc.Text())
		}
		switch e.Dir {
		case "in":
			in++
		case "out":
			out++
		}
	}
	if in != len(r.Steps) || out != len(r.Steps) {
		t.Errorf("recorded %d in, %d out; the client made %d steps", in, out, len(r.Steps))
	}
}

// Knowledge: a handshake-era initialize does not echo the requested version.
func TestEchoIsAViolation(t *testing.T) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	go func() { // an echoing legacy server
		sc := bufio.NewScanner(inR)
		for sc.Scan() {
			var m struct {
				ID     json.RawMessage
				Method string
				Params struct{ ProtocolVersion string }
			}
			_ = json.Unmarshal(sc.Bytes(), &m)
			switch m.Method {
			case "initialize":
				io.WriteString(outW, `{"jsonrpc":"2.0","id":`+string(m.ID)+`,"result":{"protocolVersion":"`+m.Params.ProtocolVersion+`","capabilities":{}}}`+"\n")
			case "tools/list":
				io.WriteString(outW, `{"jsonrpc":"2.0","id":`+string(m.ID)+`,"result":{"tools":[]}}`+"\n")
			}
		}
	}()
	defer inW.Close()
	r := Run(context.Background(), ClientLegacyOnly, outR, inW, ClientOptions{RequestVersion: "2026-07-28"})
	if len(r.Violations) != 1 || !strings.HasPrefix(r.Violations[0], "echo") {
		t.Errorf("violations %v", r.Violations)
	}
	// The real thing: the probe's own legacy server does not echo.
	r = pair(t, ClientLegacyOnly, ServerLegacy, ServerOptions{}, ClientOptions{RequestVersion: "2026-07-28"})
	if len(r.Violations) != 0 || r.Version != "2025-11-25" {
		t.Errorf("%v %q", r.Violations, r.Version)
	}
}

func TestAServerThatStopsReadingDoesNotHoldTheProbe(t *testing.T) {
	_, inW := io.Pipe() // nobody reads the server's stdin
	outR, _ := io.Pipe()
	begin := time.Now()
	r := Run(context.Background(), ClientDual, outR, inW, ClientOptions{StepTimeout: 200 * time.Millisecond})
	if r.Outcome != "failed" || time.Since(begin) > 2*time.Second {
		t.Errorf("%s after %v", r.Outcome, time.Since(begin))
	}
}

// Review F7 / design §6.2: a DiscoverResult without an array of versions is a
// violation.
func TestSupportedVersionsNotAnArrayIsAViolation(t *testing.T) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	go func() {
		sc := bufio.NewScanner(inR)
		for sc.Scan() {
			var m struct {
				ID     json.RawMessage
				Method string
			}
			_ = json.Unmarshal(sc.Bytes(), &m)
			switch m.Method {
			case "server/discover":
				io.WriteString(outW, `{"jsonrpc":"2.0","id":`+string(m.ID)+`,"result":{"resultType":"complete","supportedVersions":"2026-07-28"}}`+"\n")
			case "initialize":
				io.WriteString(outW, `{"jsonrpc":"2.0","id":`+string(m.ID)+`,"result":{"protocolVersion":"2025-11-25","capabilities":{}}}`+"\n")
			case "tools/list":
				io.WriteString(outW, `{"jsonrpc":"2.0","id":`+string(m.ID)+`,"result":{"tools":[]}}`+"\n")
			}
		}
	}()
	defer inW.Close()
	r := Run(context.Background(), ClientDual, outR, inW, ClientOptions{StepTimeout: time.Second})
	if len(r.Violations) != 1 || !strings.Contains(r.Violations[0], "supportedVersions") {
		t.Errorf("violations %v", r.Violations)
	}
}

func TestKindStringsOutOfRange(t *testing.T) {
	if ServerKind(9).String() != "unknown" || ClientKind(-1).String() != "unknown" {
		t.Error("out-of-range kinds")
	}
}
