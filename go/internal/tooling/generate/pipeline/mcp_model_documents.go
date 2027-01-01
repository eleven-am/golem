package pipeline

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	graphqlschema "github.com/eleven-am/golem/go/internal/graphql/schema"
	"github.com/eleven-am/golem/go/internal/tooling/compiler/compile"
	"github.com/eleven-am/golem/go/internal/tooling/mcp/catalog"
	"github.com/eleven-am/golem/go/internal/tooling/mcp/projection"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/formatter"
	"github.com/vektah/gqlparser/v2/parser"
)

func modelToolDocuments(compiled compile.Result, exposure *mcpExposure) ([]catalog.ToolSource, error) {
	if !slices.ContainsFunc(compiled.MCPModels, func(model compile.ModelMCPExposure) bool {
		return len(model.Operations) != 0
	}) {
		return nil, nil
	}
	if exposure == nil {
		return nil, fmt.Errorf("MCP models require a private execution schema")
	}
	models := map[ir.ModelID]ir.ModelDeclIR{}
	contracts := map[ir.ModelID]ir.ModelContractIR{}
	for _, m := range exposure.compilation.Model.Models {
		models[m.ID] = m
	}
	for _, m := range exposure.compilation.Contract.Models {
		contracts[m.ModelID] = m
	}
	var tools []catalog.ToolSource
	for _, decl := range compiled.MCPModels {
		for _, op := range decl.Operations {
			model := contracts[decl.ModelID]
			tool, err := modelToolDocument(exposure, models[decl.ModelID], model, decl, op)
			if err != nil {
				return nil, fmt.Errorf("MCP model %s operation %s: %w", model.GraphQLName, op, err)
			}
			tools = append(tools, tool)
		}
	}
	return tools, nil
}

func modelToolDocument(exposure *mcpExposure, logical ir.ModelDeclIR, model ir.ModelContractIR, decl compile.ModelMCPExposure, op ir.Operation) (catalog.ToolSource, error) {
	kind, rootType := ast.Mutation, "Mutation"
	noun := model.GraphQLName
	var action, root string
	var list, rows, batch bool
	switch op {
	case ir.OperationFindOne:
		kind, rootType, action, root, rows = ast.Query, "Query", "get", model.Roots.FindOne, true
	case ir.OperationFindMany:
		kind, rootType, action, root, rows, list, noun = ast.Query, "Query", "list", model.Roots.FindMany, true, true, model.GraphQLPlural
	case ir.OperationCreate:
		action, root, rows = "create", model.Roots.Create, true
	case ir.OperationUpdate:
		action, root, rows = "update", model.Roots.Update, true
	case ir.OperationUpsert:
		action, root, rows = "upsert", model.Roots.Upsert, true
	case ir.OperationDelete:
		action, root, rows = "delete", model.Roots.Delete, true
	case ir.OperationUpdateMany:
		action, root, batch, noun = "update_many", model.Roots.UpdateMany, true, model.GraphQLPlural
	case ir.OperationDeleteMany:
		action, root, batch, noun = "delete_many", model.Roots.DeleteMany, true, model.GraphQLPlural
	case ir.OperationAggregate:
		kind, rootType, action, root, noun = ast.Query, "Query", "aggregate", model.Roots.Aggregate, model.GraphQLPlural
	case ir.OperationGroupBy:
		kind, rootType, action, root, noun, list = ast.Query, "Query", "group_by", model.Roots.GroupBy, model.GraphQLPlural, true
	case ir.OperationRelationGroupBy:
		kind, rootType, action, root, noun, list = ast.Query, "Query", "relation_group_by", model.Roots.RelationGroupBy, model.GraphQLPlural, true
	default:
		return catalog.ToolSource{}, fmt.Errorf("unsupported generated operation")
	}
	name, err := catalog.NormalizeToolName(action + "_" + noun)
	if err != nil {
		return catalog.ToolSource{}, err
	}
	schema, err := parser.ParseSchema(&ast.Source{Name: "private.graphql", Input: exposure.schema.SDL})
	if err != nil {
		return catalog.ToolSource{}, err
	}
	definition := schema.Definitions.ForName(rootType)
	if definition == nil || definition.Fields.ForName(root) == nil {
		return catalog.ToolSource{}, fmt.Errorf("private root %s.%s is unavailable", rootType, root)
	}
	rootField := definition.Fields.ForName(root)
	var override []projection.ModelSelection
	var maximum uint32
	var metadata *catalog.ToolMetadata
	for _, config := range decl.Configurations {
		if config.Operation == op {
			override, maximum, metadata = config.Selection, config.MaxItems, config.Metadata
		}
	}
	keyset := op == ir.OperationFindMany && exposure.compilation.Contract.GraphQLABIVersion >= ir.KeysetGraphQLABIVersion
	var selection ast.SelectionSet
	bounds := map[string]int{}
	switch {
	case rows:
		defaults := decl.DefaultSelection
		if defaults == nil && override == nil {
			defaults = []projection.ModelSelection{{All: true}}
		}
		selection, err = projection.CompileModelProjection(exposure.compilation, model.ModelID, defaults, override)
	case batch:
		selection = ast.SelectionSet{&ast.Field{Name: "count"}}
	default:
		selection, err = modelAnalyticsSelection(schema, rootField.Type.Name())
	}
	if err != nil {
		return catalog.ToolSource{}, err
	}
	resultType := rootField.Type.Name()
	if keyset {
		resultType = model.GraphQLName
	}
	dimensions := map[string][]int{}
	if err := modelSelectionBounds(schema, resultType, selection, bounds, dimensions, declaredProjectionListDimensions(exposure.compilation)); err != nil {
		return catalog.ToolSource{}, err
	}
	if keyset {
		_, ceiling := model.Limits.GeneratedListPageSizes()
		if maximum == 0 {
			maximum = ceiling
		}
		if maximum == 0 || maximum > ceiling {
			return catalog.ToolSource{}, fmt.Errorf("invalid first limit")
		}
		bounds[rootField.Type.Name()+".items"] = int(maximum)
		selection = ast.SelectionSet{&ast.Field{Name: "items", SelectionSet: selection}, &ast.Field{Name: "next"}}
	} else if list {
		ceiling := model.Limits.PageMaximum()
		if !rows {
			if model.Aggregation == nil {
				return catalog.ToolSource{}, fmt.Errorf("missing aggregation limits")
			}
			ceiling = model.Aggregation.GraphQLMaxGroups
		}
		ceiling = min(ceiling, math.MaxInt32)
		if maximum == 0 {
			maximum = ceiling
		}
		if maximum == 0 || maximum > ceiling || rootField.Arguments.ForName("take") == nil {
			return catalog.ToolSource{}, fmt.Errorf("invalid take limit")
		}
		if op == ir.OperationFindMany {
			if ceiling < 2 {
				return catalog.ToolSource{}, fmt.Errorf("generated pagination requires a take limit of at least two for lookahead; use PageQuery or a registered document")
			}
			maximum = min(maximum+1, ceiling)
		}
		bounds[rootType+"."+root] = int(maximum)
	}
	var page *catalog.Page
	if op == ir.OperationFindMany && !keyset {
		page, err = modelPage(logical, model, schema, rootField, selection, maximum)
		if err != nil {
			return catalog.ToolSource{}, err
		}
	}
	field := &ast.Field{Name: root, SelectionSet: selection}
	fixed := &ast.OperationDefinition{Operation: kind, Name: name, SelectionSet: ast.SelectionSet{field}}
	var writable []string
	for _, arg := range rootField.Arguments {
		argType, defaultValue := arg.Type, arg.DefaultValue
		if (arg.Name == "skip" && page == nil) || arg.Name == "distinct" {
			continue
		}
		if (arg.Name == "take" && list) || (arg.Name == "first" && keyset) {
			if arg.Type.NamedType != "Int" {
				return catalog.ToolSource{}, fmt.Errorf("%s must be Int", arg.Name)
			}
			argType = ast.NonNullNamedType("Int", nil)
			take := min(model.Limits.DefaultTake(), maximum)
			if keyset {
				size, _ := model.Limits.GeneratedListPageSizes()
				take = min(size, maximum)
			} else if page != nil {
				take = page.Default
			} else if take == 0 {
				take = maximum
			}
			defaultValue = &ast.Value{Kind: ast.IntValue, Raw: strconv.FormatUint(uint64(take), 10)}
		}
		if arg.Name == "where" && strings.HasSuffix(arg.Type.Name(), "WhereInput") {
			input := schema.Definitions.ForName(arg.Type.Name())
			if input == nil || input.Kind != ast.InputObject {
				return catalog.ToolSource{}, fmt.Errorf("invalid filter input %s", arg.Type.Name())
			}
			input.Fields = slices.DeleteFunc(input.Fields, func(field *ast.FieldDefinition) bool { return strings.HasSuffix(field.Type.Name(), "RelationFilter") })
		}
		switch arg.Name {
		case "data", "create", "update":
			fields, err := projectModelWriteInput(exposure.compilation.Model, logical, model, decl, op, schema, arg)
			if err != nil {
				return catalog.ToolSource{}, err
			}
			if len(fields) == 0 {
				field.Arguments = append(field.Arguments, &ast.Argument{Name: arg.Name, Value: &ast.Value{Kind: ast.ObjectValue}})
				continue
			}
			writable = append(writable, fields...)
		}
		fixed.VariableDefinitions = append(fixed.VariableDefinitions, &ast.VariableDefinition{Variable: arg.Name, Type: argType, DefaultValue: defaultValue})
		field.Arguments = append(field.Arguments, &ast.Argument{Name: arg.Name, Value: &ast.Value{Kind: ast.Variable, Raw: arg.Name}})
	}
	slices.Sort(writable)
	var source, sdl strings.Builder
	formatter.NewFormatter(&source).FormatQueryDocument(&ast.QueryDocument{Operations: ast.OperationList{fixed}})
	formatter.NewFormatter(&sdl).FormatSchemaDocument(schema)
	return catalog.ToolSource{Document: catalog.Document{SourceName: "generated MCP tool " + name, Source: source.String(), OperationName: name, Metadata: metadata, FlatResponse: keyset}, Description: rootField.Description, SDL: sdl.String(), ListBounds: bounds, ListDimensions: dimensions, WritableFields: slices.Compact(writable), MaxItems: maximum, Private: true, Page: page}, nil
}

func modelPage(logical ir.ModelDeclIR, model ir.ModelContractIR, schema *ast.SchemaDocument, root *ast.FieldDefinition, selection ast.SelectionSet, maximum uint32) (*catalog.Page, error) {
	cursor := root.Arguments.ForName("cursor")
	result := schema.Definitions.ForName(root.Type.Name())
	if cursor == nil || root.Arguments.ForName("skip") == nil || result == nil {
		return nil, fmt.Errorf("generated pagination requires existing cursor and skip bindings and a row type")
	}
	input := schema.Definitions.ForName(cursor.Type.Name())
	if input == nil {
		return nil, fmt.Errorf("generated pagination requires an existing cursor input")
	}

	selected := make(map[string]string, len(selection))
	for _, item := range selection {
		field := item.(*ast.Field)
		definition := result.Fields.ForName(field.Name)
		if definition != nil && definition.Type.Elem == nil && len(field.SelectionSet) == 0 {
			output := field.Alias
			if output == "" {
				output = field.Name
			}
			selected[field.Name] = output
		}
	}
	keys := logical.Uniques
	if logical.PrimaryKey != nil {
		keys = append([]ir.KeyIR{*logical.PrimaryKey}, keys...)
	}
	for _, key := range keys {
		index := slices.IndexFunc(model.Selectors, func(selector ir.SelectorContractIR) bool {
			return selector.KeyID == key.ID
		})
		if index < 0 {
			continue
		}
		selector := model.Selectors[index]
		if input.Fields.ForName(selector.Name) == nil {
			continue
		}
		page := &catalog.Page{Root: root.Name, Maximum: maximum - 1}
		page.Default = min(model.Limits.DefaultTake(), page.Maximum)
		if page.Default == 0 {
			page.Default = page.Maximum
		}
		if len(selector.Fields) > 1 {
			page.Key = selector.Name
		}
		for _, id := range selector.Fields {
			physicalField := slices.IndexFunc(logical.Fields, func(field ir.FieldIR) bool { return field.ID == id })
			if physicalField < 0 || logical.Fields[physicalField].Scalar == nil || logical.Fields[physicalField].Scalar.Nullable {
				break
			}
			field := slices.IndexFunc(model.Fields, func(field ir.FieldContractIR) bool { return field.FieldID == id })
			if field < 0 {
				break
			}
			wire := model.Fields[field].GraphQLName
			output, exists := selected[wire]
			if !exists {
				break
			}
			inputName := selector.Name
			if page.Key != "" {
				inputName = wire
			}
			page.Fields = append(page.Fields, catalog.PageField{Output: output, Input: inputName})
		}
		if len(page.Fields) != 0 && len(page.Fields) == len(selector.Fields) {
			return page, nil
		}
	}
	return nil, fmt.Errorf("generated pagination requires a fully selected non-null unique key; use PageQuery or a registered document")
}

func projectModelWriteInput(logical ir.ModelIR, model ir.ModelDeclIR, contract ir.ModelContractIR, decl compile.ModelMCPExposure, op ir.Operation, schema *ast.SchemaDocument, arg *ast.ArgumentDefinition) ([]string, error) {
	input := schema.Definitions.ForName(arg.Type.Name())
	if input == nil || input.Kind != ast.InputObject {
		return nil, fmt.Errorf("invalid write input %s", arg.Type.Name())
	}
	create := op == ir.OperationCreate || arg.Name == "create"
	fields, err := graphqlschema.CallerScalarInputs(logical, model, contract)
	if err != nil {
		return nil, err
	}
	allowed := map[string]bool{}
	for _, field := range fields {
		allowed[field.Name] = field.Update
		if create {
			allowed[field.Name] = field.Create
		}
		if op == ir.OperationUpdateMany {
			allowed[field.Name] = field.UpdateMany
		}
	}
	for _, input := range decl.Inputs {
		if input.Operation != op {
			continue
		}
		ids := input.UpdateFields
		if create {
			ids = input.CreateFields
		}
		for _, field := range fields {
			if !slices.Contains(ids, field.Field) {
				delete(allowed, field.Name)
			}
		}
	}
	var kept ast.FieldList
	var writable []string
	for _, field := range input.Fields {
		if allowed[field.Name] {
			kept = append(kept, field)
			writable = append(writable, arg.Name+"."+field.Name)
		} else if field.Type.NonNull && field.DefaultValue == nil {
			return nil, fmt.Errorf("required write field %s.%s is not tool-writable", arg.Name, field.Name)
		}
	}
	if len(kept) == 0 {
		if create && input.Directives.ForName("oneOf") == nil {
			return nil, nil
		}
		return nil, fmt.Errorf("write input %s has no supported writable fields", arg.Name)
	}
	input.Fields = kept
	return writable, nil
}

// Analytics surfaces contain fixed-count aggregate objects and scalar key fields.
func modelAnalyticsSelection(schema *ast.SchemaDocument, typeName string) (ast.SelectionSet, error) {
	parent := schema.Definitions.ForName(typeName)
	if parent == nil || parent.Kind != ast.Object {
		return nil, fmt.Errorf("invalid analytics result %s", typeName)
	}
	var selection ast.SelectionSet
	for _, definition := range parent.Fields {
		if definition.Type.Elem != nil || len(definition.Arguments) != 0 {
			return nil, fmt.Errorf("unsupported analytics field %s.%s", typeName, definition.Name)
		}
		field := &ast.Field{Name: definition.Name}
		if target := schema.Definitions.ForName(definition.Type.Name()); target != nil && target.Kind == ast.Object {
			var err error
			field.SelectionSet, err = modelAnalyticsSelection(schema, target.Name)
			if err != nil {
				return nil, err
			}
		}
		selection = append(selection, field)
	}
	return selection, nil
}

func modelSelectionBounds(schema *ast.SchemaDocument, typeName string, selection ast.SelectionSet, bounds map[string]int, dimensions, declared map[string][]int) error {
	parent := schema.Definitions.ForName(typeName)
	if parent == nil {
		return fmt.Errorf("missing selection type %s", typeName)
	}
	for _, item := range selection {
		field := item.(*ast.Field)
		definition := parent.Fields.ForName(field.Name)
		if definition == nil {
			return fmt.Errorf("missing selection field %s.%s", typeName, field.Name)
		}
		if definition.Type.Elem != nil {
			coordinate := typeName + "." + field.Name
			limits, err := selectedProjectionListDimensions(coordinate, field, declared)
			if err != nil {
				return err
			}
			if len(declared[coordinate]) != 0 {
				dimensions[coordinate] = limits
			} else {
				bounds[coordinate] = max(bounds[coordinate], limits[0])
			}
		}
		if len(field.SelectionSet) != 0 {
			if err := modelSelectionBounds(schema, definition.Type.Name(), field.SelectionSet, bounds, dimensions, declared); err != nil {
				return err
			}
		}
	}
	return nil
}
