package httpwire

import (
	"encoding/json"
	"strings"
	"testing"
)

// The spec's own example (streamable-http §Schema Extension) passes.
func TestValidateMarksSpecExample(t *testing.T) {
	marks, err := ValidateMarks(json.RawMessage(`{
		"type": "object",
		"properties": {
			"region": {"type": "string", "description": "The region", "x-mcp-header": "Region"},
			"query": {"type": "string"}
		},
		"required": ["region", "query"]
	}`))
	if err != nil || len(marks) != 1 || marks[0].Header != "Region" || strings.Join(marks[0].Path, "/") != "region" {
		t.Fatalf("%+v %v", marks, err)
	}
}

func TestValidateMarksNestedAndNullable(t *testing.T) {
	marks, err := ValidateMarks(json.RawMessage(`{"type":"object","properties":{
		"repo":{"type":"object","properties":{
			"owner":{"type":"string","x-mcp-header":"Owner"},
			"count":{"type":["integer","null"],"x-mcp-header":"Count"},
			"flag":{"type":"boolean","x-mcp-header":"Flag_1.x~"}}}}}`))
	if err != nil || len(marks) != 3 {
		t.Fatalf("%+v %v", marks, err)
	}
	paths := []string{}
	for _, m := range marks {
		paths = append(paths, strings.Join(m.Path, "/")+"="+m.Header)
	}
	if strings.Join(paths, ",") != "repo/count=Count,repo/flag=Flag_1.x~,repo/owner=Owner" {
		t.Errorf("got %v", paths)
	}
}

// One counter-example per constraint (design §5.1).
func TestValidateMarksRejects(t *testing.T) {
	prop := func(p string) string { return `{"type":"object","properties":{"a":` + p + `}}` }
	cases := map[string]string{
		"empty value":             prop(`{"type":"string","x-mcp-header":""}`),
		"space in value":          prop(`{"type":"string","x-mcp-header":"a b"}`),
		"CR in value":             prop(`{"type":"string","x-mcp-header":"a\r"}`),
		"non-string value":        prop(`{"type":"string","x-mcp-header":5}`),
		"duplicate ignoring case": `{"type":"object","properties":{"a":{"type":"string","x-mcp-header":"Region"},"b":{"type":"string","x-mcp-header":"region"}}}`,
		"number type":             prop(`{"type":"number","x-mcp-header":"N"}`),
		"number in type array":    prop(`{"type":["number","null"],"x-mcp-header":"N"}`),
		"only null":               prop(`{"type":["null"],"x-mcp-header":"N"}`),
		"object type":             prop(`{"type":"object","x-mcp-header":"N"}`),
		"no type":                 prop(`{"x-mcp-header":"N"}`),
		"under items":             `{"type":"object","properties":{"a":{"type":"array","items":{"type":"string","x-mcp-header":"N"}}}}`,
		"under array items":       `{"type":"object","properties":{"a":{"type":"array","items":[{"type":"string","x-mcp-header":"N"}]}}}`,
		"under additionalItems":   `{"type":"object","properties":{"a":{"type":"array","additionalItems":{"type":"string","x-mcp-header":"N"}}}}`,
		"under dependencies":      `{"type":"object","dependencies":{"a":{"properties":{"b":{"type":"string","x-mcp-header":"N"}}}}}`,
		"under oneOf":             `{"type":"object","oneOf":[{"properties":{"a":{"type":"string","x-mcp-header":"N"}}}]}`,
		"under $defs":             `{"type":"object","properties":{"a":{"$ref":"#/$defs/s"}},"$defs":{"s":{"type":"string","x-mcp-header":"N"}}}`,
		"under definitions":       `{"type":"object","properties":{"a":{"$ref":"#/definitions/s"}},"definitions":{"s":{"type":"string","x-mcp-header":"N"}}}`,
		"under additionalProps":   `{"type":"object","additionalProperties":{"type":"string","x-mcp-header":"N"}}`,
		"under patternProps":      `{"type":"object","patternProperties":{"^a":{"type":"string","x-mcp-header":"N"}}}`,
		"under if":                `{"type":"object","if":{"properties":{"a":{"type":"string","x-mcp-header":"N"}}}}`,
		"on the root":             `{"type":"string","x-mcp-header":"N"}`,
		"too deep":                `{"type":"object","properties":{"a":` + strings.Repeat(`{"type":"object","properties":{"a":`, 130) + `{"type":"string"}` + strings.Repeat(`}}`, 130) + `}}`,
		"not an object":           `[]`,
	}
	for name, schema := range cases {
		if _, err := ValidateMarks(json.RawMessage(schema)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestValidateMarksIgnoresData(t *testing.T) {
	marks, err := ValidateMarks(json.RawMessage(`{"type":"object","properties":{"a":{"type":"object","default":{"x-mcp-header":"N"},"examples":[{"x-mcp-header":"M"}],"enum":[{"x-mcp-header":"E"}]}},"dependencies":{"a":["b"]}}`))
	if err != nil || len(marks) != 0 {
		t.Errorf("%+v %v", marks, err)
	}
	// A property literally named x-mcp-header is a property, not a mark.
	marks, err = ValidateMarks(json.RawMessage(`{"type":"object","properties":{"x-mcp-header":{"type":"string"}}}`))
	if err != nil || len(marks) != 0 {
		t.Errorf("%+v %v", marks, err)
	}
}

func FuzzValidateMarks(f *testing.F) {
	for _, s := range []string{
		`{"type":"object","properties":{"a":{"type":"string","x-mcp-header":"A"}}}`,
		`{"items":[{"x-mcp-header":"x"}],"oneOf":[true,false]}`,
		`{"properties":{"a":{"properties":{"b":{"type":["integer","null"],"x-mcp-header":"B"}}}}}`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		marks, err := ValidateMarks(b)
		if err == nil {
			for _, m := range marks {
				if !isToken(m.Header) {
					t.Fatalf("accepted a bad header %q", m.Header)
				}
			}
		}
	})
}

// Review F6 / design §1: peer values in error messages are bounded and clean.
func TestMarkErrorsAreBounded(t *testing.T) {
	long := strings.Repeat(`p\n`, 2000) // an escaped newline inside the JSON string, so the JSON is valid
	_, err := ValidateMarks(json.RawMessage(`{"type":"object","properties":{"` + long + `":{"type":"number","x-mcp-header":"N"}}}`))
	if err == nil || !strings.Contains(err.Error(), "not of type") || len(err.Error()) > 300 || strings.Contains(err.Error(), "\n") {
		t.Errorf("error of %d bytes: %q", len(err.Error()), err)
	}
}
