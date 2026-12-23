package golem

import (
	"fmt"

	semantickey "github.com/eleven-am/golem/go/internal/semantic/key"
)

type rowIdentity struct {
	fields []FieldID
	cells  []readCell
	token  RuntimeSemanticIdentityToken
}

// RuntimeRowIdentity is the primary-key identity of one read row: its key
// fields, their values, and a canonical token; the zero value is absent.
// It is used by the golem runtime; applications do not use it directly.
type RuntimeRowIdentity struct{ state *rowIdentity }

// RuntimeNewRowIdentity builds a row identity from key fields and their
// present cells in matching order, failing when the lists are empty or differ
// in length, a cell belongs to another field or has no value, or the values
// cannot be encoded. It is called by the golem runtime; applications do not call it directly.
func RuntimeNewRowIdentity(fields []FieldID, cells []RuntimeReadCell) (RuntimeRowIdentity, error) {
	if len(fields) == 0 || len(fields) != len(cells) {
		return RuntimeRowIdentity{}, fmt.Errorf("row identity: %d fields and %d cells do not describe a key", len(fields), len(cells))
	}
	state := &rowIdentity{fields: append([]FieldID(nil), fields...), cells: make([]readCell, len(cells))}
	values := make([]any, len(cells))
	for index, cell := range cells {
		if fields[index] == (FieldID{}) || cell.field != fields[index] {
			return RuntimeRowIdentity{}, fmt.Errorf("row identity: cell %d does not belong to key field %x", index, fields[index])
		}
		if cell.cell.state != ReadPresent {
			return RuntimeRowIdentity{}, fmt.Errorf("row identity: key field %x has no value", fields[index])
		}
		state.cells[index] = cloneReadCell(cell.cell)
		values[index] = cell.cell.value
	}
	key, err := semantickey.Encode(values)
	if err != nil {
		return RuntimeRowIdentity{}, fmt.Errorf("row identity: %w", err)
	}
	state.token = runtimeSemanticIdentityToken(key)
	return RuntimeRowIdentity{state: state}, nil
}

// Present reports whether the identity is set.
func (identity RuntimeRowIdentity) Present() bool { return identity.state != nil }

// Fields returns a copy of the key fields, or nil when the identity is absent.
func (identity RuntimeRowIdentity) Fields() []FieldID {
	if identity.state == nil {
		return nil
	}
	return append([]FieldID(nil), identity.state.fields...)
}

// Values returns copies of the key values, or nil when the identity is absent.
func (identity RuntimeRowIdentity) Values() []any {
	if identity.state == nil {
		return nil
	}
	values := make([]any, len(identity.state.cells))
	for index, cell := range identity.state.cells {
		values[index] = cloneReadCell(cell).value
	}
	return values
}

// Token returns the canonical token of the key values, or the zero token when
// the identity is absent.
func (identity RuntimeRowIdentity) Token() RuntimeSemanticIdentityToken {
	if identity.state == nil {
		return RuntimeSemanticIdentityToken{}
	}
	return identity.state.token
}

// RuntimeModelRowWithIdentity returns a copy of row carrying identity.
// It is called by the golem runtime; applications do not call it directly.
func RuntimeModelRowWithIdentity(row RuntimeModelRow, identity RuntimeRowIdentity) RuntimeModelRow {
	result := cloneRuntimeModelRow(row)
	result.identity = identity.state
	return result
}

// RuntimeModelRowIdentity returns row's identity, which is absent when the row
// has none. It is called by the golem runtime; applications do not call it directly.
func RuntimeModelRowIdentity(row RuntimeModelRow) RuntimeRowIdentity {
	return RuntimeRowIdentity{state: row.identity}
}

// RuntimeTypedRowIdentity returns a typed row's identity, which is absent when
// the row has none. It is reserved for the golem runtime; applications do not call it directly.
func RuntimeTypedRowIdentity[M any](row Row[M]) RuntimeRowIdentity {
	return RuntimeRowIdentity{state: row.identity}
}
