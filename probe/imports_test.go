package probe

import (
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

// The probes use no package of this module (architecture §4 decision 7): a
// misreading shared by the module and its probes would cancel out.
func TestProbesImportNothingOfTheModule(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		file, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range file.Imports {
			if strings.HasPrefix(strings.Trim(imp.Path.Value, `"`), "github.com/nlink-jp/mcp") {
				t.Errorf("%s imports %s", f, imp.Path.Value)
			}
		}
	}
}
