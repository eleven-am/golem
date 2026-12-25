package relation

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/tooling/compiler/keyindex"
)

const (
	maxIndexNameLength = 63
	indexNameHashSize  = 8
)

// ApplyForeignKeyIndexes gives every foreign key whose local columns are not
// already served by a leading primary key, unique constraint or portable plain
// B-tree index a deterministic portable index named
// idx_<table>_<column>_<column>, registered as the index equality-access path
// of its leading column exactly as a declared index is. The result does not
// depend on relation order: candidate column lists are considered longest
// first, so a generated index on (a, b) also serves a foreign key on (a), and
// foreign keys sharing columns share one index. A name beyond the 63-byte
// identifier limit, shared by several generated indexes, or already taken by
// another schema object (compared case-insensitively) uses a form carrying a
// stable hash suffix for every index that wants it; only a collision of that
// form is reported and leaves base unchanged.
func ApplyForeignKeyIndexes(base *ir.ModelIR, registry *ir.IDRegistry) []ir.Diagnostic {
	if base == nil || registry == nil {
		return []ir.Diagnostic{ir.NewError("P1_MODEL_IR_REQUIRED", "foreign-key indexing requires a ModelIR and the compilation-unit ID registry", ir.SourceSpan{})}
	}
	models := make(map[ir.ModelID]*ir.ModelDeclIR, len(base.Models))
	taken := make(map[string]struct{})
	for index := range base.Models {
		model := &base.Models[index]
		models[model.ID] = model
		reserveSchemaNames(taken, *model)
	}

	var diagnostics []ir.Diagnostic
	var generated []ir.IndexIR
	for index := range base.Models {
		model := &base.Models[index]
		for _, columns := range uncoveredColumnLists(*model, base.Relations) {
			created, diagnostic := foreignKeyIndex(*model, columns, registry)
			if diagnostic != nil {
				diagnostics = append(diagnostics, *diagnostic)
				continue
			}
			generated = append(generated, created)
		}
	}
	generated, diagnostics = nameGeneratedIndexes(generated, taken, diagnostics)
	if len(diagnostics) != 0 {
		ir.SortDiagnostics(diagnostics)
		return diagnostics
	}
	for _, index := range generated {
		model := models[index.ModelID]
		model.Indexes = append(model.Indexes, index)
		if entry, ok := keyindex.EqualityEntryForIndex(index); ok {
			model.EqualityIndexes = append(model.EqualityIndexes, entry)
		}
	}
	return nil
}

func uncoveredColumnLists(model ir.ModelDeclIR, relations []ir.RelationIR) [][]ir.FieldID {
	byIdentity := make(map[string][]ir.FieldID)
	for _, edge := range relations {
		if edge.ForeignKey != nil && edge.SourceModel == model.ID && !foreignKeyColumnsServed(model, edge.LocalFields) {
			byIdentity[joinFieldIDs(edge.LocalFields)] = edge.LocalFields
		}
	}
	candidates := make([][]ir.FieldID, 0, len(byIdentity))
	for _, columns := range byIdentity {
		candidates = append(candidates, columns)
	}
	sort.Slice(candidates, func(i, j int) bool {
		if len(candidates[i]) != len(candidates[j]) {
			return len(candidates[i]) > len(candidates[j])
		}
		return joinFieldIDs(candidates[i]) < joinFieldIDs(candidates[j])
	})
	var selected [][]ir.FieldID
	for _, columns := range candidates {
		if !slices.ContainsFunc(selected, func(chosen []ir.FieldID) bool { return leadsWith(chosen, columns) }) {
			selected = append(selected, columns)
		}
	}
	return selected
}

func nameGeneratedIndexes(generated []ir.IndexIR, taken map[string]struct{}, diagnostics []ir.Diagnostic) ([]ir.IndexIR, []ir.Diagnostic) {
	wanted := make(map[string]int, len(generated))
	for _, index := range generated {
		wanted[nameKey(index.PhysicalName)]++
	}
	final := make(map[string]struct{}, len(generated))
	for position := range generated {
		index := &generated[position]
		key := nameKey(index.PhysicalName)
		if _, existing := taken[key]; existing || wanted[key] > 1 {
			index.PhysicalName = hashedIndexName(string(index.PhysicalName), string(index.ID))
			key = nameKey(index.PhysicalName)
		}
		_, existing := taken[key]
		if _, duplicate := final[key]; existing || duplicate {
			diagnostics = append(diagnostics, ir.NewError("P1_FOREIGN_KEY_INDEX_NAME_COLLISION", fmt.Sprintf("generated foreign-key index name %q collides with an existing schema object; declare an index on the foreign-key columns under another name", index.PhysicalName), ir.SourceSpan{}))
		}
		final[key] = struct{}{}
	}
	return generated, diagnostics
}

func nameKey(name ir.SQLIdentifier) string {
	return strings.ToLower(string(name))
}

func reserveSchemaNames(taken map[string]struct{}, model ir.ModelDeclIR) {
	taken[nameKey(model.Table.PhysicalName)] = struct{}{}
	if model.PrimaryKey != nil {
		taken[nameKey(model.PrimaryKey.PhysicalName)] = struct{}{}
	}
	for _, key := range model.Uniques {
		taken[nameKey(key.PhysicalName)] = struct{}{}
	}
	for _, index := range model.Indexes {
		taken[nameKey(index.PhysicalName)] = struct{}{}
	}
}

func foreignKeyColumnsServed(model ir.ModelDeclIR, columns []ir.FieldID) bool {
	if model.PrimaryKey != nil && leadsWith(model.PrimaryKey.Fields, columns) {
		return true
	}
	for _, key := range model.Uniques {
		if leadsWith(key.Fields, columns) {
			return true
		}
	}
	for _, index := range model.Indexes {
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

func foreignKeyIndex(model ir.ModelDeclIR, localFields []ir.FieldID, registry *ir.IDRegistry) (ir.IndexIR, *ir.Diagnostic) {
	identity, diagnostic := registry.Register(ir.ObjectIndex, ir.OwnedIdentity(string(model.ID), "foreign-key-index\x00"+joinFieldIDs(localFields)), ir.SourceSpan{})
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
	keys := make([]ir.IndexKeyIR, len(localFields))
	for position := range localFields {
		fieldID := localFields[position]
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

func joinFieldIDs(fields []ir.FieldID) string {
	parts := make([]string, len(fields))
	for position, field := range fields {
		parts[position] = string(field)
	}
	return strings.Join(parts, "\x00")
}

func boundedIndexName(name string) ir.SQLIdentifier {
	if len(name) <= maxIndexNameLength {
		return ir.SQLIdentifier(name)
	}
	return hashedIndexName(name, name)
}

func hashedIndexName(name, discriminator string) ir.SQLIdentifier {
	digest := sha256.Sum256([]byte(discriminator))
	suffix := "_" + hex.EncodeToString(digest[:])[:indexNameHashSize]
	if len(name)+len(suffix) > maxIndexNameLength {
		name = name[:maxIndexNameLength-len(suffix)]
	}
	return ir.SQLIdentifier(name + suffix)
}
