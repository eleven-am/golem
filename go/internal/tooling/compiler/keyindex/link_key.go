package keyindex

import (
	"fmt"
	"sort"
	"strings"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
)

func (linker *modelLinker) linkCommon() {
	rawFields := append([]ir.RawFieldDecl(nil), linker.raw.Fields...)
	sort.Slice(rawFields, func(i, j int) bool { return rawFields[i].GoName < rawFields[j].GoName })
	for _, rawField := range rawFields {
		field, exists := linker.byGoName[rawField.GoName]
		if !exists {
			if attributeSpan, declared := firstAttributeSpan(rawField.GolemAttrs, "pk", "unique"); declared {
				linker.error("P1_KEY_COMPONENT_MISSING", fmt.Sprintf("key field %s is absent from base ModelIR", rawField.GoName), attributeSpan)
			}
			continue
		}
		if attributeSpan, declared := firstAttributeSpan(rawField.GolemAttrs, "pk"); declared {
			linker.addKey(KeyDeclaration{Kind: ir.KeyPrimary, Fields: []ir.FieldID{field.ID}, Span: attributeSpan}, true)
		}
		if attributeSpan, declared := firstAttributeSpan(rawField.GolemAttrs, "unique"); declared {
			linker.addKey(KeyDeclaration{Kind: ir.KeyUnique, Fields: []ir.FieldID{field.ID}, Span: attributeSpan}, true)
		}
	}
	directives := append([]ir.RawDirectiveDecl(nil), linker.raw.Directives...)
	sort.Slice(directives, func(i, j int) bool {
		left, right := directives[i], directives[j]
		if left.Kind != right.Kind {
			return left.Kind < right.Kind
		}
		if left.Name != right.Name {
			return left.Name < right.Name
		}
		return strings.Join(left.Components, "\x00") < strings.Join(right.Components, "\x00")
	})
	for _, directive := range directives {
		fields, valid := linker.resolveColumns(directive.Components, directive.Span, directive.Kind)
		if !valid {
			continue
		}
		switch directive.Kind {
		case "primary":
			linker.addKey(KeyDeclaration{Kind: ir.KeyPrimary, PhysicalName: ir.SQLIdentifier(directive.Name), Fields: fields, Span: directive.Span}, false)
		case "unique":
			linker.addKey(KeyDeclaration{Kind: ir.KeyUnique, PhysicalName: ir.SQLIdentifier(directive.Name), Fields: fields, Span: directive.Span}, false)
		case "index":
			keys := make([]ir.IndexKeyIR, len(fields))
			for index := range fields {
				fieldID := fields[index]
				keys[index] = ir.IndexKeyIR{Column: &fieldID, Direction: ir.SortAsc, Nulls: ir.NullsDefault}
			}
			linker.addIndex(IndexDeclaration{PhysicalName: ir.SQLIdentifier(directive.Name), Method: ir.IndexBTree, Keys: keys, Provider: ir.ProviderScopePortable, Span: directive.Span})
		default:
			linker.error("P1_DIRECTIVE_KIND", fmt.Sprintf("unsupported common directive kind %q", directive.Kind), directive.Span)
		}
	}
}

func (linker *modelLinker) linkAdvanced(declarations AdvancedModelDeclarations) {
	sort.Slice(declarations.Keys, func(i, j int) bool {
		left, right := declarations.Keys[i], declarations.Keys[j]
		if left.Kind != right.Kind {
			return left.Kind < right.Kind
		}
		if left.PhysicalName != right.PhysicalName {
			return left.PhysicalName < right.PhysicalName
		}
		return fieldIDsKey(left.Fields) < fieldIDsKey(right.Fields)
	})
	sort.Slice(declarations.Indexes, func(i, j int) bool {
		return declarations.Indexes[i].PhysicalName < declarations.Indexes[j].PhysicalName
	})
	sort.Slice(declarations.Checks, func(i, j int) bool {
		return declarations.Checks[i].PhysicalName < declarations.Checks[j].PhysicalName
	})
	sort.Slice(declarations.Generated, func(i, j int) bool {
		return declarations.Generated[i].FieldID < declarations.Generated[j].FieldID
	})
	for _, key := range declarations.Keys {
		linker.addKey(key, false)
	}
	for _, index := range declarations.Indexes {
		linker.addIndex(index)
	}
	for _, check := range declarations.Checks {
		linker.addCheck(check)
	}
	for _, generated := range declarations.Generated {
		linker.addGenerated(generated)
	}
}

func (linker *modelLinker) resolveColumns(columns []string, span ir.SourceSpan, object string) ([]ir.FieldID, bool) {
	if len(columns) == 0 {
		linker.error(componentCode(object, "EMPTY"), fmt.Sprintf("%s requires at least one component", object), span)
		return nil, false
	}
	fields := make([]ir.FieldID, 0, len(columns))
	seen := make(map[ir.FieldID]struct{}, len(columns))
	valid := true
	for _, column := range columns {
		field, exists := linker.byColumn[column]
		if !exists {
			linker.error(componentCode(object, "MISSING"), fmt.Sprintf("%s component column %q does not resolve to a persisted field", object, column), span)
			valid = false
			continue
		}
		if _, duplicate := seen[field.ID]; duplicate {
			linker.error(componentCode(object, "DUPLICATE"), fmt.Sprintf("%s repeats component column %q", object, column), span)
			valid = false
			continue
		}
		seen[field.ID] = struct{}{}
		fields = append(fields, field.ID)
	}
	return fields, valid
}

func componentCode(object, suffix string) string {
	if object == "index" {
		return "P1_INDEX_COMPONENT_" + suffix
	}
	return "P1_KEY_COMPONENT_" + suffix
}

func (linker *modelLinker) addKey(declaration KeyDeclaration, generatePhysical bool) {
	if declaration.Kind != ir.KeyPrimary && declaration.Kind != ir.KeyUnique {
		linker.error("P1_KEY_KIND", fmt.Sprintf("unsupported key kind %q", declaration.Kind), declaration.Span)
		return
	}
	fields, valid := linker.validateFieldIDs(declaration.Fields, declaration.Span, "key")
	if !valid {
		return
	}
	for _, field := range fields {
		if field.Scalar == nil || field.Kind == ir.FieldRelation {
			linker.error("P1_KEY_COMPONENT_TYPE", fmt.Sprintf("field %s is not a persisted scalar key component", field.GoName), declaration.Span)
			valid = false
		}
		if declaration.Kind == ir.KeyPrimary && field.Scalar != nil && field.Scalar.Nullable {
			linker.error("P1_PRIMARY_KEY_NULLABLE", fmt.Sprintf("primary-key field %s is nullable", field.GoName), declaration.Span)
			valid = false
		}
	}
	if !valid {
		return
	}
	if declaration.Kind == ir.KeyPrimary && (linker.fragment.PrimaryKey != nil || linker.model.PrimaryKey != nil) {
		linker.error("P1_PRIMARY_KEY_DUPLICATE", fmt.Sprintf("model %s declares more than one primary key", linker.model.LogicalName), declaration.Span)
		return
	}

	shape := keyShape(declaration.Kind, declaration.Fields)
	if _, duplicate := linker.keyShapes[shape]; duplicate {
		linker.error("P1_KEY_DUPLICATE", fmt.Sprintf("model %s repeats %s key components", linker.model.LogicalName, declaration.Kind), declaration.Span)
		return
	}
	linker.keyShapes[shape] = struct{}{}

	physical := declaration.PhysicalName
	if physical == "" && generatePhysical {
		physical = linker.generatedPhysicalName(declaration.Kind, fields)
	}
	if !linker.validatePhysicalName(physical, "key", declaration.Span) {
		return
	}
	logicalName := logicalKeyName(declaration.Kind, fields)
	identity, diagnostic := linker.registry.Register(ir.ObjectKey, ir.OwnedIdentity(string(linker.model.ID), shape), declaration.Span)
	if diagnostic != nil {
		linker.diagnostics = append(linker.diagnostics, *diagnostic)
		return
	}
	key := ir.KeyIR{
		ID: ir.KeyIDFrom(identity), Kind: declaration.Kind, LogicalName: logicalName,
		PhysicalName: physical, Fields: append([]ir.FieldID(nil), declaration.Fields...),
	}
	selectorName := selectorName(fields)
	if declaration.Kind == ir.KeyPrimary || allNonNull(fields) {
		if existing, collision := linker.selectors[selectorName]; collision {
			linker.error("P1_SELECTOR_NAME_COLLISION", fmt.Sprintf("selector name %q for key %s collides with key %s", selectorName, key.ID, existing), declaration.Span)
			return
		}
		linker.selectors[selectorName] = key.ID
		linker.fragment.Selectors = append(linker.fragment.Selectors, ir.SelectorContractIR{KeyID: key.ID, Kind: key.Kind, Name: selectorName, Fields: append([]ir.FieldID(nil), declaration.Fields...)})
	}
	linker.physical[physical] = string(declaration.Kind) + " key"
	if declaration.Kind == ir.KeyPrimary {
		linker.fragment.PrimaryKey = &key
	} else {
		linker.fragment.Uniques = append(linker.fragment.Uniques, key)
	}
	leading := declaration.Fields[0]
	keyID := key.ID
	linker.fragment.EqualityIndexes = append(linker.fragment.EqualityIndexes, ir.EqualityIndexIR{FieldID: leading, Kind: ir.EqualityViaKey, KeyID: &keyID})
}

func (linker *modelLinker) validateFieldIDs(ids []ir.FieldID, span ir.SourceSpan, object string) ([]ir.FieldIR, bool) {
	if len(ids) == 0 {
		linker.error("P1_KEY_EMPTY", fmt.Sprintf("%s requires at least one ordered field", object), span)
		return nil, false
	}
	fields := make([]ir.FieldIR, 0, len(ids))
	seen := make(map[ir.FieldID]struct{}, len(ids))
	valid := true
	for _, id := range ids {
		field, exists := linker.fields[id]
		if !exists {
			linker.error("P1_KEY_COMPONENT_MISSING", fmt.Sprintf("key references unknown field ID %s", id), span)
			valid = false
			continue
		}
		if _, duplicate := seen[id]; duplicate {
			linker.error("P1_KEY_COMPONENT_DUPLICATE", fmt.Sprintf("key repeats field ID %s", id), span)
			valid = false
			continue
		}
		seen[id] = struct{}{}
		fields = append(fields, field)
	}
	return fields, valid
}

func (linker *modelLinker) generatedPhysicalName(kind ir.KeyKind, fields []ir.FieldIR) ir.SQLIdentifier {
	table := string(linker.model.Table.PhysicalName)
	if kind == ir.KeyPrimary {
		return ir.SQLIdentifier("pk_" + table)
	}
	parts := []string{"uq", table}
	for _, field := range fields {
		parts = append(parts, string(field.Scalar.Column))
	}
	return ir.SQLIdentifier(strings.Join(parts, "_"))
}

func firstAttributeSpan(attributes []ir.RawAttribute, names ...string) (ir.SourceSpan, bool) {
	for _, attribute := range attributes {
		for _, name := range names {
			if attribute.Name == name {
				return attribute.Span, true
			}
		}
	}
	return ir.SourceSpan{}, false
}

func keyShape(kind ir.KeyKind, fields []ir.FieldID) string {
	return string(kind) + "\x00" + fieldIDsKey(fields)
}

func fieldIDsKey(fields []ir.FieldID) string {
	parts := make([]string, len(fields))
	for index, field := range fields {
		parts[index] = string(field)
	}
	return strings.Join(parts, "\x00")
}

func logicalKeyName(kind ir.KeyKind, fields []ir.FieldIR) string {
	if kind == ir.KeyPrimary {
		return "primary"
	}
	return selectorName(fields)
}

func selectorName(fields []ir.FieldIR) string {
	parts := make([]string, len(fields))
	for index, field := range fields {
		parts[index] = field.LogicalName
		if parts[index] == "" {
			parts[index] = field.GoName
		}
	}
	return strings.Join(parts, "_")
}

func allNonNull(fields []ir.FieldIR) bool {
	for _, field := range fields {
		if field.Scalar == nil || field.Scalar.Nullable {
			return false
		}
	}
	return true
}
