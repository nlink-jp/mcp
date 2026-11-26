package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The test binary doubles as the server under test: with MCPPROBE_AS_SERVER
// set it runs "mcpprobe server" with the arguments in that variable.
func TestMain(m *testing.M) {
	if args := os.Getenv("MCPPROBE_AS_SERVER"); args != "" {
		os.Exit(run(context.Background(), strings.Fields(args), os.Stdin, os.Stdout, os.Stderr))
	}
	if os.Getenv("MCPPROBE_CHATTY") != "" {
		// A conformant modern server that keeps talking after tools/list.
		sc := bufio.NewScanner(os.Stdin)
		for sc.Scan() {
			var m struct {
				ID     json.RawMessage
				Method string
			}
			_ = json.Unmarshal(sc.Bytes(), &m)
			res := `{"resultType":"complete","supportedVersions":["2026-07-28"],"capabilities":{},"ttlMs":0,"cacheScope":"public"}`
			if m.Method == "tools/list" {
				res = `{"resultType":"complete","tools":[],"ttlMs":0,"cacheScope":"public"}`
			}
			os.Stdout.WriteString(`{"jsonrpc":"2.0","id":` + string(m.ID) + `,"result":` + res + "}\n")
			if m.Method == "tools/list" {
				for i := 0; i < 5000; i++ {
					os.Stdout.WriteString(`{"jsonrpc":"2.0","method":"notifications/message","params":{"level":"info","data":"` + strings.Repeat("x", 200) + `"}}` + "\n")
				}
			}
		}
		os.Exit(0)
	}
	if os.Getenv("MCPPROBE_CRASH") != "" {
		os.Exit(3) // a server that dies at once
	}
	os.Exit(m.Run())
}

type report struct {
	Outcome    string
	Version    string
	Violations []string
	Error      string
}

func runAgainst(t *testing.T, serverArgs string, clientArgs ...string) (report, int, string) {
	t.Helper()
	t.Setenv("MCPPROBE_AS_SERVER", serverArgs)
	var out, errb bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	args := append([]string{"client"}, clientArgs...)
	args = append(args, "--", os.Args[0])
	code := run(ctx, args, nil, &out, &errb)
	var r report
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		t.Fatalf("report %q: %v (stderr %s)", out.String(), err, errb.String())
	}
	return r, code, errb.String()
}

// Development plan 3.7: a dual-era client against a legacy server reports
// legacy.
func TestClientAgainstServer(t *testing.T) {
	r, code, _ := runAgainst(t, "server -era legacy -log "+filepath.Join(t.TempDir(), "rec.jsonl"), "-era", "dual", "-step-timeout", "2s", "-expect", "legacy")
	if r.Outcome != "legacy" || code != 0 {
		t.Errorf("outcome %s code %d error %s", r.Outcome, code, r.Error)
	}
	r, code, _ = runAgainst(t, "server -era dual", "-era", "modern", "-expect", "modern")
	if r.Outcome != "modern" || code != 0 {
		t.Errorf("outcome %s code %d error %s", r.Outcome, code, r.Error)
	}
	r, code, _ = runAgainst(t, "server -era modern", "-era", "legacy", "-expect", "modern")
	if r.Outcome != "failed" || code != 1 {
		t.Errorf("a mismatched -expect: outcome %s code %d", r.Outcome, code)
	}
}

func TestServerRecordGoesToStderrByDefault(t *testing.T) {
	_, _, stderr := runAgainst(t, "server -era dual", "-era", "dual")
	if !strings.Contains(stderr, `"dir":"in"`) || !strings.Contains(stderr, `"dir":"out"`) {
		t.Errorf("no record on stderr: %q", stderr)
	}
}

func TestServerRecordToAFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rec.jsonl")
	_, _, stderr := runAgainst(t, "server -era dual -log "+path, "-era", "dual")
	b, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(b), `"dir":"in"`) {
		t.Fatalf("record %q %v", b, err)
	}
	if strings.Contains(stderr, `"dir":"in"`) {
		t.Error("the record also went to stderr")
	}
}

// Knowledge: surface the child's exit status, not the pipe symptom.
func TestClientReportsTheExitStatus(t *testing.T) {
	t.Setenv("MCPPROBE_CRASH", "1")
	var out, errb bytes.Buffer
	run(context.Background(), []string{"client", "-era", "dual", "-step-timeout", "2s", "--", os.Args[0]}, nil, &out, &errb)
	var r report
	_ = json.Unmarshal(out.Bytes(), &r)
	if r.Outcome != "failed" || !strings.Contains(r.Error, "exit status 3") {
		t.Errorf("outcome %s error %q", r.Outcome, r.Error)
	}
}

func TestUsageErrors(t *testing.T) {
	var out, errb bytes.Buffer
	for _, args := range [][]string{
		{}, {"nope"}, {"server"}, {"server", "-era", "x"}, {"server", "-era", "legacy", "-unknown", "x"},
		{"client", "-era", "dual"}, {"client", "-era", "x", "--", "true"}, {"client", "-era", "dual", "-expect", "x", "--", "true"},
	} {
		if code := run(context.Background(), args, nil, &out, &errb); code != 2 {
			t.Errorf("%v: code %d", args, code)
		}
	}
}

// Review F1: a server that keeps writing after the probe is done does not
// stop the report.
func TestChattyServerDoesNotHang(t *testing.T) {
	t.Setenv("MCPPROBE_CHATTY", "1")
	var out, errb bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- run(context.Background(), []string{"client", "-era", "modern", "-step-timeout", "2s", "-expect", "modern", "--", os.Args[0]}, nil, &out, &errb)
	}()
	select {
	case code := <-done:
		if code != 0 || !strings.Contains(out.String(), `"outcome": "modern"`) {
			t.Errorf("code %d report %s", code, out.String())
		}
	case <-time.After(15 * time.Second):
		t.Fatal("mcpprobe client hung")
	}
}
