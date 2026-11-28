package mcp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The protocol layer of every in-house MCP implementation is standard library
// only (ADR-030 §Alternatives). A require line would hand a third-party
// dependency to all of them at once.
func TestTheModuleRequiresNothing(t *testing.T) {
	b, err := os.ReadFile("go.mod")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "require") {
			t.Fatalf("go.mod gained a dependency: %q", line)
		}
	}
}

// Design §1: the module writes with one encoder that keeps HTML characters.
// json.Marshal escapes them even inside a json.RawMessage, so a received id
// would not go back as it came. probe is excluded: it is written from the
// specification text on its own.
func TestOnlyTheEncoderWritesJSON(t *testing.T) {
	for _, dir := range []string{"client", "server", "httpwire", "wire"} {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil || len(files) == 0 {
			t.Fatalf("%s: %v (%d files)", dir, err, len(files))
		}
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			for i, line := range strings.Split(string(b), "\n") {
				code := strings.TrimSpace(line)
				if strings.HasPrefix(code, "//") {
					continue
				}
				if strings.Contains(code, "json.Marshal") || strings.Contains(code, "json.NewEncoder") {
					t.Errorf("%s:%d writes JSON outside internal/jsonw: %s", f, i+1, code)
				}
			}
		}
	}
}
