package mcp

import (
	"go/ast"
	goparser "go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The reference manual describes every exported name of every package, in
// both languages (development plan, Phase 4). A name added to the code
// without a mention in its package's section is caught here; the text of a
// section is kept true by hand, in the same commit as the behaviour.
func TestTheReferenceNamesEveryExportedName(t *testing.T) {
	packages := map[string]string{ // import path → directory
		"github.com/nlink-jp/mcp":          ".",
		"github.com/nlink-jp/mcp/wire":     "wire",
		"github.com/nlink-jp/mcp/server":   "server",
		"github.com/nlink-jp/mcp/client":   "client",
		"github.com/nlink-jp/mcp/httpwire": "httpwire",
		"github.com/nlink-jp/mcp/probe":    "probe",
	}
	total := 0
	for _, doc := range []string{"docs/en/reference.md", "docs/ja/reference.ja.md"} {
		b, err := os.ReadFile(doc)
		if err != nil {
			t.Fatal(err)
		}
		sections := splitByPackage(string(b))
		for path, dir := range packages {
			section, ok := sections[path]
			if !ok {
				t.Errorf("%s has no section for package %s", doc, path)
				continue
			}
			names := exportedNames(t, dir)
			total += len(names)
			for _, w := range names {
				if !strings.Contains(section, w) {
					t.Errorf("%s, package %s: nothing for %s", doc, path, w)
				}
			}
		}
	}
	if total < 2*100 {
		t.Fatalf("found only %d names in both documents; the parse is wrong", total)
	}
}

// splitByPackage cuts the manual at its "## Package `path`" headings.
func splitByPackage(doc string) map[string]string {
	out := map[string]string{}
	parts := strings.Split(doc, "\n## Package `")
	for _, p := range parts[1:] {
		end := strings.Index(p, "`")
		if end < 0 {
			continue
		}
		out[p[:end]] = p[end:]
	}
	return out
}

// exportedNames returns what the manual must mention for one package:
// "`Name(" for a function, "`(T) Name(" or "`(*T) Name(" for a method,
// "`type Name`" for a type, and "`Name`" for a constant or variable.
func exportedNames(t *testing.T, dir string) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := goparser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range f.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if !d.Name.IsExported() {
					continue
				}
				if d.Recv == nil {
					want = append(want, "`"+d.Name.Name+"(")
					continue
				}
				recv, star := d.Recv.List[0].Type, ""
				if s, ok := recv.(*ast.StarExpr); ok {
					recv, star = s.X, "*"
				}
				if id, ok := recv.(*ast.Ident); ok && id.IsExported() {
					want = append(want, "`("+star+id.Name+") "+d.Name.Name+"(")
				}
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					switch s := spec.(type) {
					case *ast.TypeSpec:
						if s.Name.IsExported() {
							want = append(want, "`type "+s.Name.Name+"`")
						}
					case *ast.ValueSpec:
						for _, n := range s.Names {
							if n.IsExported() {
								want = append(want, "`"+n.Name+"`")
							}
						}
					}
				}
			}
		}
	}
	return want
}
