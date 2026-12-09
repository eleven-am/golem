package operationargs_test

import (
	"testing"

	compilerir "github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/operationargs"
)

func instanceOperationCompilation() compilerir.CompilationIR {
	const packagePath = "example.test/app"
	receiver := compilerir.GoNamedTypeIR{PackagePath: packagePath, Name: "Handlers"}
	return compilerir.CompilationIR{
		Model: compilerir.ModelIR{Schema: compilerir.SchemaIdentityIR{PackagePath: packagePath}},
		Contract: compilerir.ContractIR{
			ExtensionReceivers: []compilerir.GoNamedTypeIR{receiver},
			CustomOperations: []compilerir.CustomOperationContractIR{
				{ExtensionID: "query", Operation: compilerir.CustomOperationQuery, Name: "greeting", Capability: compilerir.CustomOperationCallerOnly,
					Resolver: compilerir.AttachedMethodIR{Instance: true, PackagePath: packagePath, Receiver: receiver, Name: "Greeting", Kind: "customquery"}, Result: compilerir.GraphQLTypeIR{Kind: compilerir.GraphQLTypeScalar, Name: "String"}},
				{ExtensionID: "mutation", Operation: compilerir.CustomOperationMutation, Name: "rename", Capability: compilerir.CustomOperationCallerOnly,
					Resolver: compilerir.AttachedMethodIR{Instance: true, PackagePath: packagePath, Receiver: receiver, Name: "Rename", Kind: "custommutation"}, Result: compilerir.GraphQLTypeIR{Kind: compilerir.GraphQLTypeScalar, Name: "String"}},
			},
		},
	}
}

func TestCustomRegistryAcceptsDeclaredInstanceQueriesAndMutations(t *testing.T) {
	compilation := instanceOperationCompilation()
	registry, err := operationargs.New(compilation)
	if err != nil {
		t.Fatal(err)
	}
	for _, operation := range compilation.Contract.CustomOperations {
		request, err := registry.Prepare(operation.Operation, operation.Name, nil)
		if err != nil {
			t.Fatal(err)
		}
		if request.Resolver() != operation.Resolver {
			t.Fatalf("instance resolver metadata changed: %#v", request.Resolver())
		}
		result, err := registry.Finish(request, "ok")
		if err != nil || result.Value() != "ok" {
			t.Fatalf("instance result=%#v, err=%v", result.Value(), err)
		}
	}
}

func TestCustomRegistryRejectsUndeclaredAndInvalidInstanceCapabilities(t *testing.T) {
	for _, test := range []struct {
		name   string
		mutate func(*compilerir.CompilationIR)
	}{
		{"undeclared receiver", func(compilation *compilerir.CompilationIR) { compilation.Contract.ExtensionReceivers = nil }},
		{"receiver without opt-in", func(compilation *compilerir.CompilationIR) {
			compilation.Contract.CustomOperations[0].Resolver.Instance = false
		}},
		{"instance without receiver", func(compilation *compilerir.CompilationIR) {
			compilation.Contract.CustomOperations[0].Resolver.Receiver = compilerir.GoNamedTypeIR{}
		}},
		{"different receiver", func(compilation *compilerir.CompilationIR) {
			compilation.Contract.CustomOperations[0].Resolver.Receiver.Name = "Other"
		}},
		{"computed scope", func(compilation *compilerir.CompilationIR) {
			compilation.Contract.CustomOperations[0].Resolver.ReadScope = true
		}},
		{"explicit actor", func(compilation *compilerir.CompilationIR) {
			compilation.Contract.CustomOperations[0].Resolver.Actor = &compilerir.GoNamedTypeIR{PackagePath: "example.test/app", Name: "Actor"}
		}},
		{"attached model", func(compilation *compilerir.CompilationIR) {
			model := compilerir.ModelID("model")
			compilation.Contract.CustomOperations[0].Resolver.ModelID = &model
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			compilation := instanceOperationCompilation()
			test.mutate(&compilation)
			if _, err := operationargs.New(compilation); err == nil {
				t.Fatal("invalid instance operation capability was accepted")
			}
		})
	}
}
