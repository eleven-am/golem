package methods

import (
	"context"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	modelcodegen "github.com/eleven-am/golem/go/internal/tooling/codegen/model"
)

const (
	brokenDependencyPackage = "github.com/eleven-am/golem/go/internal/tooling/compiler/methods/testdata/brokendependency"
	staleDependencyPackage  = "github.com/eleven-am/golem/go/internal/tooling/compiler/methods/testdata/staledependency"
)

func TestInterpretReportsTheLoadErrorOfADependencyThatCannotBeListed(t *testing.T) {
	result := interpretItem(t, brokenDependencyPackage, "brokendependency")
	for _, diagnostic := range result.Diagnostics {
		if diagnostic.Code == TypeCheckCode && strings.Contains(diagnostic.Message, "found packages") && strings.Contains(diagnostic.Message, "brokendependency/split") {
			return
		}
	}
	t.Fatalf("diagnostics omit the dependency's own load error: %#v", result.Diagnostics)
}

func TestInterpretIgnoresTheMissingImportsOfAStaleGeneratedFile(t *testing.T) {
	result := interpretItem(t, staleDependencyPackage, "staledependency")
	for _, diagnostic := range result.Diagnostics {
		if strings.Contains(diagnostic.Message, "staledependency/removed") {
			t.Fatalf("a stale generated file's import was reported: %#v", result.Diagnostics)
		}
	}
}

func interpretItem(t *testing.T, packagePath, packageName string) Result {
	t.Helper()
	return Interpret(context.Background(), Config{
		Dir: moduleDirectory(t),
		Compilation: ir.CompilationIR{Model: ir.ModelIR{FormatVersion: ir.ModelFormatVersion, Models: []ir.ModelDeclIR{{
			ID: "70000000000000000000000000000000", Go: ir.GoNamedTypeIR{PackagePath: packagePath, Name: "Item"}, LogicalName: "Item",
			Fields: []ir.FieldIR{{ID: "71000000000000000000000000000000", GoName: "ID", LogicalName: "ID", Kind: ir.FieldScalar, Scalar: &ir.ScalarFieldIR{Column: "id", Type: ir.LogicalTypeIR{Kind: ir.TypeInt64}}}},
		}}}},
		Packages: []modelcodegen.PackageSpec{{ImportPath: packagePath, PackageName: packageName, Directory: fixtureDirectory(t, packageName)}},
	})
}
