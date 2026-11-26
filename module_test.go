package mcp

import (
	"os"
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
