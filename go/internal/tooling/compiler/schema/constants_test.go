package schema

import (
	"go/parser"
	"go/token"
	"testing"

	"github.com/eleven-am/golem/go/internal/tooling/compiler/load"
)

func TestPackageStringConstantsIgnoreVariablesAndUnrelatedErrors(t *testing.T) {
	files := token.NewFileSet()
	source, err := parser.ParseFile(files, "schema.go", `package fixture
const (
	content = "con" + suffix
	suffix  = "tent"
	alias
	number  = 14
	wrong   = missing
)
type Space = string
const typed Space = alias
type Distinct string
const distinct Distinct = content
var variable = content
func incomplete() { GeneratedHandle.Do() }
`, 0)
	if err != nil {
		t.Fatal(err)
	}
	scope := packageConstantScope(&load.Package{ImportPath: "example.test/fixture", FileSet: files, Files: []load.File{{AST: source}}}, nil)
	for name, want := range map[string]string{"content": "content", "typed": "tent"} {
		if got, ok := stringConstant(scope, name); !ok || got != want {
			t.Fatalf("%s = %q, %t; want %q", name, got, ok, want)
		}
	}
	for _, name := range []string{"number", "wrong", "distinct", "variable", "undefined"} {
		if got, ok := stringConstant(scope, name); ok {
			t.Fatalf("%s was accepted as an embedding name: %q", name, got)
		}
	}
}
