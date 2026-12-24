package methods

import (
	"context"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	modelcodegen "github.com/eleven-am/golem/go/internal/tooling/codegen/model"
)

const brokenDependencyPackage = "github.com/eleven-am/golem/go/internal/tooling/compiler/methods/testdata/brokendependency"

func TestInterpretReportsTheLoadErrorOfADependencyThatCannotBeListed(t *testing.T) {
	result := Interpret(context.Background(), Config{
		Dir: moduleDirectory(t),
		Compilation: ir.CompilationIR{Model: ir.ModelIR{FormatVersion: ir.ModelFormatVersion, Models: []ir.ModelDeclIR{{
			ID: "70000000000000000000000000000000", Go: ir.GoNamedTypeIR{PackagePath: brokenDependencyPackage, Name: "Item"}, LogicalName: "Item",
			Fields: []ir.FieldIR{{ID: "71000000000000000000000000000000", GoName: "ID", LogicalName: "ID", Kind: ir.FieldScalar, Scalar: &ir.ScalarFieldIR{Column: "id", Type: ir.LogicalTypeIR{Kind: ir.TypeInt64}}}},
		}}}},
		Packages: []modelcodegen.PackageSpec{{ImportPath: brokenDependencyPackage, PackageName: "brokendependency", Directory: fixtureDirectory(t, "brokendependency")}},
	})
	for _, diagnostic := range result.Diagnostics {
		if diagnostic.Code == TypeCheckCode && strings.Contains(diagnostic.Message, "found packages") && strings.Contains(diagnostic.Message, "brokendependency/split") {
			return
		}
	}
	t.Fatalf("diagnostics omit the dependency's own load error: %#v", result.Diagnostics)
}
