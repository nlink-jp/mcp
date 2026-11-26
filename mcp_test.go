package mcp

import (
	"encoding/json"
	"testing"
)

// Oracle: the Error Codes table of spec 2026-07-28 (basic §Error Codes).
func TestIsModernErrorCode(t *testing.T) {
	cases := []struct {
		code int
		want bool
	}{
		{-32019, false}, // legacy sub-range
		{-32020, true},  // HeaderMismatch
		{-32021, true},  // MissingRequiredClientCapability
		{-32022, true},  // UnsupportedProtocolVersion
		{-32023, false}, // reserved but undefined
		{-32099, false}, // reserved but undefined
		{-32601, false}, // JSON-RPC method not found
		{-32002, false}, // old resource-not-found
	}
	for _, c := range cases {
		if got := IsModernErrorCode(c.code); got != c.want {
			t.Errorf("IsModernErrorCode(%d) = %v, want %v", c.code, got, c.want)
		}
	}
}

// ADR-030 §3: the version lists, and 2025-03-26 is not offered.
func TestVersionLists(t *testing.T) {
	if got := ModernVersions(); len(got) != 1 || got[0] != "2026-07-28" {
		t.Errorf("ModernVersions() = %v", got)
	}
	legacy := LegacyVersions()
	want := []string{"2025-11-25", "2025-06-18", "2024-11-05"}
	if len(legacy) != len(want) {
		t.Fatalf("LegacyVersions() = %v", legacy)
	}
	for i := range want {
		if legacy[i] != want[i] {
			t.Errorf("LegacyVersions()[%d] = %q, want %q", i, legacy[i], want[i])
		}
	}
	for _, v := range legacy {
		if v == "2025-03-26" {
			t.Error("2025-03-26 must not be offered")
		}
	}
}

func TestVersionListsCannotBeChangedByCallers(t *testing.T) {
	l := LegacyVersions()
	l[0] = "1900-01-01"
	m := ModernVersions()
	m[0] = "1900-01-01"
	if LegacyVersions()[0] != "2025-11-25" || ModernVersions()[0] != "2026-07-28" {
		t.Error("a caller changed the module's version list")
	}
}

func TestErrorJSONShape(t *testing.T) {
	b, err := json.Marshal(&Error{Code: -32602, Message: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `{"code":-32602,"message":"x"}` {
		t.Errorf("got %s", b)
	}
	b, _ = json.Marshal(&Error{Code: -32022, Message: "y", Data: json.RawMessage(`{"supported":[]}`)})
	if string(b) != `{"code":-32022,"message":"y","data":{"supported":[]}}` {
		t.Errorf("got %s", b)
	}
}
