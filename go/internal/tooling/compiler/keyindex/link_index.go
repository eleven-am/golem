package keyindex

import (
	"encoding/json"
	"fmt"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
)

func (linker *modelLinker) addIndex(declaration IndexDeclaration) {
	if len(declaration.Keys) == 0 {
		linker.error("P1_INDEX_EMPTY", "index requires at least one ordered key", declaration.Span)
		return
	}
	if declaration.Method == "" {
		declaration.Method = ir.IndexBTree
	}
	if declaration.Provider == "" {
		declaration.Provider = ir.ProviderScopePortable
	}
	declaration.Keys = append([]ir.IndexKeyIR(nil), declaration.Keys...)
	declaration.Include = append([]ir.FieldID(nil), declaration.Include...)
	if declaration.Predicate != nil {
		predicate := *declaration.Predicate
		declaration.Predicate = &predicate
	}
	valid := true
	seenColumns := make(map[ir.FieldID]struct{})
	for index := range declaration.Keys {
		key := &declaration.Keys[index]
		if (key.Column == nil) == (key.Expr == nil) {
			linker.error("P1_INDEX_KEY_SHAPE", "index key must set exactly one of Column or Expr", declaration.Span)
			valid = false
			continue
		}
		if key.Column != nil {
			field, exists := linker.fields[*key.Column]
			if !exists {
				linker.error("P1_INDEX_COMPONENT_MISSING", fmt.Sprintf("index references unknown field ID %s", *key.Column), declaration.Span)
				valid = false
			} else if field.Scalar == nil || field.Kind == ir.FieldRelation {
				linker.error("P1_INDEX_COMPONENT_TYPE", fmt.Sprintf("field %s is not a persisted scalar index component", field.GoName), declaration.Span)
				valid = false
			}
			if _, duplicate := seenColumns[*key.Column]; duplicate {
				linker.error("P1_INDEX_COMPONENT_DUPLICATE", fmt.Sprintf("index repeats field ID %s", *key.Column), declaration.Span)
				valid = false
			}
			seenColumns[*key.Column] = struct{}{}
		} else if key.Expr.Kind == "" {
			linker.error("P1_INDEX_EXPRESSION_EMPTY", "index expression key requires a typed expression", declaration.Span)
			valid = false
		}
		if key.Direction == "" {
			key.Direction = ir.SortAsc
		} else if key.Direction != ir.SortAsc && key.Direction != ir.SortDesc {
			linker.error("P1_INDEX_DIRECTION", fmt.Sprintf("unknown index direction %q", key.Direction), declaration.Span)
			valid = false
		}
		if key.Nulls == "" {
			key.Nulls = ir.NullsDefault
		} else if key.Nulls != ir.NullsDefault && key.Nulls != ir.NullsFirst && key.Nulls != ir.NullsLast {
			linker.error("P1_INDEX_NULLS_ORDER", fmt.Sprintf("unknown index null ordering %q", key.Nulls), declaration.Span)
			valid = false
		}
	}
	includeSeen := make(map[ir.FieldID]struct{}, len(declaration.Include))
	for _, fieldID := range declaration.Include {
		field, exists := linker.fields[fieldID]
		if !exists {
			linker.error("P1_INDEX_INCLUDE_MISSING", fmt.Sprintf("index includes unknown field ID %s", fieldID), declaration.Span)
			valid = false
		} else if field.Scalar == nil || field.Kind == ir.FieldRelation {
			linker.error("P1_INDEX_INCLUDE_TYPE", fmt.Sprintf("field %s is not a persisted scalar include field", field.GoName), declaration.Span)
			valid = false
		}
		if _, duplicate := includeSeen[fieldID]; duplicate {
			linker.error("P1_INDEX_INCLUDE_DUPLICATE", fmt.Sprintf("index repeats include field ID %s", fieldID), declaration.Span)
			valid = false
		}
		includeSeen[fieldID] = struct{}{}
	}
	if declaration.Predicate != nil && declaration.Predicate.Kind == "" {
		linker.error("P1_INDEX_PREDICATE_EMPTY", "partial index requires a typed predicate", declaration.Span)
		valid = false
	}
	if !validProviderScope(declaration.Provider) {
		linker.error("P1_PROVIDER_SCOPE", fmt.Sprintf("unknown index provider scope %q", declaration.Provider), declaration.Span)
		valid = false
	}
	if !linker.validatePhysicalName(declaration.PhysicalName, "index", declaration.Span) {
		valid = false
	}
	if !valid {
		return
	}
	payload := struct {
		Unique    bool
		Method    ir.IndexMethod
		Keys      []ir.IndexKeyIR
		Include   []ir.FieldID
		Predicate *ir.SchemaPredicateIR
		Provider  ir.ProviderScope
	}{declaration.Unique, declaration.Method, declaration.Keys, declaration.Include, declaration.Predicate, declaration.Provider}
	encoded, _ := json.Marshal(payload)
	identity, diagnostic := linker.registry.Register(ir.ObjectIndex, ir.OwnedIdentity(string(linker.model.ID), "index\x00"+string(encoded)), declaration.Span)
	if diagnostic != nil {
		linker.diagnostics = append(linker.diagnostics, *diagnostic)
		return
	}
	index := ir.IndexIR{
		ID: ir.IndexIDFrom(identity), ModelID: linker.model.ID, PhysicalName: declaration.PhysicalName,
		Unique: declaration.Unique, Method: declaration.Method, Keys: append([]ir.IndexKeyIR(nil), declaration.Keys...),
		Include: append([]ir.FieldID(nil), declaration.Include...), Predicate: declaration.Predicate, Provider: declaration.Provider,
	}
	linker.physical[declaration.PhysicalName] = "index"
	linker.fragment.Indexes = append(linker.fragment.Indexes, index)
	if entry, ok := EqualityEntryForIndex(index); ok {
		linker.fragment.EqualityIndexes = append(linker.fragment.EqualityIndexes, entry)
	}
}

// EqualityEntryForIndex returns the equality access path an index provides for
// its leading column. Only a B-tree index with a plain leading column provides
// one.
func EqualityEntryForIndex(index ir.IndexIR) (ir.EqualityIndexIR, bool) {
	if index.Method != ir.IndexBTree || len(index.Keys) == 0 || index.Keys[0].Column == nil || index.Keys[0].Expr != nil {
		return ir.EqualityIndexIR{}, false
	}
	indexID := index.ID
	return ir.EqualityIndexIR{FieldID: *index.Keys[0].Column, Kind: ir.EqualityViaIndex, IndexID: &indexID}, true
}

func (linker *modelLinker) addCheck(declaration CheckDeclaration) {
	if declaration.Predicate.Kind == "" {
		linker.error("P1_CHECK_PREDICATE_EMPTY", "check requires a typed predicate", declaration.Span)
		return
	}
	if declaration.Provider == "" {
		declaration.Provider = ir.ProviderScopePortable
	}
	if !validProviderScope(declaration.Provider) {
		linker.error("P1_PROVIDER_SCOPE", fmt.Sprintf("unknown check provider scope %q", declaration.Provider), declaration.Span)
		return
	}
	if !linker.validatePhysicalName(declaration.PhysicalName, "check", declaration.Span) {
		return
	}
	predicate, _ := json.Marshal(declaration.Predicate)
	canonical := "check\x00" + string(declaration.Provider) + "\x00" + string(predicate)
	identity, diagnostic := linker.registry.Register(ir.ObjectCheck, ir.OwnedIdentity(string(linker.model.ID), canonical), declaration.Span)
	if diagnostic != nil {
		linker.diagnostics = append(linker.diagnostics, *diagnostic)
		return
	}
	check := ir.CheckIR{ID: ir.CheckIDFrom(identity), PhysicalName: declaration.PhysicalName, Predicate: declaration.Predicate, Provider: declaration.Provider}
	linker.physical[declaration.PhysicalName] = "check"
	linker.fragment.Checks = append(linker.fragment.Checks, check)
}
