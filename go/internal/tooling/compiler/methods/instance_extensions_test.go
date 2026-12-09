package methods

import (
	"context"
	"testing"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	modelcodegen "github.com/eleven-am/golem/go/internal/tooling/codegen/model"
)

func TestInstanceExtensionsRetainCanonicalDeclarationAndReceiver(t *testing.T) {
	const packagePath = "github.com/eleven-am/golem/go/internal/tooling/compiler/methods/testdata/instanceextensions"
	result := Interpret(context.Background(), Config{
		Dir:         moduleDirectory(t),
		Compilation: extensionCompilation(packagePath),
		Packages:    []modelcodegen.PackageSpec{{ImportPath: packagePath, PackageName: "instanceextensions", Directory: fixtureDirectory(t, "instanceextensions")}},
	})
	if len(result.Diagnostics) != 0 {
		t.Fatalf("instance extension diagnostics: %#v", result.Diagnostics)
	}
	if len(result.GraphQLCustom) != 2 {
		t.Fatalf("instance operations = %d, want 2", len(result.GraphQLCustom))
	}
	for _, declaration := range result.GraphQLCustom {
		resolver := declaration.Operation.Resolver
		if !resolver.Instance || resolver.PackagePath != packagePath || resolver.Receiver != (ir.GoNamedTypeIR{PackagePath: packagePath, Name: "Handlers"}) {
			t.Fatalf("instance resolver = %#v", resolver)
		}
	}
	if len(result.GraphQLComputed) != 2 {
		t.Fatalf("scoped computed fields = %d, want 2", len(result.GraphQLComputed))
	}
	for _, declaration := range result.GraphQLComputed {
		if !declaration.Field.Resolver.Instance || !declaration.Field.Resolver.ReadScope {
			t.Fatalf("scoped computed resolver = %#v", declaration.Field.Resolver)
		}
	}
	if len(result.TxOperations) != 1 || !result.TxOperations[0].Operation.Operation.Instance {
		t.Fatalf("instance transaction operations = %#v", result.TxOperations)
	}
}

func TestInstanceExtensionsRejectUnregisteredReceiversAndWriteCapableComputedScopes(t *testing.T) {
	const packagePath = "github.com/eleven-am/golem/go/internal/tooling/compiler/methods/testdata/invalidinstanceextensions"
	result := Interpret(context.Background(), Config{
		Dir: moduleDirectory(t), Compilation: extensionCompilation(packagePath),
		Packages: []modelcodegen.PackageSpec{{ImportPath: packagePath, PackageName: "invalidinstanceextensions", Directory: fixtureDirectory(t, "invalidinstanceextensions")}},
	})
	for _, code := range []string{"P5_EXTENSION_RECEIVER", "P5_CUSTOM_RESOLVER", "P11_OPERATION_FUNCTION", "P5_COMPUTED_SIGNATURE", "P5_COMPUTED_BATCH_SIGNATURE"} {
		if !containsDiagnostic(result.Diagnostics, code) {
			t.Fatalf("missing %s: %#v", code, result.Diagnostics)
		}
	}
	if len(result.GraphQLCustom) != 0 || len(result.GraphQLComputed) != 0 || len(result.TxOperations) != 0 {
		t.Fatalf("invalid capabilities were admitted: %#v", result)
	}
}
