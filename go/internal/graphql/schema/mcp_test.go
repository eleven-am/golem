package schema

import (
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	graphqlextension "github.com/eleven-am/golem/go/internal/graphql/extension"
	"github.com/vektah/gqlparser/v2"
	"github.com/vektah/gqlparser/v2/ast"
)

func TestBuildMCPProjectsRootsWithoutChangingPublicContract(t *testing.T) {
	publicModel, publicContract := mcpTestModel("PublicNote", true)
	publicContract.Operations = []ir.Operation{ir.OperationFindMany}
	publicContract.Subscriptions = true
	privateModel, privateContract := mcpTestModel("PrivateNote", false)
	otherModel, otherContract := mcpTestModel("OtherNote", false)
	relatedModel, relatedContract := mcpTestModel("RelatedNote", false)
	compilation := ir.CompilationIR{
		Model: ir.ModelIR{Models: []ir.ModelDeclIR{publicModel, privateModel, otherModel, relatedModel}},
		Contract: ir.ContractIR{
			FormatVersion: ir.ContractFormatVersion, GraphQLABIVersion: 5,
			Models:           []ir.ModelContractIR{publicContract, privateContract, otherContract, relatedContract},
			CustomOperations: []ir.CustomOperationContractIR{mcpTestMutation("publicExport", ir.GraphQLTypeIR{Kind: ir.GraphQLTypeScalar, Name: "Bytes"}).Operation},
		},
	}
	before, err := ir.ContractFingerprint(compilation.Contract)
	if err != nil {
		t.Fatal(err)
	}
	result := ir.GraphQLTypeIR{Kind: ir.GraphQLTypeObject, Name: "ReceiptPDF"}
	private, document, err := BuildMCP(compilation, MCPConfig{
		Models: []MCPModelOperations{{Model: privateModel.ID, Operations: []ir.Operation{ir.OperationFindOne}}},
		Custom: []graphqlextension.CustomOperationDeclaration{mcpTestMutation("exportPDF", result)},
		Types: []ir.GraphQLTypeDefinitionIR{
			mcpTestOutput("ReceiptPDF", ir.GraphQLTypeIR{Kind: ir.GraphQLTypeObject, Name: "ReceiptDetails"}),
			mcpTestOutput("ReceiptDetails", ir.GraphQLTypeIR{Kind: ir.GraphQLTypeModel, Name: "RelatedNote"}),
			mcpTestOutput("Unreachable", ir.GraphQLTypeIR{Kind: ir.GraphQLTypeScalar, Name: "String"}),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(private.Contract.GraphQLTypes) != 2 || len(private.Contract.CustomOperations) != 1 ||
		private.Contract.Models[0].Exposed || private.Contract.Models[0].Subscriptions || !private.Contract.Models[1].Exposed {
		t.Fatalf("private execution view = %#v", private.Contract)
	}
	parsed, err := gqlparser.LoadSchema(&ast.Source{Input: document.SDL})
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Query.Fields.ForName(privateContract.Roots.FindOne) == nil || parsed.Query.Fields.ForName(publicContract.Roots.FindMany) != nil ||
		parsed.Mutation.Fields.ForName("exportPDF") == nil || parsed.Mutation.Fields.ForName("publicExport") != nil || parsed.Subscription != nil ||
		parsed.Types["RelatedNote"] == nil || parsed.Query.Fields.ForName(relatedContract.Roots.FindOne) != nil {
		t.Fatalf("wrong private schema roots:\n%s", document.SDL)
	}
	for _, forbidden := range []string{"PublicNote", "OtherNote", "Unreachable", "PrivateNoteCreateInput"} {
		if strings.Contains(document.SDL, forbidden) {
			t.Errorf("unexpected type %s in private SDL", forbidden)
		}
	}
	private.Contract.Models[1].Fields[0].Modes[0] = ir.ModeHidden
	after, err := ir.ContractFingerprint(compilation.Contract)
	if err != nil || after != before || compilation.Contract.Models[1].Exposed || !compilation.Contract.Models[0].Subscriptions {
		t.Fatalf("private projection changed public contract: before=%v after=%v error=%v", before, after, err)
	}
}

func TestBuildMCPAllowsOnlyPrivateMutationRoots(t *testing.T) {
	compilation := ir.CompilationIR{Contract: ir.ContractIR{FormatVersion: ir.ContractFormatVersion, GraphQLABIVersion: 5}}
	private, document, err := BuildMCP(compilation, MCPConfig{
		Custom: []graphqlextension.CustomOperationDeclaration{mcpTestMutation("exportPDF", ir.GraphQLTypeIR{Kind: ir.GraphQLTypeScalar, Name: "Bytes"})},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(private.Contract.CustomOperations) != 1 || private.Contract.CustomOperations[0].Name != "exportPDF" ||
		!strings.Contains(document.SDL, "golemMCPPlaceholder: Boolean") || !strings.Contains(document.SDL, "exportPDF: Bytes!") {
		t.Fatalf("mutation-only execution view = %#v\n%s", private.Contract, document.SDL)
	}
	if _, err := Build(private); err == nil {
		t.Fatal("public schema renderer accepted missing query root")
	}
}

func mcpTestMutation(name string, result ir.GraphQLTypeIR) graphqlextension.CustomOperationDeclaration {
	return graphqlextension.CustomOperationDeclaration{Operation: ir.CustomOperationContractIR{
		ExtensionID: ir.ExtensionID(name), Operation: ir.CustomOperationMutation, Name: name, Result: result,
		Capability: ir.CustomOperationCallerOnly, Resolver: ir.AttachedMethodIR{Name: "Resolve", PackagePath: "example.test/app"},
	}}
}

func mcpTestOutput(name string, field ir.GraphQLTypeIR) ir.GraphQLTypeDefinitionIR {
	return ir.GraphQLTypeDefinitionIR{
		Kind: ir.GraphQLTypeObject, Name: name, Go: ir.GoNamedTypeIR{PackagePath: "example.test/app", Name: name},
		Fields: []ir.GraphQLObjectFieldIR{{Name: "value", GoName: "Value", Type: field}},
	}
}

func mcpTestModel(name string, exposed bool) (ir.ModelDeclIR, ir.ModelContractIR) {
	modelID, fieldID := ir.ModelID(name), ir.FieldID(name+"-id")
	return ir.ModelDeclIR{ID: modelID, Fields: []ir.FieldIR{{
			ID: fieldID, GoName: "ID", Kind: ir.FieldScalar, Scalar: &ir.ScalarFieldIR{Type: ir.LogicalTypeIR{Kind: ir.TypeInt64}},
		}}}, ir.ModelContractIR{
			ModelID: modelID, GraphQLName: name, Exposed: exposed,
			Roots:     ir.GraphQLRootNamesIR{FindOne: "get" + name, FindMany: "list" + name},
			Fields:    []ir.FieldContractIR{{FieldID: fieldID, GraphQLName: "id", Modes: []ir.FieldMode{ir.ModeVisible}}},
			Selectors: []ir.SelectorContractIR{{KeyID: ir.KeyID(name + "-key"), Name: "id", Fields: []ir.FieldID{fieldID}}},
		}
}
