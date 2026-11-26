package httpwire

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// Oracle: the five rows of spec streamable-http §Value Encoding, verbatim.
func TestEncodeValueSpecTable(t *testing.T) {
	cases := []struct{ in, want string }{
		{"us-west1", "us-west1"},
		{"Hello, 世界", "=?base64?SGVsbG8sIOS4lueVjA==?="},
		{" padded ", "=?base64?IHBhZGRlZCA=?="},
		{"line1\nline2", "=?base64?bGluZTEKbGluZTI=?="},
		{"=?base64?literal?=", "=?base64?PT9iYXNlNjQ/bGl0ZXJhbD89?="},
	}
	for _, c := range cases {
		if got := EncodeValue(c.in); got != c.want {
			t.Errorf("EncodeValue(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestEncodeValueEdges(t *testing.T) {
	for in, plain := range map[string]bool{
		"a\tb":           true,  // an inner tab is allowed
		"\tlead":         false, // leading tab
		"trail\t":        false,
		"del\x7f":        false,
		"":               true,
		"=?base64?x":     true, // only the full pattern is ambiguous
		"x?=":            true,
		"get_weather.v2": true,
	} {
		got := EncodeValue(in)
		if (got == in) != plain {
			t.Errorf("EncodeValue(%q) = %q, plain=%v", in, got, plain)
		}
	}
}

func TestParamValue(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		present bool
		bad     bool
	}{
		{`"us-west1"`, "us-west1", true, false},
		{`"a\nb"`, "a\nb", true, false},
		{`42`, "42", true, false},
		{`-7`, "-7", true, false},
		{`42.0`, "42", true, false},
		{`1e3`, "1000", true, false},
		{`9007199254740991`, "9007199254740991", true, false},
		{`-9007199254740991`, "-9007199254740991", true, false},
		{`9007199254740992`, "", false, true},
		{`1.5`, "", false, true},
		{`1.0000000000000000001`, "", false, true}, // review F9
		{`1e-400`, "", false, true},
		{`1e999999999`, "", false, true},
		{`4.2e1`, "42", true, false},
		{`-0`, "0", true, false},
		{`4/2`, "", false, true},
		{`0x10`, "", false, true},
		{`1.` + strings.Repeat("0", 100), "", false, true},
		{`1e400`, "", false, true},
		{`true`, "true", true, false},
		{`false`, "false", true, false},
		{`null`, "", false, false},
		{`{}`, "", false, true},
		{`[1]`, "", false, true},
	}
	for _, c := range cases {
		s, present, err := ParamValue(json.RawMessage(c.in))
		if c.bad {
			if !errors.Is(err, ErrUnmirrorable) {
				t.Errorf("ParamValue(%s): err %v, want ErrUnmirrorable", c.in, err)
			}
			continue
		}
		if err != nil || s != c.want || present != c.present {
			t.Errorf("ParamValue(%s) = %q %v %v", c.in, s, present, err)
		}
	}
}

// FuzzEncodeValue: the output is always header-safe, and decodes back.
func FuzzEncodeValue(f *testing.F) {
	for _, s := range []string{"us-west1", "Hello, 世界", " padded ", "=?base64?x?=", "\x00", ""} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		out := EncodeValue(s)
		if !headerSafe(out) {
			t.Fatalf("not header-safe: %q", out)
		}
		if out == s {
			return
		}
		if !strings.HasPrefix(out, sentinelPrefix) || !strings.HasSuffix(out, sentinelSuffix) {
			t.Fatalf("not the sentinel form: %q", out)
		}
		dec, err := base64.StdEncoding.DecodeString(strings.TrimSuffix(strings.TrimPrefix(out, sentinelPrefix), sentinelSuffix))
		if err != nil || string(dec) != s {
			t.Fatalf("does not decode back: %q", out)
		}
	})
}
