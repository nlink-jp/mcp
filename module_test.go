package mcp

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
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
// would not go back as it came. The check reads the syntax tree, not the
// text: it resolves the name encoding/json is imported under and refuses its
// Marshal, MarshalIndent and NewEncoder, and refuses encoding/json/v2 and
// jsontext outright. probe is excluded: it is written from the specification
// text on its own. JSON assembled by hand (fmt.Sprintf) is not detectable
// this way; review is what catches it.
func TestOnlyTheEncoderWritesJSON(t *testing.T) {
	refused := map[string]bool{"Marshal": true, "MarshalIndent": true, "NewEncoder": true}
	for _, dir := range []string{"client", "server", "httpwire", "wire"} {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil || len(files) == 0 {
			t.Fatalf("%s: %v (%d files)", dir, err, len(files))
		}
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, f, nil, parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			names := map[string]bool{}
			for _, imp := range file.Imports {
				path, _ := strconv.Unquote(imp.Path.Value)
				switch {
				case path == "encoding/json":
					name := "json"
					if imp.Name != nil {
						name = imp.Name.Name
					}
					names[name] = true
				case path == "encoding/json/v2" || strings.HasPrefix(path, "encoding/json/jsontext"):
					t.Errorf("%s imports %s; the module writes through internal/jsonw", f, path)
				}
			}
			ast.Inspect(file, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if id, ok := sel.X.(*ast.Ident); ok && names[id.Name] && refused[sel.Sel.Name] {
					t.Errorf("%s: %s.%s writes JSON outside internal/jsonw", fset.Position(sel.Pos()), id.Name, sel.Sel.Name)
				}
				return true
			})
		}
	}
}
