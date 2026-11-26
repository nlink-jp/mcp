package mcp_test

import (
	"context"
	"encoding/json"
	"io"
	"testing"
	"time"

	"github.com/nlink-jp/mcp"
	"github.com/nlink-jp/mcp/client"
	"github.com/nlink-jp/mcp/probe"
	"github.com/nlink-jp/mcp/server"
)

// Development plan 3.6 / design §6.4: the module's ToolServer against the
// three probe clients, and the module's Client against the three probe
// servers (the legacy one in all three of its unknown-method modes).

func TestToolServerAgainstProbeClients(t *testing.T) {
	for _, kind := range []probe.ClientKind{probe.ClientLegacyOnly, probe.ClientDual, probe.ClientModernOnly} {
		s, err := server.New(server.Info{Server: mcp.Implementation{Name: "it", Version: "0"}}, server.Options{})
		if err != nil {
			t.Fatal(err)
		}
		_ = s.AddTool(server.Tool{Name: "t", InputSchema: json.RawMessage(`{"type":"object"}`)},
			func(context.Context, *server.Request) (*server.Result, error) { return &server.Result{}, nil })
		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		ctx, cancel := context.WithCancel(context.Background())
		go func() { _ = s.Serve(ctx, inR, outW); outW.Close() }()
		r := probe.Run(ctx, kind, outR, inW, probe.ClientOptions{StepTimeout: 2 * time.Second})
		cancel()
		inW.Close()
		if want := probe.Expect(kind, probe.ServerDual); r.Outcome != want || len(r.Violations) != 0 || len(r.Warnings) != 0 {
			t.Errorf("%v probe client: outcome %s (want %s), violations %v, warnings %v, error %s", kind, r.Outcome, want, r.Violations, r.Warnings, r.Error)
		}
	}
	// The echo check: a request for a version that is not a legacy revision.
	s, _ := server.New(server.Info{}, server.Options{})
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = s.Serve(ctx, inR, outW); outW.Close() }()
	defer inW.Close()
	r := probe.Run(ctx, probe.ClientLegacyOnly, outR, inW, probe.ClientOptions{RequestVersion: "2026-07-28"})
	if len(r.Violations) != 0 || r.Version != "2025-11-25" {
		t.Errorf("echo check: %v %q", r.Violations, r.Version)
	}
}

func TestClientAgainstProbeServers(t *testing.T) {
	cases := []struct {
		kind probe.ServerKind
		mode string
	}{
		{probe.ServerLegacy, "method-not-found"},
		{probe.ServerLegacy, "invalid-params"},
		{probe.ServerLegacy, "silent"},
		{probe.ServerDual, ""},
		{probe.ServerModernOnly, ""},
	}
	for _, c := range cases {
		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			_ = probe.Serve(ctx, c.kind, inR, outW, probe.ServerOptions{UnknownBeforeInit: c.mode})
			outW.Close()
		}()
		kill := func() { cancel(); inR.Close(); outW.Close() }
		conn, err := client.NewLineConn(outR, inW, kill, client.LineOptions{})
		if err != nil {
			t.Fatal(err)
		}
		octx, ocancel := context.WithTimeout(ctx, 5*time.Second)
		cl, err := client.Open(octx, conn, client.Options{Client: mcp.Implementation{Name: "it", Version: "0"}, ProbeTimeout: 300 * time.Millisecond})
		if err != nil {
			t.Fatalf("%v/%s: %v", c.kind, c.mode, err)
		}
		if want := probe.Expect(probe.ClientDual, c.kind); cl.Era().String() != want {
			t.Errorf("%v/%s: era %v, want %s", c.kind, c.mode, cl.Era(), want)
		}
		l, err := cl.ListTools(octx)
		if err != nil || len(l.Tools) != 1 || l.Tools[0].Name != "probe_echo" {
			t.Errorf("%v/%s: tools %+v %v", c.kind, c.mode, l, err)
		}
		r, err := cl.CallTool(octx, "probe_echo", map[string]any{"text": "x"}, nil)
		if err != nil || len(r.Content) != 1 {
			t.Errorf("%v/%s: call %+v %v", c.kind, c.mode, r, err)
		}
		ocancel()
		kill()
	}
}
