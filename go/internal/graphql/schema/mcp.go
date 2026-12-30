package schema

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	graphqlextension "github.com/eleven-am/golem/go/internal/graphql/extension"
	"github.com/vektah/gqlparser/v2"
	"github.com/vektah/gqlparser/v2/ast"
)

// MaxFixedMCPReadComplexity is the hard ceiling for reviewed fixed MCP queries.
const MaxFixedMCPReadComplexity = 5_000_000

// MCPModelOperations selects the model roots reachable through approved tools.
type MCPModelOperations struct {
	Model      ir.ModelID
	Operations []ir.Operation
}

// MCPConfig contains the private declarations to project alongside the
// normalized public contract. Names in the execution schema are internal and
// may differ from the tool names in the catalog.
type MCPConfig struct {
	Models []MCPModelOperations
	Custom []graphqlextension.CustomOperationDeclaration
	Types  []ir.GraphQLTypeDefinitionIR
}

// BuildMCP validates a private operation schema over the same read-only ModelIR.
// The result's ContractIR is detached from the public input and contains no
// subscription roots. The SDL is a compiler input for reviewed fixed tool
// documents, and must never be published through the public GraphQL executor.
func BuildMCP(public ir.CompilationIR, config MCPConfig) (ir.CompilationIR, Document, error) {
	private := ir.CompilationIR{Model: public.Model, Contract: public.Contract}
	private.Contract.CustomOperations = nil
	private.Contract.GraphQLTypes = nil
	private.Contract.Models = append([]ir.ModelContractIR(nil), public.Contract.Models...)

	closure := newMCPClosure(public, config.Types)
	roots := make(map[ir.ModelID][]ir.Operation, len(config.Models))
	for _, model := range config.Models {
		if _, present := roots[model.Model]; present {
			return ir.CompilationIR{}, Document{}, fmt.Errorf("MCP model %s has more than one operation set", model.Model)
		}
		contract, present := closure.contracts[model.Model]
		if !present || len(model.Operations) == 0 {
			return ir.CompilationIR{}, Document{}, fmt.Errorf("MCP model %s is unknown or has no operations", model.Model)
		}
		seen := make(map[ir.Operation]bool)
		for _, operation := range model.Operations {
			name, _ := mcpRoot(contract.Roots, operation)
			if name == "" || seen[operation] {
				return ir.CompilationIR{}, Document{}, fmt.Errorf("MCP model %s has an unsupported or repeated operation %s", model.Model, operation)
			}
			seen[operation] = true
		}
		roots[model.Model] = append([]ir.Operation(nil), model.Operations...)
		closure.visitModel(model.Model)
	}

	custom := append([]graphqlextension.CustomOperationDeclaration(nil), config.Custom...)
	for index := range custom {
		operation := &custom[index].Operation
		operation.Invalidation = nil
		custom[index].InvalidationTemplates = nil
		for _, argument := range operation.Arguments {
			closure.visitType(argument.Type)
		}
		closure.visitType(operation.Result)
	}
	for index := range private.Contract.Models {
		model := &private.Contract.Models[index]
		model.Exposed = closure.models[model.ModelID]
		model.Operations = roots[model.ModelID]
		model.Subscriptions = false
		if !model.Exposed {
			model.Computed = nil
		}
	}
	for _, definitions := range [][]ir.GraphQLTypeDefinitionIR{public.Contract.GraphQLTypes, config.Types} {
		for _, definition := range definitions {
			if closure.types[definition.Name] {
				private.Contract.GraphQLTypes = append(private.Contract.GraphQLTypes, definition)
			}
		}
	}
	var findings []error
	for _, diagnostic := range graphqlextension.Normalize(&private, nil, custom) {
		if diagnostic.Severity == ir.SeverityError {
			findings = append(findings, fmt.Errorf("%s: %s", diagnostic.Code, diagnostic.Message))
		}
	}
	if err := errors.Join(findings...); err != nil {
		return ir.CompilationIR{}, Document{}, err
	}
	document, err := build(private, true)
	if err != nil {
		return ir.CompilationIR{}, Document{}, err
	}
	if err := verifyMCPRoots(private.Contract.Models, document); err != nil {
		return ir.CompilationIR{}, Document{}, err
	}
	contract, err := json.Marshal(private.Contract)
	if err != nil {
		return ir.CompilationIR{}, Document{}, err
	}
	private.Contract = ir.ContractIR{}
	if err := json.Unmarshal(contract, &private.Contract); err != nil {
		return ir.CompilationIR{}, Document{}, err
	}
	return private, document, nil
}

type mcpClosure struct {
	contracts   map[ir.ModelID]ir.ModelContractIR
	logical     map[ir.ModelID]ir.ModelDeclIR
	modelNames  map[string]ir.ModelID
	relations   map[ir.RelationID]ir.RelationIR
	definitions map[string]ir.GraphQLTypeDefinitionIR
	models      map[ir.ModelID]bool
	types       map[string]bool
}

func newMCPClosure(compilation ir.CompilationIR, private []ir.GraphQLTypeDefinitionIR) *mcpClosure {
	closure := &mcpClosure{
		contracts: make(map[ir.ModelID]ir.ModelContractIR), logical: make(map[ir.ModelID]ir.ModelDeclIR),
		modelNames: make(map[string]ir.ModelID), relations: make(map[ir.RelationID]ir.RelationIR),
		definitions: make(map[string]ir.GraphQLTypeDefinitionIR), models: make(map[ir.ModelID]bool), types: make(map[string]bool),
	}
	for _, contract := range compilation.Contract.Models {
		closure.contracts[contract.ModelID] = contract
		closure.modelNames[contract.GraphQLName] = contract.ModelID
	}
	for _, model := range compilation.Model.Models {
		closure.logical[model.ID] = model
	}
	for _, relation := range compilation.Model.Relations {
		closure.relations[relation.ID] = relation
	}
	for _, definitions := range [][]ir.GraphQLTypeDefinitionIR{compilation.Contract.GraphQLTypes, private} {
		for _, definition := range definitions {
			closure.definitions[definition.Name] = definition
		}
	}
	return closure
}

func (closure *mcpClosure) visitModel(id ir.ModelID) {
	if id == "" || closure.models[id] {
		return
	}
	closure.models[id] = true
	contract := closure.contracts[id]
	fields := make(map[ir.FieldID]ir.FieldContractIR, len(contract.Fields))
	for _, field := range contract.Fields {
		fields[field.FieldID] = field
	}
	for _, field := range closure.logical[id].Fields {
		if field.Relation == nil || ir.ModesGraphQLHidden(fields[field.ID].Modes) {
			continue
		}
		relation := closure.relations[field.Relation.RelationID]
		target := relation.TargetModel
		if field.Relation.Role == ir.RelationInverse {
			target = relation.SourceModel
		}
		closure.visitModel(target)
	}
	for _, field := range contract.Computed {
		closure.visitType(field.Result)
		for _, argument := range field.Arguments {
			closure.visitType(argument.Type)
		}
	}
}

func (closure *mcpClosure) visitType(value ir.GraphQLTypeIR) {
	switch value.Kind {
	case ir.GraphQLTypeList:
		if value.Element != nil {
			closure.visitType(*value.Element)
		}
	case ir.GraphQLTypeModel, ir.GraphQLTypePredicate, ir.GraphQLTypeSelector, ir.GraphQLTypeCreateInput,
		ir.GraphQLTypeUpdateInput, ir.GraphQLTypeUpdateManyInput:
		closure.visitModel(closure.modelNames[value.Name])
	case ir.GraphQLTypeObject, ir.GraphQLTypeInputObject:
		if closure.types[value.Name] {
			return
		}
		closure.types[value.Name] = true
		for _, field := range closure.definitions[value.Name].Fields {
			closure.visitType(field.Type)
		}
	}
}

func verifyMCPRoots(models []ir.ModelContractIR, document Document) error {
	parsed, err := gqlparser.LoadSchema(&ast.Source{Name: "private.graphql", Input: document.SDL})
	if err != nil {
		return err
	}
	for _, model := range models {
		for _, operation := range model.Operations {
			name, mutation := mcpRoot(model.Roots, operation)
			root := parsed.Query
			if mutation {
				root = parsed.Mutation
			}
			if root == nil || root.Fields.ForName(name) == nil {
				return fmt.Errorf("MCP model %s cannot render the selected %s operation", model.ModelID, operation)
			}
		}
	}
	return nil
}

func mcpRoot(roots ir.GraphQLRootNamesIR, operation ir.Operation) (name string, mutation bool) {
	switch operation {
	case ir.OperationFindOne:
		return roots.FindOne, false
	case ir.OperationFindMany:
		return roots.FindMany, false
	case ir.OperationAggregate:
		return roots.Aggregate, false
	case ir.OperationGroupBy:
		return roots.GroupBy, false
	case ir.OperationRelationGroupBy:
		return roots.RelationGroupBy, false
	case ir.OperationCreate:
		return roots.Create, true
	case ir.OperationUpdate:
		return roots.Update, true
	case ir.OperationUpsert:
		return roots.Upsert, true
	case ir.OperationDelete:
		return roots.Delete, true
	case ir.OperationUpdateMany:
		return roots.UpdateMany, true
	case ir.OperationDeleteMany:
		return roots.DeleteMany, true
	default:
		return "", false
	}
}
