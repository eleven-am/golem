package methods

import (
	"encoding/base64"
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"strconv"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/tooling/mcp/projection"
	gql "github.com/vektah/gqlparser/v2/ast"
)

func (in *interpreter) evalMCPComputed(owner ir.ModelID, call *ast.CallExpr) (projection.ModelSelection, bool) {
	base, direct := unparen(in.receiver(call)).(*ast.CallExpr)
	if !direct || in.callOperation(base) != "MCPComputedField" || len(base.Args) != 1 || len(call.Args) == 0 || call.Ellipsis.IsValid() {
		in.errorAt("P14_MCP_COMPUTED", "computed Select requires a direct MCPComputedField call and static arguments", call)
		return projection.ModelSelection{}, false
	}
	name, valid := in.constString(base.Args[0])
	marker, named := in.pkg.TypesInfo.TypeOf(base).(*types.Named)
	if !valid || name == "" || !named || marker.TypeArgs().Len() != 2 {
		in.errorAt("P14_MCP_COMPUTED", "MCPComputedField requires a constant GraphQL field name", base)
		return projection.ModelSelection{}, false
	}
	modelType := ir.GoNamedTypeIR{}
	if named, ok := types.Unalias(marker.TypeArgs().At(0)).(*types.Named); ok {
		modelType = goNamedType(named)
	}
	ownerMatches := false
	for _, model := range in.config.Compilation.Model.Models {
		if model.ID == owner && model.Go == modelType {
			ownerMatches = true
			break
		}
	}
	if !ownerMatches {
		in.errorAt("P14_MCP_COMPUTED", "computed selector type must match the selected model", base)
		return projection.ModelSelection{}, false
	}
	argType := marker.TypeArgs().At(1)
	members, valid := in.staticComputedObject(call.Args[0], argType, 0)
	if !valid {
		return projection.ModelSelection{}, false
	}
	item := &projection.ComputedSelection{Owner: owner, Name: name, ArgumentType: argType, Span: in.span(call)}
	for _, member := range members {
		item.Arguments = append(item.Arguments, &gql.Argument{Name: member.Name, Value: member.Value})
	}
	var fields, models []*ast.CallExpr
	for _, expression := range call.Args[1:] {
		if option, ok := unparen(expression).(*ast.CallExpr); ok {
			switch in.callOperation(option) {
			case "MCPResultField":
				fields = append(fields, option)
				continue
			case "MCPSelect":
				models = append(models, option)
				continue
			}
		}
		in.errorAt("P14_MCP_COMPUTED", "computed Select accepts direct MCPResultField or MCPSelect result options", expression)
	}
	switch {
	case len(models) > 1 || len(models) != 0 && len(fields) != 0:
		in.errorAt("P14_MCP_COMPUTED", "computed Select accepts one model selection or explicit output fields", call)
	case len(models) == 1:
		if selections := in.evalCustomMCPSelections(models); len(selections) != 0 {
			item.Model = &selections[0]
		}
	default:
		item.Fields = in.evalMCPResultFields(fields)
	}
	return projection.ModelSelection{Computed: item}, true
}

func (in *interpreter) staticComputedObject(expression ast.Expr, value types.Type, depth int) (gql.ChildValueList, bool) {
	literal, ok := unparen(expression).(*ast.CompositeLit)
	structure, structType := value.Underlying().(*types.Struct)
	if !ok || !structType || depth > 64 {
		in.errorAt("P14_MCP_COMPUTED_ARGUMENT", "computed arguments require a direct struct literal", expression)
		return nil, false
	}
	elements := make(map[string]ast.Expr, len(literal.Elts))
	for _, element := range literal.Elts {
		keyed, ok := element.(*ast.KeyValueExpr)
		if !ok {
			in.errorAt("P14_MCP_COMPUTED_ARGUMENT", "computed arguments require named struct fields", element)
			return nil, false
		}
		key, ok := keyed.Key.(*ast.Ident)
		if !ok {
			in.errorAt("P14_MCP_COMPUTED_ARGUMENT", "computed arguments require named struct fields", element)
			return nil, false
		}
		elements[key.Name] = keyed.Value
	}
	var members gql.ChildValueList
	valid := true
	for index := 0; index < structure.NumFields(); index++ {
		field := structure.Field(index)
		name, named := graphQLArgumentName(field.Name(), structure.Tag(index))
		wire, typed := in.graphQLTypeFromGo(field.Type(), graphQLComputedArgument)
		if !named || !typed {
			in.errorAt("P14_MCP_COMPUTED_ARGUMENT", fmt.Sprintf("cannot bind computed argument %s", field.Name()), expression)
			valid = false
			continue
		}
		element := elements[field.Name()]
		if element == nil {
			if !wire.Nullable {
				in.errorAt("P14_MCP_COMPUTED_ARGUMENT", fmt.Sprintf("computed argument %s is required", name), expression)
				valid = false
			}
			continue
		}
		before := len(in.diagnostics)
		frozen, ok := in.staticComputedValue(element, field.Type(), wire, depth+1)
		if !ok {
			if len(in.diagnostics) == before {
				in.errorAt("P14_MCP_COMPUTED_ARGUMENT", fmt.Sprintf("computed argument %s must have a static GraphQL value", name), element)
			}
			valid = false
		} else if frozen != nil {
			members = append(members, &gql.ChildValue{Name: name, Value: frozen})
		}
	}
	return members, valid
}

func (in *interpreter) staticComputedValue(expression ast.Expr, typ types.Type, wire ir.GraphQLTypeIR, depth int) (*gql.Value, bool) {
	if depth > 64 {
		return nil, false
	}
	expression = unparen(expression)
	if element, wrapped := graphQLInputValueElement(typ, in.config.GolemImportPath); wrapped {
		if literal, ok := expression.(*ast.CompositeLit); ok && len(literal.Elts) == 0 {
			return nil, true
		}
		if call, ok := expression.(*ast.CallExpr); ok {
			switch in.callOperation(call) {
			case "NullInputValue":
				return &gql.Value{Kind: gql.NullValue, Raw: "null"}, len(call.Args) == 0
			case "InputValueOf":
				if len(call.Args) == 1 {
					wire.Nullable = false
					return in.staticComputedValue(call.Args[0], element, wire, depth+1)
				}
			}
		}
		return nil, false
	}
	if typ, ok := types.Unalias(typ).(*types.Pointer); ok {
		if in.pkg.TypesInfo.Types[expression].IsNil() {
			return &gql.Value{Kind: gql.NullValue, Raw: "null"}, wire.Nullable
		}
		if address, ok := expression.(*ast.UnaryExpr); ok && address.Op == token.AND {
			wire.Nullable = false
			return in.staticComputedValue(address.X, typ.Elem(), wire, depth+1)
		}
		if call, ok := expression.(*ast.CallExpr); ok && len(call.Args) == 1 {
			if identifier, ok := unparen(call.Fun).(*ast.Ident); ok && in.pkg.TypesInfo.Uses[identifier] == types.Universe.Lookup("new") &&
				!in.pkg.TypesInfo.Types[call.Args[0]].IsType() {
				wire.Nullable = false
				return in.staticComputedValue(call.Args[0], typ.Elem(), wire, depth+1)
			}
		}
		return nil, false
	}
	if call, ok := expression.(*ast.CallExpr); ok && in.callOperation(call) == "MCPScalar" {
		return in.staticMCPScalar(call, typ, wire)
	}
	if wire.Name == "Bytes" {
		literal, ok := expression.(*ast.CompositeLit)
		if !ok {
			return nil, false
		}
		bytes := make([]byte, len(literal.Elts))
		for index, element := range literal.Elts {
			value := in.pkg.TypesInfo.Types[element].Value
			if value == nil || value.Kind() != constant.Int {
				return nil, false
			}
			number, ok := constant.Uint64Val(value)
			if !ok || number > 255 {
				return nil, false
			}
			bytes[index] = byte(number)
		}
		return &gql.Value{Kind: gql.StringValue, Raw: base64.StdEncoding.EncodeToString(bytes)}, true
	}
	switch wire.Kind {
	case ir.GraphQLTypeInputObject:
		members, valid := in.staticComputedObject(expression, typ, depth)
		return &gql.Value{Kind: gql.ObjectValue, Children: members}, valid
	case ir.GraphQLTypeList:
		literal, ok := expression.(*ast.CompositeLit)
		slice, typed := types.Unalias(typ).(*types.Slice)
		if !ok || !typed || wire.Element == nil {
			return nil, false
		}
		list := &gql.Value{Kind: gql.ListValue}
		for _, element := range literal.Elts {
			value, valid := in.staticComputedValue(element, slice.Elem(), *wire.Element, depth+1)
			if !valid || value == nil {
				return nil, false
			}
			list.Children = append(list.Children, &gql.ChildValue{Value: value})
		}
		return list, true
	}
	value := in.pkg.TypesInfo.Types[expression].Value
	if value == nil {
		return nil, false
	}
	if wire.Kind == ir.GraphQLTypeEnum {
		if value.Kind() != constant.String {
			return nil, false
		}
		for _, enum := range in.config.Compilation.Contract.Enums {
			if enum.GraphQLName != wire.Name {
				continue
			}
			for _, declared := range in.config.Compilation.Model.Enums {
				if declared.ID != enum.EnumID {
					continue
				}
				for _, member := range declared.Values {
					if member.WireValue == constant.StringVal(value) {
						for _, contract := range enum.Values {
							if contract.ValueID == member.ID {
								return &gql.Value{Kind: gql.EnumValue, Raw: contract.GraphQLName}, true
							}
						}
					}
				}
			}
		}
		return nil, false
	}
	switch value.Kind() {
	case constant.Bool:
		return &gql.Value{Kind: gql.BooleanValue, Raw: value.ExactString()}, true
	case constant.String:
		return &gql.Value{Kind: gql.StringValue, Raw: constant.StringVal(value)}, true
	case constant.Int:
		kind := gql.IntValue
		if wire.Name == "BigInt" {
			kind = gql.StringValue
		}
		return &gql.Value{Kind: kind, Raw: value.ExactString()}, true
	case constant.Float:
		number, _ := constant.Float64Val(value)
		return &gql.Value{Kind: gql.FloatValue, Raw: strconv.FormatFloat(number, 'g', -1, 64)}, true
	}
	return nil, false
}

type computedMCPKey struct {
	model ir.ModelID
	name  string
}

func validateMCPComputedTypes(result Result, expected map[computedMCPKey]types.Type) []ir.Diagnostic {
	var diagnostics []ir.Diagnostic
	var visitSelections func([]projection.ModelSelection)
	var visitFields func([]projection.ResultField)
	visitFields = func(fields []projection.ResultField) {
		for _, field := range fields {
			if field.Model != nil {
				visitSelections(field.Model.Fields)
			}
			visitFields(field.Fields)
		}
	}
	visitSelections = func(selections []projection.ModelSelection) {
		for _, selection := range selections {
			if item := selection.Computed; item != nil {
				want := expected[computedMCPKey{item.Owner, item.Name}]
				if want == nil {
					diagnostics = append(diagnostics, ir.NewError("P14_MCP_COMPUTED", fmt.Sprintf("unknown computed field %s on the selected model", item.Name), item.Span))
				} else if !types.Identical(want, item.ArgumentType) {
					diagnostics = append(diagnostics, ir.NewError("P14_MCP_COMPUTED_ARGUMENT", fmt.Sprintf("computed field %s requires the exact resolver argument type %s", item.Name, want), item.Span))
				}
				if item.Model != nil {
					visitSelections(item.Model.Fields)
				}
				visitFields(item.Fields)
			}
			visitSelections(selection.Children)
		}
	}
	for _, model := range result.MCPModels {
		visitSelections(model.DefaultSelection)
		for _, operation := range model.Configurations {
			visitSelections(operation.Selection)
		}
	}
	for _, operation := range result.MCPCustom {
		for _, selection := range operation.Selections {
			visitSelections(selection.Fields)
		}
		visitFields(operation.ResultFields)
	}
	return diagnostics
}
