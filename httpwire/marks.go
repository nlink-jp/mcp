package httpwire

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"
)

// Mark is one x-mcp-header annotation: where the annotated property is (the
// chain of properties keys from the schema root) and the header name part.
type Mark struct {
	Path   []string
	Header string
}

const maxSchemaDepth = 128

// Keywords whose values are schemas (design §5.1), by the form of the value.
var (
	singleSchema = []string{"additionalProperties", "additionalItems", "contains", "not", "if", "then", "else",
		"propertyNames", "unevaluatedItems", "unevaluatedProperties", "contentSchema"}
	schemaArray = []string{"prefixItems", "oneOf", "anyOf", "allOf"}
	schemaMap   = []string{"patternProperties", "$defs", "definitions", "dependentSchemas", "dependencies"}
)

// ValidateMarks checks every x-mcp-header mark in a tool's inputSchema and
// returns where each one is (design §5.1, spec streamable-http §Schema
// Extension). An error means the tool definition is invalid and an HTTP
// client must drop the tool.
func ValidateMarks(inputSchema json.RawMessage) ([]Mark, error) {
	if !isObject(inputSchema) {
		return nil, fmt.Errorf("httpwire: inputSchema is not a JSON object")
	}
	w := &walker{seen: map[string]bool{}}
	if err := w.schema(inputSchema, nil, true, true, 0); err != nil {
		return nil, err
	}
	return w.marks, nil
}

type walker struct {
	marks []Mark
	seen  map[string]bool // lower-cased header names
}

func (w *walker) schema(raw json.RawMessage, path []string, reachable, root bool, depth int) error {
	if depth > maxSchemaDepth {
		return fmt.Errorf("httpwire: inputSchema nests deeper than %d", maxSchemaDepth)
	}
	if !isObject(raw) {
		return nil // a boolean schema, or a value that is not a schema
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return fmt.Errorf("httpwire: inputSchema: %w", err)
	}
	if v, ok := obj["x-mcp-header"]; ok {
		if err := w.mark(v, obj["type"], path, reachable && !root); err != nil {
			return err
		}
	}
	for _, k := range sortedKeys(obj) {
		v := obj[k]
		switch {
		case k == "properties":
			if err := w.eachInMap(v, path, reachable, true, depth); err != nil {
				return err
			}
		case k == "items":
			if isArray(v) {
				if err := w.eachInArray(v, path, depth); err != nil {
					return err
				}
			} else if err := w.schema(v, path, false, false, depth+1); err != nil {
				return err
			}
		case contains(singleSchema, k):
			if err := w.schema(v, path, false, false, depth+1); err != nil {
				return err
			}
		case contains(schemaArray, k):
			if err := w.eachInArray(v, path, depth); err != nil {
				return err
			}
		case contains(schemaMap, k):
			// dependencies' array values (lists of names) are not schemas;
			// schema() ignores anything that is not an object.
			if err := w.eachInMap(v, path, false, false, depth); err != nil {
				return err
			}
		}
	}
	return nil
}

func (w *walker) eachInMap(raw json.RawMessage, path []string, reachable, properties bool, depth int) error {
	if !isObject(raw) {
		return nil
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return fmt.Errorf("httpwire: inputSchema: %w", err)
	}
	for _, name := range sortedKeys(m) {
		childPath := path
		childReachable := false
		if properties {
			childPath = append(append([]string{}, path...), name)
			childReachable = reachable
		}
		if err := w.schema(m[name], childPath, childReachable, false, depth+1); err != nil {
			return err
		}
	}
	return nil
}

func (w *walker) eachInArray(raw json.RawMessage, path []string, depth int) error {
	if !isArray(raw) {
		return nil
	}
	var a []json.RawMessage
	if err := json.Unmarshal(raw, &a); err != nil {
		return fmt.Errorf("httpwire: inputSchema: %w", err)
	}
	for _, s := range a {
		if err := w.schema(s, path, false, false, depth+1); err != nil {
			return err
		}
	}
	return nil
}

func (w *walker) mark(raw, typ json.RawMessage, path []string, reachable bool) error {
	where := clip("/" + strings.Join(path, "/"))
	if !reachable {
		return fmt.Errorf("httpwire: x-mcp-header at %s is not reached through properties alone", where)
	}
	var name string
	if err := json.Unmarshal(raw, &name); err != nil || name == "" || !isToken(name) {
		return fmt.Errorf("httpwire: x-mcp-header at %s must be a non-empty HTTP token", where)
	}
	if !primitiveType(typ) {
		return fmt.Errorf("httpwire: x-mcp-header at %s marks a property that is not of type string, integer or boolean", where)
	}
	lower := strings.ToLower(name)
	if w.seen[lower] {
		return fmt.Errorf("httpwire: x-mcp-header %q is used twice (ignoring case)", clip(name))
	}
	w.seen[lower] = true
	w.marks = append(w.marks, Mark{Path: append([]string{}, path...), Header: name})
	return nil
}

// primitiveType accepts "string", "integer" or "boolean", or an array of those
// with "null" (but not "null" alone).
func primitiveType(raw json.RawMessage) bool {
	ok := func(s string) bool { return s == "string" || s == "integer" || s == "boolean" }
	var one string
	if json.Unmarshal(raw, &one) == nil {
		return ok(one)
	}
	var many []string
	if json.Unmarshal(raw, &many) != nil || len(many) == 0 {
		return false
	}
	nonNull := 0
	for _, s := range many {
		switch {
		case ok(s):
			nonNull++
		case s == "null":
		default:
			return false
		}
	}
	return nonNull > 0
}

// isToken reports RFC 9110 token syntax (1*tchar).
func isToken(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case strings.IndexByte("!#$%&'*+-.^_`|~", c) >= 0:
		default:
			return false
		}
	}
	return len(s) > 0
}

// clip bounds a peer value quoted in an error message: at most 128 bytes, on
// a rune boundary, control characters as '?' (design §1).
func clip(s string) string {
	if len(s) > 128 {
		cut := 128
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		s = s[:cut]
	}
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return '?'
		}
		return r
	}, s)
}

func isObject(raw json.RawMessage) bool {
	t := bytes.TrimSpace(raw)
	return len(t) > 0 && t[0] == '{'
}

func isArray(raw json.RawMessage) bool {
	t := bytes.TrimSpace(raw)
	return len(t) > 0 && t[0] == '['
}

func contains(list []string, s string) bool {
	for _, l := range list {
		if l == s {
			return true
		}
	}
	return false
}

func sortedKeys(m map[string]json.RawMessage) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
