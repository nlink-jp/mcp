package mcp_test

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/nlink-jp/mcp"
	"github.com/nlink-jp/mcp/client"
	"github.com/nlink-jp/mcp/server"
)

// Development plan 2.8: the module's ToolServer and Client, joined with
// io.Pipe, round-trip tools/list and tools/call — modern through the probe,
// and legacy when the client is forced down the fallback path.

func startServer(t *testing.T) (stdin *io.PipeWriter, stdout *io.PipeReader, kill func()) {
	t.Helper()
	s, err := server.New(server.Info{Server: mcp.Implementation{Name: "it", Version: "0"}, Instructions: "integration"}, server.Options{})
	if err != nil {
		t.Fatal(err)
	}
	err = s.AddTool(server.Tool{Name: "echo", Description: "echoes", InputSchema: json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}}}`)},
		func(_ context.Context, r *server.Request) (*server.Result, error) {
			var a struct{ Text string }
			_ = json.Unmarshal(r.Arguments, &a)
			block, _ := json.Marshal(map[string]string{"type": "text", "text": r.Era.String() + ":" + a.Text + ":" + string(r.Meta["jp.nlink/work_dir"])})
			return &server.Result{Content: []json.RawMessage{block}}, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		_ = s.Serve(ctx, inR, outW)
		outW.Close()
	}()
	kill = func() {
		cancel()
		inR.CloseWithError(io.ErrClosedPipe)
		outW.Close()
	}
	t.Cleanup(kill)
	return inW, outR, kill
}

func roundTrip(t *testing.T, c *client.Client) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	l, err := c.ListTools(ctx)
	if err != nil || len(l.Tools) != 1 || l.Tools[0].Name != "echo" {
		t.Fatalf("ListTools: %+v %v", l, err)
	}
	r, err := c.CallTool(ctx, "echo", map[string]any{"text": "hi"}, map[string]any{"jp.nlink/work_dir": "/w"})
	if err != nil || r.IsError || len(r.Content) != 1 {
		t.Fatalf("CallTool: %+v %v", r, err)
	}
	var block struct{ Text string }
	_ = json.Unmarshal(r.Content[0], &block)
	return block.Text
}

func TestModernRoundTrip(t *testing.T) {
	stdin, stdout, kill := startServer(t)
	conn, err := client.NewLineConn(stdout, stdin, kill, client.LineOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := client.Open(ctx, conn, client.Options{Client: mcp.Implementation{Name: "it-client", Version: "0"}})
	if err != nil {
		t.Fatal(err)
	}
	if c.Era() != mcp.EraModern || c.Version() != "2026-07-28" || c.Server().Name != "it" || c.Instructions() != "integration" {
		t.Errorf("era %v version %q server %+v", c.Era(), c.Version(), c.Server())
	}
	if got := roundTrip(t, c); got != `modern:hi:"/w"` {
		t.Errorf("got %q", got)
	}
}

// silentProbeConn never delivers the modern probe, so to the client the
// server looks like a legacy one that does not answer unknown methods; the
// client falls back after ProbeTimeout and the dual-era server answers the
// handshake: the legacy path of the same pair, end to end.
type silentProbeConn struct{ client.Conn }

func (s silentProbeConn) Send(ctx context.Context, msg []byte) error {
	if strings.Contains(string(msg), `"server/discover"`) {
		return nil
	}
	return s.Conn.Send(ctx, msg)
}

func TestLegacyRoundTrip(t *testing.T) {
	stdin, stdout, kill := startServer(t)
	inner, err := client.NewLineConn(stdout, stdin, kill, client.LineOptions{})
	if err != nil {
		t.Fatal(err)
	}
	conn := silentProbeConn{inner}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := client.Open(ctx, conn, client.Options{Client: mcp.Implementation{Name: "it-client", Version: "0"}, ProbeTimeout: 100 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if c.Era() != mcp.EraLegacy || c.Version() != "2025-11-25" || c.Server().Name != "it" {
		t.Errorf("era %v version %q", c.Era(), c.Version())
	}
	if got := roundTrip(t, c); got != `legacy:hi:"/w"` {
		t.Errorf("got %q", got)
	}
}
