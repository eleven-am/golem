package methods

import (
	"go/ast"
	"go/constant"
	"go/types"
	"strings"

	"github.com/eleven-am/golem/go/internal/tooling/mcp/catalog"
)

func (in *interpreter) evalMCPMetadata(expression ast.Expr) *catalog.ToolMetadata {
	const code = "P14_MCP_METADATA"
	call, ok := unparen(expression).(*ast.CallExpr)
	if !ok || in.callOperation(call) != "MCPMetadata" || len(call.Args) != 1 {
		in.errorAt(code, "tool metadata requires a direct MCPMetadata call", expression)
		return nil
	}
	literal, ok := unparen(call.Args[0]).(*ast.CompositeLit)
	signature := in.callObject(call).Type().(*types.Signature)
	if !ok || !types.Identical(in.pkg.TypesInfo.TypeOf(literal), signature.Params().At(0).Type()) {
		in.errorAt(code, "MCPMetadata requires a direct keyed MCPToolMetadata literal", call.Args[0])
		return nil
	}
	var metadata catalog.ToolMetadata
	hints := map[string]**bool{
		"ReadOnlyHint":    &metadata.Annotations.ReadOnlyHint,
		"DestructiveHint": &metadata.Annotations.DestructiveHint,
		"IdempotentHint":  &metadata.Annotations.IdempotentHint,
		"OpenWorldHint":   &metadata.Annotations.OpenWorldHint,
	}
	for _, element := range literal.Elts {
		field, ok := element.(*ast.KeyValueExpr)
		if !ok {
			in.errorAt(code, "MCPToolMetadata fields must be keyed", element)
			return nil
		}
		key, ok := field.Key.(*ast.Ident)
		if !ok {
			in.errorAt(code, "MCPToolMetadata requires named fields", field.Key)
			return nil
		}
		if key.Name == "Title" {
			title, ok := in.constString(field.Value)
			if !ok || strings.TrimSpace(title) == "" {
				in.errorAt(code, "MCPToolMetadata Title must be a nonblank string constant", field.Value)
				return nil
			}
			metadata.Title = title
			continue
		}
		hint, ok := hints[key.Name]
		value := in.pkg.TypesInfo.Types[field.Value].Value
		if !ok || value == nil || value.Kind() != constant.Bool {
			in.errorAt(code, "MCPToolMetadata hints must be boolean constants", field.Value)
			return nil
		}
		boolValue := constant.BoolVal(value)
		*hint = &boolValue
	}
	if err := metadata.Validate(false); err != nil {
		in.errorAt(code, err.Error(), literal)
		return nil
	}
	return &metadata
}
