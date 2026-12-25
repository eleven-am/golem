package relation

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
)

const (
	maxIndexNameLength = 63
	indexNameHashSize  = 8
)

// ApplyForeignKeyIndexes gives every foreign key whose local columns are not
// already served by a leading primary key, unique constraint or portable plain
// B-tree index a deterministic portable index named
// idx_<table>_<column>_<column>. Names beyond the 63-byte identifier limit are
// shortened with a stable hash suffix. Foreign keys sharing local columns share
// one index. A name that collides with an existing schema object is reported
// and leaves base unchanged.
func ApplyForeignKeyIndexes(base *ir.ModelIR, registry *ir.IDRegistry) []ir.Diagnostic {
	if base == nil || registry == nil {
		return []ir.Diagnostic{ir.NewError("P1_MODEL_IR_REQUIRED", "foreign-key indexing requires a ModelIR and the compilation-unit ID registry", ir.SourceSpan{})}
	}
	models := make(map[ir.ModelID]*ir.ModelDeclIR, len(base.Models))
	taken := make(map[ir.SQLIdentifier]struct{})
	for index := range base.Models {
		model := &base.Models[index]
		models[model.ID] = model
		reserveSchemaNames(taken, *model)
	}

	generated := make(map[ir.ModelID][]ir.IndexIR)
	var diagnostics []ir.Diagnostic
	for _, edge := range base.Relations {
		model := models[edge.SourceModel]
		if edge.ForeignKey == nil || model == nil {
			continue
		}
		pending := generated[model.ID]
		if foreignKeyColumnsServed(*model, pending, edge.LocalFields) {
			continue
		}
		index, diagnostic := foreignKeyIndex(*model, edge, registry)
		if diagnostic != nil {
			diagnostics = append(diagnostics, *diagnostic)
			continue
		}
		if _, collision := taken[index.PhysicalName]; collision {
			diagnostics = append(diagnostics, ir.NewError("P1_FOREIGN_KEY_INDEX_NAME_COLLISION", fmt.Sprintf("generated foreign-key index name %q collides with an existing schema object; declare an index on the foreign-key columns to override it", index.PhysicalName), ir.SourceSpan{}))
			continue
		}
		taken[index.PhysicalName] = struct{}{}
		generated[model.ID] = append(pending, index)
	}
	if len(diagnostics) != 0 {
		ir.SortDiagnostics(diagnostics)
		return diagnostics
	}
	for modelID, indexes := range generated {
		model := models[modelID]
		model.Indexes = append(model.Indexes, indexes...)
		sort.Slice(model.Indexes, func(i, j int) bool { return model.Indexes[i].ID < model.Indexes[j].ID })
	}
	return nil
}

func reserveSchemaNames(taken map[ir.SQLIdentifier]struct{}, model ir.ModelDeclIR) {
	taken[model.Table.PhysicalName] = struct{}{}
	if model.PrimaryKey != nil {
		taken[model.PrimaryKey.PhysicalName] = struct{}{}
	}
	for _, key := range model.Uniques {
		taken[key.PhysicalName] = struct{}{}
	}
	for _, index := range model.Indexes {
		taken[index.PhysicalName] = struct{}{}
	}
}

func foreignKeyColumnsServed(model ir.ModelDeclIR, pending []ir.IndexIR, columns []ir.FieldID) bool {
	if model.PrimaryKey != nil && leadsWith(model.PrimaryKey.Fields, columns) {
		return true
	}
	for _, key := range model.Uniques {
		if leadsWith(key.Fields, columns) {
			return true
		}
	}
	for _, index := range slices.Concat(model.Indexes, pending) {
		if indexLeadsWith(index, columns) {
			return true
		}
	}
	return false
}

func leadsWith(fields, columns []ir.FieldID) bool {
	return len(fields) >= len(columns) && slices.Equal(fields[:len(columns)], columns)
}

func indexLeadsWith(index ir.IndexIR, columns []ir.FieldID) bool {
	if index.Method != ir.IndexBTree || index.Predicate != nil || index.Provider != ir.ProviderScopePortable || len(index.Keys) < len(columns) {
		return false
	}
	for position, column := range columns {
		key := index.Keys[position]
		if key.Expr != nil || key.Column == nil || *key.Column != column {
			return false
		}
	}
	return true
}

func foreignKeyIndex(model ir.ModelDeclIR, edge ir.RelationIR, registry *ir.IDRegistry) (ir.IndexIR, *ir.Diagnostic) {
	identity, diagnostic := registry.Register(ir.ObjectIndex, ir.OwnedIdentity(string(model.ID), "foreign-key-index\x00"+string(edge.ForeignKey.ID)), ir.SourceSpan{})
	if diagnostic != nil {
		return ir.IndexIR{}, diagnostic
	}
	columns := make(map[ir.FieldID]ir.SQLIdentifier, len(model.Fields))
	for _, field := range model.Fields {
		if field.Scalar != nil {
			columns[field.ID] = field.Scalar.Column
		}
	}
	names := []string{"idx", string(model.Table.PhysicalName)}
	keys := make([]ir.IndexKeyIR, len(edge.LocalFields))
	for position := range edge.LocalFields {
		fieldID := edge.LocalFields[position]
		names = append(names, string(columns[fieldID]))
		keys[position] = ir.IndexKeyIR{Column: &fieldID, Direction: ir.SortAsc, Nulls: ir.NullsDefault}
	}
	return ir.IndexIR{
		ID:           ir.IndexIDFrom(identity),
		ModelID:      model.ID,
		PhysicalName: boundedIndexName(strings.Join(names, "_")),
		Method:       ir.IndexBTree,
		Keys:         keys,
		Include:      []ir.FieldID{},
		Provider:     ir.ProviderScopePortable,
	}, nil
}

func boundedIndexName(name string) ir.SQLIdentifier {
	if len(name) <= maxIndexNameLength {
		return ir.SQLIdentifier(name)
	}
	digest := sha256.Sum256([]byte(name))
	suffix := "_" + hex.EncodeToString(digest[:])[:indexNameHashSize]
	return ir.SQLIdentifier(name[:maxIndexNameLength-len(suffix)] + suffix)
}
