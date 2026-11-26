// Command mcpprobe runs the probe servers and clients of package probe
// (design §6.5), to verify an MCP server or client and to measure real peers
// such as Claude Code. It is run with go run; no binary is distributed.
//
//	mcpprobe server -era legacy|dual|modern [-unknown method-not-found|invalid-params|silent] [-log FILE]
//	mcpprobe client -era legacy|dual|modern [-step-timeout 5s] [-request-version V] [-expect legacy|modern|failed] -- COMMAND [ARGS...]
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"time"

	"github.com/nlink-jp/mcp/probe"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

const usage = `usage:
  mcpprobe server -era legacy|dual|modern [-unknown method-not-found|invalid-params|silent] [-log FILE]
  mcpprobe client -era legacy|dual|modern [-step-timeout 5s] [-request-version V] [-expect legacy|modern|failed] -- COMMAND [ARGS...]
`

func run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	switch args[0] {
	case "server":
		return runServer(ctx, args[1:], stdin, stdout, stderr)
	case "client":
		return runClient(ctx, args[1:], stdout, stderr)
	}
	fmt.Fprint(stderr, usage)
	return 2
}

func runServer(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("server", flag.ContinueOnError)
	fs.SetOutput(stderr)
	era := fs.String("era", "", "legacy, dual or modern")
	unknown := fs.String("unknown", "method-not-found", "legacy only: method-not-found, invalid-params or silent")
	logPath := fs.String("log", "", "append the line record to this file (default: stderr)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	kind, ok := map[string]probe.ServerKind{"legacy": probe.ServerLegacy, "dual": probe.ServerDual, "modern": probe.ServerModernOnly}[*era]
	if !ok {
		fmt.Fprintln(stderr, "mcpprobe server: -era must be legacy, dual or modern")
		return 2
	}
	switch *unknown {
	case "method-not-found", "invalid-params", "silent":
	default:
		fmt.Fprintln(stderr, "mcpprobe server: -unknown must be method-not-found, invalid-params or silent")
		return 2
	}
	var log io.Writer = stderr
	if *logPath != "" {
		f, err := os.OpenFile(*logPath, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
		if err != nil {
			fmt.Fprintln(stderr, "mcpprobe server:", err)
			return 1
		}
		defer f.Close()
		log = f
	}
	if err := probe.Serve(ctx, kind, stdin, stdout, probe.ServerOptions{UnknownBeforeInit: *unknown, Log: log}); err != nil {
		fmt.Fprintln(stderr, "mcpprobe server:", err)
		return 1
	}
	return 0
}

func runClient(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("client", flag.ContinueOnError)
	fs.SetOutput(stderr)
	era := fs.String("era", "", "legacy, dual or modern")
	stepTimeout := fs.Duration("step-timeout", 5*time.Second, "per step, covering its write and its wait")
	requestVersion := fs.String("request-version", "", "the version the legacy client asks for (default 2025-11-25)")
	expect := fs.String("expect", "", "exit 1 unless the outcome is this: legacy, modern or failed")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	kind, ok := map[string]probe.ClientKind{"legacy": probe.ClientLegacyOnly, "dual": probe.ClientDual, "modern": probe.ClientModernOnly}[*era]
	if !ok {
		fmt.Fprintln(stderr, "mcpprobe client: -era must be legacy, dual or modern")
		return 2
	}
	switch *expect {
	case "", "legacy", "modern", "failed":
	default:
		fmt.Fprintln(stderr, "mcpprobe client: -expect must be legacy, modern or failed")
		return 2
	}
	command := fs.Args()
	if len(command) == 0 {
		fmt.Fprintln(stderr, "mcpprobe client: give the server command after --")
		return 2
	}

	cmd := exec.Command(command[0], command[1:]...)
	ownGroup(cmd)
	cmd.Stderr = stderr
	childIn, err := cmd.StdinPipe()
	if err != nil {
		fmt.Fprintln(stderr, "mcpprobe client:", err)
		return 1
	}
	childOut, err := cmd.StdoutPipe()
	if err != nil {
		fmt.Fprintln(stderr, "mcpprobe client:", err)
		return 1
	}
	if err := cmd.Start(); err != nil {
		fmt.Fprintln(stderr, "mcpprobe client:", err)
		return 1
	}

	// The child's stdout is copied through a pipe we own, so we know when it
	// has been read to the end: cmd.Wait is called only after that (knowledge:
	// surface the exit status, and never race Wait with the pipe reads).
	pr, pw := io.Pipe()
	copied := make(chan struct{})
	go func() {
		_, _ = io.Copy(pw, childOut)
		pw.Close()
		close(copied)
	}()

	rep := probe.Run(ctx, kind, pr, childIn, probe.ClientOptions{StepTimeout: *stepTimeout, RequestVersion: *requestVersion})
	// Run's reader keeps draining pr after Run returns, so a server that keeps
	// talking never blocks the copy below (review F1).

	_ = childIn.Close()
	exitedAlone := false
	select {
	case <-copied: // the child closed its stdout on its own
		exitedAlone = rep.Outcome == "failed"
	case <-time.After(time.Second):
	}
	killGroup(cmd)
	<-copied
	waitErr := cmd.Wait()
	if exitedAlone && waitErr != nil {
		var ee *exec.ExitError
		if errors.As(waitErr, &ee) {
			rep.Error = fmt.Sprintf("%s (the server exited: %s)", rep.Error, ee.ProcessState.String())
		}
	}

	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
	if (*expect != "" && rep.Outcome != *expect) || len(rep.Violations) > 0 {
		return 1
	}
	return 0
}
