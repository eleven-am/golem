package resolve

import (
	"fmt"
	"slices"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
)

// LevelSource names the declaration that decided a relation field's nested
// write level, in precedence order: the field tag, the model's
// GraphQLNestedWrites option, the schema-wide NestedWrites declaration, or
// the default.
type LevelSource string

const (
	LevelFromTag     LevelSource = "tag"
	LevelFromModel   LevelSource = "model"
	LevelFromSchema  LevelSource = "schema"
	LevelFromDefault LevelSource = "default"
)

// LevelSourcesFrom lists source and every source that takes precedence over
// it, from the field tag down: the declarations at which a new level would
// take effect for the field.
func LevelSourcesFrom(source LevelSource) []LevelSource {
	order := []LevelSource{LevelFromTag, LevelFromModel, LevelFromSchema, LevelFromDefault}
	index := slices.Index(order, source)
	if index < 0 || source == LevelFromDefault {
		return order[:3]
	}
	return order[:index+1]
}

// NestedWrites resolves the client nested write level of every relation field
// into compilation's contract. The level comes from the field's nested= tag,
// else the model's GraphQLNestedWrites level in modelLevels, else the
// schema-wide NestedWrites declaration, else ir.DefaultNestedWriteLevel. It
// runs after GraphQL contract normalization, because a tag naming connect or
// write on a relation whose target GraphQL does not expose fails with
// P5_NESTED_WRITES_TARGET_UNEXPOSED. Tag values arrive already validated by
// tag extraction. It returns the source of every resolved level.
func NestedWrites(raw ir.RawDeclIR, compilation *ir.CompilationIR, modelLevels map[ir.ModelID]ir.NestedWriteLevel) (map[ir.FieldID]LevelSource, []ir.Diagnostic) {
	declared := declaredFieldAttributes(raw)
	models := make(map[ir.ModelID]ir.ModelDeclIR, len(compilation.Model.Models))
	for _, model := range compilation.Model.Models {
		models[model.ID] = model
	}
	exposed := make(map[ir.ModelID]bool, len(compilation.Contract.Models))
	for _, contract := range compilation.Contract.Models {
		exposed[contract.ModelID] = contract.Exposed
	}
	relations := make(map[ir.RelationID]ir.RelationIR, len(compilation.Model.Relations))
	for _, relation := range compilation.Model.Relations {
		relations[relation.ID] = relation
	}
	sources := map[ir.FieldID]LevelSource{}
	var diagnostics []ir.Diagnostic
	for modelIndex := range compilation.Contract.Models {
		contract := &compilation.Contract.Models[modelIndex]
		model := models[contract.ModelID]
		for fieldIndex := range contract.Fields {
			fieldContract := &contract.Fields[fieldIndex]
			field, ok := relationField(model, fieldContract.FieldID)
			if !ok {
				continue
			}
			level, source, diagnostic := resolveNestedWriteLevel(field, declared[model.Go.PackagePath+"\x00"+model.Go.Name+"\x00"+field.GoName], modelLevels[model.ID], raw.Root.NestedWrites, exposed[relationTarget(field, relations)])
			if diagnostic != nil {
				diagnostics = append(diagnostics, *diagnostic)
				continue
			}
			fieldContract.NestedWrites = level
			sources[field.ID] = source
		}
	}
	return sources, diagnostics
}

func resolveNestedWriteLevel(field ir.FieldIR, declaration ir.RawFieldDecl, modelLevel, schemaLevel ir.NestedWriteLevel, targetExposed bool) (ir.NestedWriteLevel, LevelSource, *ir.Diagnostic) {
	if hasAttribute(declaration.GolemAttrs, "nested") {
		value, _ := attributeValue(declaration.GolemAttrs, "nested")
		level := ir.NestedWriteLevel(value)
		if level != ir.NestedNone && !targetExposed {
			diagnostic := errorf("P5_NESTED_WRITES_TARGET_UNEXPOSED", declaration.Span, "field %s declares nested=%s, but GraphQL does not expose the related model", field.GoName, level)
			return "", "", &diagnostic
		}
		return level, LevelFromTag, nil
	}
	if modelLevel != "" {
		return modelLevel, LevelFromModel, nil
	}
	if schemaLevel != "" {
		return schemaLevel, LevelFromSchema, nil
	}
	return ir.DefaultNestedWriteLevel(*field.Relation), LevelFromDefault, nil
}

// ValidateNestedWrites requires every relation field contract to carry a
// resolved level and every scalar field contract to carry none.
func ValidateNestedWrites(compilation ir.CompilationIR) []ir.Diagnostic {
	models := make(map[ir.ModelID]ir.ModelDeclIR, len(compilation.Model.Models))
	for _, model := range compilation.Model.Models {
		models[model.ID] = model
	}
	var diagnostics []ir.Diagnostic
	for _, contract := range compilation.Contract.Models {
		for _, fieldContract := range contract.Fields {
			_, relational := relationField(models[contract.ModelID], fieldContract.FieldID)
			_, valid := ir.ParseNestedWriteLevel(string(fieldContract.NestedWrites))
			if relational != valid || !relational && fieldContract.NestedWrites != "" {
				diagnostics = append(diagnostics, ir.NewError("P5_NESTED_WRITES_CONTRACT", fmt.Sprintf("model %s field %s has nested write level %q", contract.ModelID, fieldContract.FieldID, fieldContract.NestedWrites), ir.SourceSpan{}))
			}
		}
	}
	return diagnostics
}

func declaredFieldAttributes(raw ir.RawDeclIR) map[string]ir.RawFieldDecl {
	result := map[string]ir.RawFieldDecl{}
	for _, model := range raw.Models {
		for _, field := range model.Fields {
			result[model.PackagePath+"\x00"+model.GoName+"\x00"+field.GoName] = field
		}
	}
	return result
}

func relationField(model ir.ModelDeclIR, id ir.FieldID) (ir.FieldIR, bool) {
	for _, field := range model.Fields {
		if field.ID == id {
			return field, field.Relation != nil
		}
	}
	return ir.FieldIR{}, false
}

func relationTarget(field ir.FieldIR, relations map[ir.RelationID]ir.RelationIR) ir.ModelID {
	relation := relations[field.Relation.RelationID]
	if field.Relation.Role == ir.RelationInverse {
		return relation.SourceModel
	}
	return relation.TargetModel
}
