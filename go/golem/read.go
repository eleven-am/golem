package golem

import (
	"fmt"
	"reflect"
	"strconv"
	"time"
)

// ReadState distinguishes an omitted field from a selected null and a selected
// value. ReadNull intentionally does not disclose whether null came from storage
// or authorization masking.
type ReadState uint8

const (
	ReadUnselected ReadState = iota
	ReadNull
	ReadPresent
)

// ReadValue is an immutable typed result cell.
type ReadValue[V any] struct {
	state ReadState
	value V
	clone func(V) V
}

// State reports whether the cell is unselected, selected and null, or selected
// with a value.
func (value ReadValue[V]) State() ReadState { return value.state }

// IsSelected reports whether the read selected the cell, whether or not it
// holds a value.
func (value ReadValue[V]) IsSelected() bool { return value.state != ReadUnselected }

// IsNull reports whether the cell was selected and read as null. See ReadState
// for what a null may stand for.
func (value ReadValue[V]) IsNull() bool { return value.state == ReadNull }

// IsPresent reports whether the cell holds a value.
func (value ReadValue[V]) IsPresent() bool { return value.state == ReadPresent }

// Get returns the value and true when the cell holds one, and the zero value
// and false when it is unselected or null. Mutable values such as slices are
// copied on every call, so changing the result does not change the row.
func (value ReadValue[V]) Get() (V, bool) {
	if value.state != ReadPresent {
		var zero V
		return zero, false
	}
	if value.clone != nil {
		return value.clone(value.value), true
	}
	return value.value, true
}

type readCell struct {
	state ReadState
	value any
	clone func(any) any
}

// RuntimeReadCell is the representation-opaque handoff from the runtime
// decoder to the public Row. Application code cannot inspect or mutate its payload.
type RuntimeReadCell struct {
	field FieldID
	cell  readCell
}

// FieldID returns the field the cell belongs to.
func (cell RuntimeReadCell) FieldID() FieldID { return cell.field }

// RuntimeModelRow is the representation-opaque row assembled by the runtime
// before a generated model type is known. It remains model-ID checked when a
// generated accessor turns it into Row[M].
type RuntimeModelRow struct {
	model       ModelID
	cells       map[FieldID]readCell
	counts      map[relationCountKey]readCell
	occurrences map[runtimeOccurrenceKey]readCell
	identity    *rowIdentity
	// cdcExact is set only by RuntimeCDCModelRow. Ordinary public/authorized
	// rows deliberately cannot be reinterpreted as exact database images:
	// ReadNull intentionally conflates stored NULL with authorization masking.
	cdcExact bool
}

// ModelID returns the model the row belongs to.
func (row RuntimeModelRow) ModelID() ModelID { return row.model }

// RuntimeTransportValue is the representation-opaque GraphQL/code-generation
// view of one already authorized public cell. It preserves unselected versus
// masked/null versus present and clones mutable values on every read.
type RuntimeTransportValue struct{ cell readCell }

// State reports whether the cell is unselected, null, or present.
func (value RuntimeTransportValue) State() ReadState { return value.cell.state }

// Get returns a fresh copy of the cell's value and true when it is present,
// and nil and false otherwise. A scalar list is returned as a
// RuntimeScalarListValue.
func (value RuntimeTransportValue) Get() (any, bool) {
	if value.cell.state != ReadPresent {
		return nil, false
	}
	raw := cloneReadCell(value.cell).value
	if list, ok := raw.(runtimeScalarList); ok {
		return RuntimeScalarListValue{canonical: append([]byte(nil), list.raw...)}, true
	}
	return raw, true
}

// RuntimeScalarListValue is a scalar list returned by
// RuntimeTransportValue.Get, kept as its exact canonical JSON array. It is
// used by the GraphQL layer; applications do not use it directly.
type RuntimeScalarListValue struct{ canonical []byte }

// CanonicalJSON returns a copy of the list's canonical JSON array encoding.
func (value RuntimeScalarListValue) CanonicalJSON() []byte {
	return append([]byte(nil), value.canonical...)
}

// RuntimeTransportField returns the transport view of one field cell of row. A
// zero field yields an unselected value. It is called by the GraphQL layer;
// applications do not call it directly.
func RuntimeTransportField(row RuntimeModelRow, field FieldID) RuntimeTransportValue {
	if field == (FieldID{}) {
		return RuntimeTransportValue{}
	}
	return RuntimeTransportValue{cell: cloneReadCell(row.cells[field])}
}

// RuntimeTransportOccurrence returns the transport view of the relation result
// stored for field at one GraphQL response occurrence. A zero field or
// occurrence yields an unselected value. It is called by the GraphQL layer;
// applications do not call it directly.
func RuntimeTransportOccurrence(row RuntimeModelRow, field FieldID, occurrence RuntimeOccurrenceID) RuntimeTransportValue {
	if field == (FieldID{}) || occurrence == 0 {
		return RuntimeTransportValue{}
	}
	return RuntimeTransportValue{cell: cloneReadCell(row.occurrences[runtimeOccurrenceKey{field: field, occurrence: uint32(occurrence)}])}
}

// RuntimeTransportRelationCount returns the transport view of the to-many
// relation count stored for field and relation at occurrence. Occurrence zero
// addresses the ordinary projection. A zero field or relation yields an
// unselected value. It is called by the GraphQL layer; applications do not
// call it directly.
func RuntimeTransportRelationCount(row RuntimeModelRow, field FieldID, relation RelationID, occurrence RuntimeOccurrenceID) RuntimeTransportValue {
	if field == (FieldID{}) || relation == (RelationID{}) {
		return RuntimeTransportValue{}
	}
	return RuntimeTransportValue{cell: cloneReadCell(row.counts[relationCountKey{field: field, relation: relation, occurrence: uint32(occurrence)}])}
}

type relationCountKey struct {
	field      FieldID
	relation   RelationID
	occurrence uint32
}

type runtimeOccurrenceKey struct {
	field      FieldID
	occurrence uint32
}

// RuntimeOccurrenceID addresses one GraphQL response-path occurrence. Zero is
// reserved for the ordinary generated Go projection API.
type RuntimeOccurrenceID uint32

// RuntimeOccurrenceCell is the representation-opaque handoff for one relation
// result addressed by a GraphQL response occurrence. Build it with
// RuntimeNullOccurrenceCell, RuntimeToOneOccurrenceCell or
// RuntimeToManyOccurrenceCell; applications do not use it directly.
type RuntimeOccurrenceCell struct {
	field      FieldID
	occurrence RuntimeOccurrenceID
	cell       readCell
}

// RuntimeRelationCountCell is the representation-opaque handoff for one
// authorized to-many relation count. Counts use relation identities rather
// than field identities so selecting both the relation rows and its count does
// not make the two result cells collide.
type RuntimeRelationCountCell struct {
	field      FieldID
	relation   RelationID
	occurrence RuntimeOccurrenceID
	cell       readCell
}

// RuntimePresentRelationCountCell records a selected relation count of value
// for the ordinary projection. It is called by the golem runtime; applications
// do not call it directly.
func RuntimePresentRelationCountCell(field FieldID, relation RelationID, value int64) RuntimeRelationCountCell {
	return RuntimeRelationCountCell{field: field, relation: relation, cell: readCell{state: ReadPresent, value: value}}
}

// RuntimeNullRelationCountCell records a selected relation count that is null
// for the ordinary projection. It is called by the golem runtime; applications
// do not call it directly.
func RuntimeNullRelationCountCell(field FieldID, relation RelationID) RuntimeRelationCountCell {
	return RuntimeRelationCountCell{field: field, relation: relation, cell: readCell{state: ReadNull}}
}

// RuntimePresentRelationCountOccurrenceCell records a selected relation count
// of value at a GraphQL response occurrence. It is called by the golem
// runtime; applications do not call it directly.
func RuntimePresentRelationCountOccurrenceCell(field FieldID, relation RelationID, occurrence RuntimeOccurrenceID, value int64) RuntimeRelationCountCell {
	return RuntimeRelationCountCell{field: field, relation: relation, occurrence: occurrence, cell: readCell{state: ReadPresent, value: value}}
}

// RuntimeNullRelationCountOccurrenceCell records a selected relation count
// that is null at a GraphQL response occurrence. It is called by the golem
// runtime; applications do not call it directly.
func RuntimeNullRelationCountOccurrenceCell(field FieldID, relation RelationID, occurrence RuntimeOccurrenceID) RuntimeRelationCountCell {
	return RuntimeRelationCountCell{field: field, relation: relation, occurrence: occurrence, cell: readCell{state: ReadNull}}
}

// RuntimeNullReadCell records a selected field whose value is null. It is
// called by the golem runtime; applications do not call it directly.
func RuntimeNullReadCell(field FieldID) RuntimeReadCell {
	return RuntimeReadCell{field: field, cell: readCell{state: ReadNull}}
}

// RuntimePresentReadCell records one already decoded value. Mutable values must
// provide a copier; immutable scalar values may pass nil.
func RuntimePresentReadCell[V any](field FieldID, value V, clone func(V) V) RuntimeReadCell {
	cell := readCell{state: ReadPresent, value: value}
	if clone != nil {
		cell.clone = func(raw any) any { return clone(raw.(V)) }
	}
	return RuntimeReadCell{field: field, cell: cell}
}

type runtimeScalarList struct{ raw []byte }

// RuntimeScalarListReadCell retains an exact canonical JSON array until the
// generated typed accessor supplies its element type.
func RuntimeScalarListReadCell(field FieldID, canonical []byte) RuntimeReadCell {
	value := runtimeScalarList{raw: append([]byte(nil), canonical...)}
	return RuntimePresentReadCell(field, value, func(input runtimeScalarList) runtimeScalarList {
		return runtimeScalarList{raw: append([]byte(nil), input.raw...)}
	})
}

// Row is one immutable, model-typed projected result.
type Row[M any] struct {
	model       ModelID
	cells       map[FieldID]readCell
	counts      map[relationCountKey]readCell
	occurrences map[runtimeOccurrenceKey]readCell
	identity    *rowIdentity
	_           func() M
}

// RuntimeReadRow validates and owns decoded cells at the public runtime
// boundary. Duplicate and zero field identities are always rejected.
func RuntimeReadRow[M any](descriptor ModelDescriptor[M], cells ...RuntimeReadCell) (Row[M], error) {
	model := descriptor.Metadata().ModelID()
	runtime, err := RuntimeModelReadRow(model, cells...)
	if err != nil {
		return Row[M]{}, err
	}
	return RuntimeTypedReadRow(descriptor, runtime)
}

// RuntimeModelReadRow validates and owns decoded cells without requiring the
// application model's Go type. It is intended only for runtime composition.
func RuntimeModelReadRow(model ModelID, cells ...RuntimeReadCell) (RuntimeModelRow, error) {
	return RuntimeModelReadRowWithCounts(model, cells, nil)
}

// RuntimeModelReadRowWithCounts validates and owns decoded scalar/relation
// cells and authorized relation counts without requiring the generated model's
// Go type.
func RuntimeModelReadRowWithCounts(model ModelID, cells []RuntimeReadCell, counts []RuntimeRelationCountCell) (RuntimeModelRow, error) {
	return RuntimeModelReadRowWithOccurrences(model, cells, counts, nil)
}

// RuntimeModelReadRowWithOccurrences retains independently addressed aliased
// relation/count results while ordinary typed projections keep occurrence zero.
func RuntimeModelReadRowWithOccurrences(model ModelID, cells []RuntimeReadCell, counts []RuntimeRelationCountCell, occurrences []RuntimeOccurrenceCell) (RuntimeModelRow, error) {
	if model == (ModelID{}) {
		return RuntimeModelRow{}, fmt.Errorf("read row: model has a zero identity")
	}
	result := RuntimeModelRow{model: model, cells: make(map[FieldID]readCell, len(cells)), counts: make(map[relationCountKey]readCell, len(counts)), occurrences: make(map[runtimeOccurrenceKey]readCell, len(occurrences))}
	for index, value := range cells {
		if value.field == (FieldID{}) {
			return RuntimeModelRow{}, fmt.Errorf("read row: cell %d has a zero field identity", index)
		}
		if value.cell.state != ReadNull && value.cell.state != ReadPresent {
			return RuntimeModelRow{}, fmt.Errorf("read row: cell %d has invalid state %d", index, value.cell.state)
		}
		if _, duplicate := result.cells[value.field]; duplicate {
			return RuntimeModelRow{}, fmt.Errorf("read row: duplicate field identity %x", value.field)
		}
		result.cells[value.field] = cloneReadCell(value.cell)
	}
	for index, value := range counts {
		if value.field == (FieldID{}) || value.relation == (RelationID{}) {
			return RuntimeModelRow{}, fmt.Errorf("read row: count %d has a zero field or relation identity", index)
		}
		if value.cell.state != ReadPresent && value.cell.state != ReadNull {
			return RuntimeModelRow{}, fmt.Errorf("read row: count %d has invalid state %d", index, value.cell.state)
		}
		if value.cell.state == ReadPresent {
			if _, ok := value.cell.value.(int64); !ok {
				return RuntimeModelRow{}, fmt.Errorf("read row: count %d is not int64", index)
			}
		} else if value.cell.value != nil {
			return RuntimeModelRow{}, fmt.Errorf("read row: count %d is not int64", index)
		}
		key := relationCountKey{field: value.field, relation: value.relation, occurrence: uint32(value.occurrence)}
		if _, duplicate := result.counts[key]; duplicate {
			return RuntimeModelRow{}, fmt.Errorf("read row: duplicate relation count identity %x/%x", value.field, value.relation)
		}
		result.counts[key] = cloneReadCell(value.cell)
	}
	for index, value := range occurrences {
		if value.field == (FieldID{}) || value.occurrence == 0 {
			return RuntimeModelRow{}, fmt.Errorf("read row: occurrence %d has a zero field or occurrence identity", index)
		}
		if value.cell.state != ReadPresent && value.cell.state != ReadNull {
			return RuntimeModelRow{}, fmt.Errorf("read row: occurrence %d has invalid state %d", index, value.cell.state)
		}
		key := runtimeOccurrenceKey{field: value.field, occurrence: uint32(value.occurrence)}
		if _, duplicate := result.occurrences[key]; duplicate {
			return RuntimeModelRow{}, fmt.Errorf("read row: duplicate occurrence identity %x/%d", value.field, value.occurrence)
		}
		result.occurrences[key] = cloneReadCell(value.cell)
	}
	return result, nil
}

// RuntimeTypedReadRow performs the final generated-descriptor model check.
func RuntimeTypedReadRow[M any](descriptor ModelDescriptor[M], runtime RuntimeModelRow) (Row[M], error) {
	model := descriptor.Metadata().ModelID()
	if model == (ModelID{}) || runtime.model != model {
		return Row[M]{}, fmt.Errorf("read row: runtime model does not match descriptor")
	}
	return typedRowFromRuntime[M](runtime), nil
}

// RuntimeToOneReadCell and RuntimeToManyReadCell attach already hydrated
// relation rows while retaining their target model identity.
func RuntimeToOneReadCell(field FieldID, value RuntimeModelRow) RuntimeReadCell {
	return RuntimePresentReadCell(field, cloneRuntimeModelRow(value), cloneRuntimeModelRow)
}

// RuntimeToManyReadCell attaches copies of already hydrated related rows to a
// to-many relation field, retaining their target model identity. It is called
// by the golem runtime; applications do not call it directly.
func RuntimeToManyReadCell(field FieldID, values []RuntimeModelRow) RuntimeReadCell {
	return RuntimePresentReadCell(field, cloneRuntimeModelRows(values), cloneRuntimeModelRows)
}

// RuntimeNullOccurrenceCell records a null relation result for field at a
// GraphQL response occurrence. It is called by the golem runtime; applications
// do not call it directly.
func RuntimeNullOccurrenceCell(field FieldID, occurrence RuntimeOccurrenceID) RuntimeOccurrenceCell {
	return RuntimeOccurrenceCell{field: field, occurrence: occurrence, cell: readCell{state: ReadNull}}
}

// RuntimeToOneOccurrenceCell attaches a copy of one hydrated related row to
// field at a GraphQL response occurrence. It is called by the golem runtime;
// applications do not call it directly.
func RuntimeToOneOccurrenceCell(field FieldID, occurrence RuntimeOccurrenceID, value RuntimeModelRow) RuntimeOccurrenceCell {
	return RuntimeOccurrenceCell{field: field, occurrence: occurrence, cell: readCell{state: ReadPresent, value: cloneRuntimeModelRow(value), clone: func(raw any) any { return cloneRuntimeModelRow(raw.(RuntimeModelRow)) }}}
}

// RuntimeToManyOccurrenceCell attaches copies of hydrated related rows to
// field at a GraphQL response occurrence. It is called by the golem runtime;
// applications do not call it directly.
func RuntimeToManyOccurrenceCell(field FieldID, occurrence RuntimeOccurrenceID, values []RuntimeModelRow) RuntimeOccurrenceCell {
	return RuntimeOccurrenceCell{field: field, occurrence: occurrence, cell: readCell{state: ReadPresent, value: cloneRuntimeModelRows(values), clone: func(raw any) any { return cloneRuntimeModelRows(raw.([]RuntimeModelRow)) }}}
}

func cloneReadCell(cell readCell) readCell {
	if cell.state == ReadPresent && cell.clone != nil {
		cell.value = cell.clone(cell.value)
	}
	return cell
}

func cloneReadCells(cells map[FieldID]readCell) map[FieldID]readCell {
	result := make(map[FieldID]readCell, len(cells))
	for field, cell := range cells {
		result[field] = cloneReadCell(cell)
	}
	return result
}

func cloneReadCounts(counts map[relationCountKey]readCell) map[relationCountKey]readCell {
	result := make(map[relationCountKey]readCell, len(counts))
	for key, cell := range counts {
		result[key] = cloneReadCell(cell)
	}
	return result
}

func cloneOccurrences(values map[runtimeOccurrenceKey]readCell) map[runtimeOccurrenceKey]readCell {
	result := make(map[runtimeOccurrenceKey]readCell, len(values))
	for key, cell := range values {
		result[key] = cloneReadCell(cell)
	}
	return result
}

func cloneRuntimeModelRow(row RuntimeModelRow) RuntimeModelRow {
	return RuntimeModelRow{model: row.model, cells: cloneReadCells(row.cells), counts: cloneReadCounts(row.counts), occurrences: cloneOccurrences(row.occurrences), identity: row.identity, cdcExact: row.cdcExact}
}

func cloneRuntimeModelRows(rows []RuntimeModelRow) []RuntimeModelRow {
	result := make([]RuntimeModelRow, len(rows))
	for index, row := range rows {
		result[index] = cloneRuntimeModelRow(row)
	}
	return result
}

func cloneRow[M any](row Row[M]) Row[M] {
	result := Row[M]{model: row.model, cells: make(map[FieldID]readCell, len(row.cells)), counts: cloneReadCounts(row.counts), occurrences: cloneOccurrences(row.occurrences), identity: row.identity}
	for field, cell := range row.cells {
		result.cells[field] = cloneReadCell(cell)
	}
	return result
}

// Value reads one generated scalar column without exposing a string-keyed row.
func Value[M, V any](row Row[M], field ScalarColumn[M, V]) ReadValue[V] {
	if field == nil {
		return ReadValue[V]{}
	}
	cell, ok := row.cells[field.fieldIdentity()]
	if !ok {
		return ReadValue[V]{}
	}
	if cell.state == ReadNull {
		return ReadValue[V]{state: ReadNull}
	}
	typed, ok := cell.value.(V)
	coerced := false
	if !ok {
		typed, ok = coerceReadValue[V](cell.value)
		if !ok {
			return ReadValue[V]{}
		}
		coerced = true
	}
	result := ReadValue[V]{state: ReadPresent, value: typed}
	if coerced {
		result.clone = cloneCoercedReadValue[V]
	} else if cell.clone != nil {
		result.clone = func(value V) V { return cell.clone(value).(V) }
	}
	return result
}

func cloneCoercedReadValue[V any](value V) V {
	reflected := reflect.ValueOf(value)
	if reflected.IsValid() && reflected.Kind() == reflect.Slice {
		copy := reflect.MakeSlice(reflected.Type(), reflected.Len(), reflected.Len())
		reflect.Copy(copy, reflected)
		return copy.Interface().(V)
	}
	return value
}

func coerceReadValue[V any](raw any) (V, bool) {
	var zero V
	if list, ok := raw.(runtimeScalarList); ok {
		value, err := ParseJSON(list.raw)
		if err != nil {
			return zero, false
		}
		array, ok := value.(JSONArrayValue)
		if !ok {
			return zero, false
		}
		target := reflect.TypeOf((*V)(nil)).Elem()
		if target.Kind() != reflect.Slice {
			return zero, false
		}
		result := reflect.MakeSlice(target, len(array.Values()), len(array.Values()))
		for index, element := range array.Values() {
			converted, valid := coerceJSONScalar(element, target.Elem())
			if !valid {
				return zero, false
			}
			result.Index(index).Set(converted)
		}
		return result.Interface().(V), true
	}
	value := reflect.ValueOf(raw)
	target := reflect.TypeOf((*V)(nil)).Elem()
	if !value.IsValid() || !value.Type().ConvertibleTo(target) {
		return zero, false
	}
	return value.Convert(target).Interface().(V), true
}

func coerceJSONScalar(value JSONValue, target reflect.Type) (reflect.Value, bool) {
	var raw any
	switch typed := value.(type) {
	case JSONStringValue:
		text := typed.Value()
		switch target {
		case reflect.TypeOf(UUID{}):
			value, err := ParseUUID(text)
			if err != nil {
				return reflect.Value{}, false
			}
			raw = value
		case reflect.TypeOf(Date{}):
			value, err := ParseDate(text)
			if err != nil {
				return reflect.Value{}, false
			}
			raw = value
		case reflect.TypeOf(Time{}):
			value, err := ParseTime(text)
			if err != nil {
				return reflect.Value{}, false
			}
			raw = value
		case reflect.TypeOf(time.Time{}):
			value, err := time.Parse(time.RFC3339Nano, text)
			if err != nil || value.Nanosecond()%1_000 != 0 {
				return reflect.Value{}, false
			}
			raw = value.UTC()
		default:
			raw = text
		}
	case JSONBoolValue:
		raw = typed.Value()
	case JSONNumberValue:
		switch target.Kind() {
		case reflect.Float32, reflect.Float64:
			bits := 64
			if target.Kind() == reflect.Float32 {
				bits = 32
			}
			floating, err := strconv.ParseFloat(typed.Canonical(), bits)
			if err != nil {
				return reflect.Value{}, false
			}
			if bits == 32 {
				raw = float32(floating)
			} else {
				raw = floating
			}
		default:
			decimal, err := decimalFromJSONNumber(typed)
			if err != nil {
				return reflect.Value{}, false
			}
			if target == reflect.TypeOf(Decimal{}) {
				raw = decimal
				break
			}
			coefficient, scale := decimal.Coefficient(), decimal.Scale()
			if scale != 0 {
				return reflect.Value{}, false
			}
			raw = coefficient
		}
	default:
		return reflect.Value{}, false
	}
	reflected := reflect.ValueOf(raw)
	if !reflected.IsValid() || !reflected.Type().ConvertibleTo(target) {
		return reflect.Value{}, false
	}
	return reflected.Convert(target), true
}

func decimalFromJSONNumber(value JSONNumberValue) (Decimal, error) {
	negative, digits, exponent, ok := value.Parts()
	if !ok {
		return Decimal{}, fmt.Errorf("invalid JSON number")
	}
	if exponent > 0 {
		if int64(len(digits))+int64(exponent) > 18 {
			return Decimal{}, fmt.Errorf("decimal exceeds portable precision 18")
		}
		digits += string(make([]byte, int(exponent)))
		bytes := []byte(digits)
		for index := len(bytes) - int(exponent); index < len(bytes); index++ {
			bytes[index] = '0'
		}
		digits = string(bytes)
		exponent = 0
	}
	if exponent < -18 {
		return Decimal{}, fmt.Errorf("decimal exceeds portable scale 18")
	}
	if negative {
		digits = "-" + digits
	}
	coefficient, err := strconv.ParseInt(digits, 10, 64)
	if err != nil {
		return Decimal{}, err
	}
	return NewDecimal(coefficient, uint8(-exponent))
}

// One reads a selected to-one relation of row as a typed row. The result is
// unselected when the relation was not selected or the stored row does not
// belong to the relation's target model, null when the relation was read as
// null, and present otherwise. The returned row is a copy.
func One[M, R any](row Row[M], field ToOne[M, R]) ReadValue[Row[R]] {
	cell, ok := row.cells[field.fieldIdentity()]
	if !ok {
		return ReadValue[Row[R]]{}
	}
	if cell.state == ReadNull {
		return ReadValue[Row[R]]{state: ReadNull}
	}
	value, ok := cell.value.(RuntimeModelRow)
	if ok {
		if value.model != field.targetModel || field.targetModel == (ModelID{}) {
			return ReadValue[Row[R]]{}
		}
		typed := typedRowFromRuntime[R](value)
		return ReadValue[Row[R]]{state: ReadPresent, value: typed, clone: cloneRow[R]}
	}
	// Retain compatibility with runtime cells constructed before relation rows
	// acquired their type-erased representation.
	typed, ok := cell.value.(Row[R])
	if !ok || typed.model != field.targetModel || field.targetModel == (ModelID{}) {
		return ReadValue[Row[R]]{}
	}
	return ReadValue[Row[R]]{state: ReadPresent, value: cloneRow(typed), clone: cloneRow[R]}
}

// Many reads a selected to-many relation of row as typed rows. The result is
// unselected when the relation was not selected or a stored row does not
// belong to the relation's target model, null when the relation was read as
// null, and present otherwise. The returned rows are copies.
func Many[M, R any](row Row[M], field ToMany[M, R]) ReadValue[[]Row[R]] {
	cell, ok := row.cells[field.fieldIdentity()]
	if !ok {
		return ReadValue[[]Row[R]]{}
	}
	if cell.state == ReadNull {
		return ReadValue[[]Row[R]]{state: ReadNull}
	}
	value, ok := cell.value.([]RuntimeModelRow)
	var typed []Row[R]
	if ok {
		typed = make([]Row[R], len(value))
		for index, item := range value {
			if item.model != field.targetModel || field.targetModel == (ModelID{}) {
				return ReadValue[[]Row[R]]{}
			}
			typed[index] = typedRowFromRuntime[R](item)
		}
	} else {
		legacy, legacyOK := cell.value.([]Row[R])
		if !legacyOK || field.targetModel == (ModelID{}) {
			return ReadValue[[]Row[R]]{}
		}
		typed = legacy
		for _, item := range typed {
			if item.model != field.targetModel {
				return ReadValue[[]Row[R]]{}
			}
		}
	}
	clone := func(rows []Row[R]) []Row[R] {
		result := make([]Row[R], len(rows))
		for index, item := range rows {
			result[index] = cloneRow(item)
		}
		return result
	}
	return ReadValue[[]Row[R]]{state: ReadPresent, value: clone(typed), clone: clone}
}

// RelationCount reads one explicitly selected, policy-scoped to-many relation
// count. An unselected count remains distinguishable from a selected zero.
func RelationCount[M, R any](row Row[M], field ToMany[M, R]) ReadValue[int64] {
	if field.relationID == (RelationID{}) || field.targetModel == (ModelID{}) {
		return ReadValue[int64]{}
	}
	cell, ok := row.counts[relationCountKey{field: field.fieldID, relation: field.relationID}]
	if !ok {
		return ReadValue[int64]{}
	}
	if cell.state == ReadNull {
		return ReadValue[int64]{state: ReadNull}
	}
	if cell.state != ReadPresent {
		return ReadValue[int64]{}
	}
	value, ok := cell.value.(int64)
	if !ok {
		return ReadValue[int64]{}
	}
	return ReadValue[int64]{state: ReadPresent, value: value}
}

// RuntimeOccurrenceToOne reads the to-one relation result stored at a GraphQL
// response occurrence, with the same states as One. It is part of the runtime
// bridge; applications do not call it directly.
func RuntimeOccurrenceToOne[M, R any](row Row[M], field ToOne[M, R], occurrence RuntimeOccurrenceID) ReadValue[Row[R]] {
	cell, ok := row.occurrences[runtimeOccurrenceKey{field: field.fieldID, occurrence: uint32(occurrence)}]
	if !ok {
		return ReadValue[Row[R]]{}
	}
	if cell.state == ReadNull {
		return ReadValue[Row[R]]{state: ReadNull}
	}
	value, ok := cell.value.(RuntimeModelRow)
	if !ok || value.model != field.targetModel || field.targetModel == (ModelID{}) {
		return ReadValue[Row[R]]{}
	}
	typed := typedRowFromRuntime[R](value)
	return ReadValue[Row[R]]{state: ReadPresent, value: typed, clone: cloneRow[R]}
}

// RuntimeOccurrenceToMany reads the to-many relation result stored at a
// GraphQL response occurrence, with the same states as Many. It is part of the
// runtime bridge; applications do not call it directly.
func RuntimeOccurrenceToMany[M, R any](row Row[M], field ToMany[M, R], occurrence RuntimeOccurrenceID) ReadValue[[]Row[R]] {
	cell, ok := row.occurrences[runtimeOccurrenceKey{field: field.fieldID, occurrence: uint32(occurrence)}]
	if !ok {
		return ReadValue[[]Row[R]]{}
	}
	if cell.state == ReadNull {
		return ReadValue[[]Row[R]]{state: ReadNull}
	}
	values, ok := cell.value.([]RuntimeModelRow)
	if !ok {
		return ReadValue[[]Row[R]]{}
	}
	typed := make([]Row[R], len(values))
	for index, value := range values {
		if value.model != field.targetModel || field.targetModel == (ModelID{}) {
			return ReadValue[[]Row[R]]{}
		}
		typed[index] = typedRowFromRuntime[R](value)
	}
	return ReadValue[[]Row[R]]{state: ReadPresent, value: cloneRows(typed), clone: cloneRows[R]}
}

// RuntimeOccurrenceRelationCount reads the relation count stored at a GraphQL
// response occurrence, with the same states as RelationCount. It is part of
// the runtime bridge; applications do not call it directly.
func RuntimeOccurrenceRelationCount[M, R any](row Row[M], field ToMany[M, R], occurrence RuntimeOccurrenceID) ReadValue[int64] {
	if field.relationID == (RelationID{}) || field.targetModel == (ModelID{}) {
		return ReadValue[int64]{}
	}
	cell, ok := row.counts[relationCountKey{field: field.fieldID, relation: field.relationID, occurrence: uint32(occurrence)}]
	if !ok {
		return ReadValue[int64]{}
	}
	if cell.state == ReadNull {
		return ReadValue[int64]{state: ReadNull}
	}
	value, ok := cell.value.(int64)
	if !ok {
		return ReadValue[int64]{}
	}
	return ReadValue[int64]{state: ReadPresent, value: value}
}

type readSelectionKind uint8

const (
	readSelectionScalar readSelectionKind = iota + 1
	readSelectionRelation
	readSelectionRelationCount
	readSelectionColumnGroup
	readSelectionMCPComputed
)

type readSelectionNode struct {
	columns    []FieldID
	kind       readSelectionKind
	field      FieldID
	relation   RelationID
	target     ModelID
	occurrence RuntimeOccurrenceID
	options    []readOptionNode
}

// Selection is sealed to generated scalar handles and validated generated
// relation selections.
type Selection[M any] interface {
	readSelection(M) readSelectionNode
}

// RelationInclusion is sealed to generated relation selections. Include starts
// from the target model's default visible scalar projection and adds only the
// explicitly named relations.
type RelationInclusion[M any] interface {
	readRelationInclusion(M) readSelectionNode
}

func (field ToOne[M, R]) readRelationInclusion(M) readSelectionNode {
	return readSelectionNode{kind: readSelectionRelation, field: field.fieldID, relation: field.relationID, target: field.targetModel}
}

func (field ToMany[M, R]) readRelationInclusion(M) readSelectionNode {
	return readSelectionNode{kind: readSelectionRelation, field: field.fieldID, relation: field.relationID, target: field.targetModel}
}

// RelationSelection selects one relation of M whose related rows are of model
// R, with options for those rows. It is built by ToOne.Select, ToOne.Include,
// ToOne.Omit, ToMany.Select and ToMany.Args, and is passed to Select or
// Include on the parent read.
type RelationSelection[M, R any] struct {
	node readSelectionNode
	_    func(M) R
}

// RelationCountSelection is a typed projection of one to-many relation count.
// Its child accepts only Where; the regular count request validator rejects all
// ordering, paging, distinct, cursor, and projection options.
type RelationCountSelection[M, R any] struct {
	node readSelectionNode
	_    func(M) R
}

func (selection RelationCountSelection[M, R]) readSelection(M) readSelectionNode {
	return cloneReadSelection(selection.node)
}

func (selection RelationCountSelection[M, R]) readRelationInclusion(M) readSelectionNode {
	return cloneReadSelection(selection.node)
}

// Count selects the number of related rows of this to-many relation that the
// caller's read policy lets it see. Read the result with RelationCount.
// options may contain only Where; any other option fails the read with
// CodeBadUserInput.
func (field ToMany[M, R]) Count(options ...ReadOption[R]) RelationCountSelection[M, R] {
	nodes := make([]readOptionNode, len(options))
	var witness R
	for index, option := range options {
		if option != nil {
			nodes[index] = option.readOption(witness)
		}
	}
	return RelationCountSelection[M, R]{node: readSelectionNode{
		kind: readSelectionRelationCount, field: field.fieldID, relation: field.relationID, target: field.targetModel, options: nodes,
	}}
}

func (selection RelationSelection[M, R]) readSelection(M) readSelectionNode {
	return cloneReadSelection(selection.node)
}

func (selection RelationSelection[M, R]) readRelationInclusion(M) readSelectionNode {
	return cloneReadSelection(selection.node)
}

// Select selects this to-one relation and projects the related row to exactly
// fields. An empty or repeated selection fails the read with CodeBadUserInput.
func (field ToOne[M, R]) Select(fields ...Selection[R]) RelationSelection[M, R] {
	return RelationSelection[M, R]{node: readSelectionNode{
		kind: readSelectionRelation, field: field.fieldID, relation: field.relationID, target: field.targetModel,
		options: []readOptionNode{projectionOption(fields)},
	}}
}

// Include selects this to-one relation with the related model's default
// projection plus the named relations or relation counts. Anything other than
// a relation or relation count fails the read with CodeBadUserInput.
func (field ToOne[M, R]) Include(relations ...RelationInclusion[R]) RelationSelection[M, R] {
	return RelationSelection[M, R]{node: readSelectionNode{
		kind: readSelectionRelation, field: field.fieldID, relation: field.relationID, target: field.targetModel,
		options: []readOptionNode{includeOption(relations)},
	}}
}

// Omit selects this to-one relation with the related model's default
// projection minus fields. An empty or repeated list fails the read with
// CodeBadUserInput.
func (field ToOne[M, R]) Omit(fields ...Column[R]) RelationSelection[M, R] {
	return RelationSelection[M, R]{node: readSelectionNode{
		kind: readSelectionRelation, field: field.fieldID, relation: field.relationID, target: field.targetModel,
		options: []readOptionNode{omitOption(fields)},
	}}
}

// Select selects this to-many relation and projects each related row to
// exactly fields. It is shorthand for Args(Select(fields...)).
func (field ToMany[M, R]) Select(fields ...Selection[R]) RelationSelection[M, R] {
	return field.Args(Select(fields...))
}

// Args selects this to-many relation with read options for the related rows,
// such as Where, OrderBy, Take, Skip, Distinct, Cursor and one projection. The
// options are validated as a findMany on the related model; an invalid
// combination fails the read with CodeBadUserInput.
func (field ToMany[M, R]) Args(options ...ReadOption[R]) RelationSelection[M, R] {
	nodes := make([]readOptionNode, len(options))
	var witness R
	for index, option := range options {
		if option != nil {
			nodes[index] = option.readOption(witness)
		}
	}
	return RelationSelection[M, R]{node: readSelectionNode{
		kind: readSelectionRelation, field: field.fieldID, relation: field.relationID, target: field.targetModel, options: nodes,
	}}
}

func cloneReadSelection(value readSelectionNode) readSelectionNode {
	value.options = cloneReadOptionNodes(value.options)
	return value
}

type readOptionKind uint8

const (
	readOptionWhere readOptionKind = iota + 1
	readOptionOrderBy
	readOptionTake
	readOptionSkip
	readOptionDistinct
	readOptionSelect
	readOptionCursor
	readOptionInclude
	readOptionOmit
	readOptionSeek
)

type readOptionNode struct {
	kind            readOptionKind
	freezePredicate func(ModelID) (FrozenPredicate, error)
	orders          []readOrderNode
	integer         int
	fields          []FieldID
	selection       []readSelectionNode
	selectorModel   ModelID
	selectorKey     KeyID
	selectorValues  []selectorComponent
}

type selectorComponent struct {
	field   FieldID
	operand frozenOperand
}

// UniqueSelectorValue is an opaque generated, typed identity value.
type UniqueSelectorValue[M any] struct {
	model      ModelID
	key        KeyID
	components []selectorComponent
	_          func() M
}

// GeneratedSelectorComponent is used by generated selector Value methods. The
// generated method fixes V to the declared field type; runtime freezing still
// rejects unsupported or malformed values.
func GeneratedSelectorComponent[V any](field FieldID, value V) selectorComponent {
	var operand frozenOperand
	if bytes, ok := any(value).([]byte); ok {
		operand = bytesOperand(bytes)
	} else {
		operand = frozenOperand{kind: FrozenOperandOne, one: scalarValueAny(value)}
	}
	return selectorComponent{field: field, operand: operand}
}

// GeneratedNullableSelectorComponent is GeneratedSelectorComponent for a
// nullable field. A null value is rejected when the selector is frozen. It is
// called by generated code; applications do not call it directly.
func GeneratedNullableSelectorComponent[V any](field FieldID, value Null[V]) selectorComponent {
	if !value.Valid {
		return selectorComponent{field: field, operand: noOperand()}
	}
	return GeneratedSelectorComponent(field, value.Value)
}

// GeneratedUniqueSelectorValue builds the unique selector for key of model
// from copies of components. It is called by generated code; applications do
// not call it directly.
func GeneratedUniqueSelectorValue[M any](model ModelID, key KeyID, components ...selectorComponent) UniqueSelectorValue[M] {
	result := UniqueSelectorValue[M]{model: model, key: key, components: make([]selectorComponent, len(components))}
	for index, component := range components {
		result.components[index] = selectorComponent{field: component.field, operand: cloneFrozenOperand(component.operand)}
	}
	return result
}

// ReadOption is one option of a read on model M, such as Where, OrderBy, Take,
// Skip, Distinct, Cursor, SeekAfter or a Projection. It is sealed. Each option kind may appear
// at most once in one read; a repeat, a nil option or an invalid value fails
// the read with CodeBadUserInput.
type ReadOption[M any] interface {
	readOption(M) readOptionNode
}

// Projection is the projection-only subset of ReadOption accepted by
// single-row mutation results: Select, Include and Omit. Every Projection is
// still a ReadOption, while filters, ordering, pagination,
// cursors, and distinct values cannot satisfy this sealed interface.
type Projection[M any] interface {
	ReadOption[M]
	mutationProjection(M) readOptionNode
}

type readOptionValue[M any] struct {
	node readOptionNode
	_    func() M
}

func (option readOptionValue[M]) readOption(M) readOptionNode { return cloneReadOption(option.node) }

type projectionValue[M any] struct {
	node readOptionNode
	_    func() M
}

func (option projectionValue[M]) readOption(M) readOptionNode {
	return cloneReadOption(option.node)
}

func (option projectionValue[M]) mutationProjection(M) readOptionNode {
	return cloneReadOption(option.node)
}

// RuntimeTextSearchReadOptions combines search predicates and converts an
// optional Select projection to ordinary read options.
func RuntimeTextSearchReadOptions[M any](predicates []Predicate[M], projections ...Projection[M]) ([]ReadOption[M], error) {
	var witness M
	result := make([]ReadOption[M], 0, 2)
	if len(projections) > 1 {
		return nil, fmt.Errorf("full-text search accepts at most one projection")
	}
	if len(projections) == 1 {
		if projections[0] == nil {
			return nil, fmt.Errorf("full-text search projection is nil")
		}
		projection := projections[0].mutationProjection(witness)
		if projection.kind != readOptionSelect {
			return nil, fmt.Errorf("full-text search supports Select projection only")
		}
		result = append(result, readOptionValue[M]{node: projection})
	}
	if len(predicates) != 0 {
		result = append(result, Where(And(predicates...)))
	}
	return result, nil
}

// Where restricts a read to rows that match predicate. The caller's read
// policy still applies. An invalid predicate fails the read with
// CodeBadUserInput.
func Where[M any](predicate Predicate[M]) ReadOption[M] {
	return readOptionValue[M]{node: readOptionNode{kind: readOptionWhere, freezePredicate: predicate.freezeForModel}}
}

// SortDirection is the direction of one OrderBy term.
type SortDirection uint8

const (
	SortAscending SortDirection = iota + 1
	SortDescending
)

type readOrderNode struct {
	field     FieldID
	direction SortDirection
}

// OrderTerm is one sort key of OrderBy, built by a generated field's Asc or
// Desc method.
type OrderTerm[M any] struct {
	node readOrderNode
	_    func() M
}

func orderTerm[M any](field FieldID, direction SortDirection) OrderTerm[M] {
	return OrderTerm[M]{node: readOrderNode{field: field, direction: direction}}
}

// OrderBy sorts the rows by terms, the first term taking priority. An empty
// list or a repeated field fails the read with CodeBadUserInput.
func OrderBy[M any](terms ...OrderTerm[M]) ReadOption[M] {
	orders := make([]readOrderNode, len(terms))
	for index, term := range terms {
		orders[index] = term.node
	}
	return readOptionValue[M]{node: readOptionNode{kind: readOptionOrderBy, orders: orders}}
}

// Take limits the read to value rows. A negative value requires OrderBy;
// without it the read fails with CodeBadUserInput.
func Take[M any](value int) ReadOption[M] {
	return readOptionValue[M]{node: readOptionNode{kind: readOptionTake, integer: value}}
}

// Skip skips the first value rows. A negative value fails the read with
// CodeBadUserInput.
func Skip[M any](value int) ReadOption[M] {
	return readOptionValue[M]{node: readOptionNode{kind: readOptionSkip, integer: value}}
}

// Distinct keeps one row for each distinct combination of the values of
// fields. An empty list or a repeated field fails the read with
// CodeBadUserInput.
func Distinct[M any](fields ...Column[M]) ReadOption[M] {
	identities := make([]FieldID, len(fields))
	for index, field := range fields {
		if field != nil {
			identities[index] = field.fieldIdentity()
		}
	}
	return readOptionValue[M]{node: readOptionNode{kind: readOptionDistinct, fields: identities}}
}

// Cursor positions a findFirst or findMany request at one generated unique
// selector. The active schema binder verifies the selector identity again.
func Cursor[M any](selector UniqueSelectorValue[M]) ReadOption[M] {
	components := make([]selectorComponent, len(selector.components))
	for index, component := range selector.components {
		components[index] = selectorComponent{field: component.field, operand: cloneFrozenOperand(component.operand)}
	}
	return readOptionValue[M]{node: readOptionNode{kind: readOptionCursor, selectorModel: selector.model, selectorKey: selector.key, selectorValues: components}}
}

// Select projects each row to exactly fields: scalar columns, relation
// selections and relation counts. It cannot be combined with Include or Omit.
// Fields it leaves out read as unselected.
func Select[M any](fields ...Selection[M]) Projection[M] {
	return projectionValue[M]{node: projectionOption(fields)}
}

// Include keeps the model's default projection and adds the named relations or
// relation counts. It cannot be combined with Select.
func Include[M any](relations ...RelationInclusion[M]) Projection[M] {
	return projectionValue[M]{node: includeOption(relations)}
}

func includeOption[M any](relations []RelationInclusion[M]) readOptionNode {
	selection := make([]readSelectionNode, len(relations))
	var witness M
	for index, relation := range relations {
		if relation != nil {
			selection[index] = relation.readRelationInclusion(witness)
		}
	}
	return readOptionNode{kind: readOptionInclude, selection: selection}
}

// Omit removes fields from the model's default projection. It cannot be
// combined with Select. An empty or repeated list fails the read with
// CodeBadUserInput.
func Omit[M any](fields ...Column[M]) Projection[M] {
	return projectionValue[M]{node: omitOption(fields)}
}

// RuntimeProjectionReadOption is the narrow bridge used by the mutation
// runtime to reuse the read projection binder and result planner.
func RuntimeProjectionReadOption[M any](projection Projection[M]) ReadOption[M] {
	if projection == nil {
		return nil
	}
	var witness M
	return readOptionValue[M]{node: projection.mutationProjection(witness)}
}

func omitOption[M any](fields []Column[M]) readOptionNode {
	identities := make([]FieldID, len(fields))
	for index, field := range fields {
		if field != nil {
			identities[index] = field.fieldIdentity()
		}
	}
	return readOptionNode{kind: readOptionOmit, fields: identities}
}

func projectionOption[M any](fields []Selection[M]) readOptionNode {
	selection := make([]readSelectionNode, 0, len(fields))
	var witness M
	for _, field := range fields {
		if field == nil {
			selection = append(selection, readSelectionNode{})
			continue
		}
		node := field.readSelection(witness)
		if node.kind == readSelectionColumnGroup {
			for _, column := range node.columns {
				selection = append(selection, readSelectionNode{kind: readSelectionScalar, field: column})
			}
			continue
		}
		selection = append(selection, node)
	}
	return readOptionNode{kind: readOptionSelect, selection: selection}
}

func cloneReadOption(value readOptionNode) readOptionNode {
	value.orders = append([]readOrderNode(nil), value.orders...)
	value.fields = append([]FieldID(nil), value.fields...)
	components := value.selectorValues
	value.selectorValues = make([]selectorComponent, len(components))
	for index, component := range components {
		value.selectorValues[index] = selectorComponent{field: component.field, operand: cloneFrozenOperand(component.operand)}
	}
	selection := value.selection
	value.selection = make([]readSelectionNode, len(selection))
	for index, selection := range selection {
		value.selection[index] = cloneReadSelection(selection)
	}
	return value
}

func cloneReadOptionNodes(values []readOptionNode) []readOptionNode {
	result := make([]readOptionNode, len(values))
	for index, value := range values {
		result[index] = cloneReadOption(value)
	}
	return result
}

// ErrorCode is the stable public category of an Error. An ErrorCode is itself
// an error, so errors.Is(err, CodeNotFound) reports whether err is an *Error
// with that code.
type ErrorCode string

const (
	CodeBadUserInput    ErrorCode = "BAD_USER_INPUT"
	CodeNotFound        ErrorCode = "NOT_FOUND"
	CodeUnauthenticated ErrorCode = "UNAUTHENTICATED"
	CodeForbidden       ErrorCode = "FORBIDDEN"
	CodeConflict        ErrorCode = "CONFLICT"
	CodeLimitExceeded   ErrorCode = "LIMIT_EXCEEDED"

	CodeCommittedResultUnavailable ErrorCode = "COMMITTED_RESULT_UNAVAILABLE"
)

// Error returns the code text, such as "NOT_FOUND".
func (code ErrorCode) Error() string { return string(code) }

// Reason is the stable public explanation an Error may carry beside its Code.
// A Reason is itself an error, so errors.Is(err, ReasonNotGranted) reports
// whether err is an *Error with that reason.
type Reason string

const (
	ReasonValueTooLong          Reason = "VALUE_TOO_LONG"
	ReasonValuePrecision        Reason = "VALUE_PRECISION"
	ReasonValueRange            Reason = "VALUE_RANGE"
	ReasonInvalidValue          Reason = "INVALID_VALUE"
	ReasonContinuationExpired   Reason = "CONTINUATION_EXPIRED"
	ReasonLimitExceeded         Reason = "LIMIT_EXCEEDED"
	ReasonNotGranted            Reason = "NOT_GRANTED"
	ReasonFieldNotReadable      Reason = "FIELD_NOT_READABLE"
	ReasonAuthorizationUnproven Reason = "AUTHORIZATION_UNPROVEN"
	ReasonPolicyInvalid         Reason = "POLICY_INVALID"
	ReasonResultNotReadable     Reason = "RESULT_NOT_READABLE"
)

// Error returns the reason text, such as "NOT_GRANTED".
func (reason Reason) Error() string { return string(reason) }

// Limit names the configured limit that an Error with CodeLimitExceeded
// exceeded, or that made a committed result unavailable. Error.LimitMax holds
// the maximum in force.
type Limit string

const (
	LimitTouchedRows         Limit = "touched_rows"
	LimitFacts               Limit = "facts"
	LimitOutboxBytes         Limit = "outbox_bytes"
	LimitPolicyHistoryBytes  Limit = "policy_history_bytes"
	LimitPolicyHistoryNodes  Limit = "policy_history_nodes"
	LimitTransactionOrdinal  Limit = "transaction_ordinal"
	LimitNestedDepth         Limit = "nested_depth"
	LimitStatementParameters Limit = "statement_parameters"
	LimitStatementSize       Limit = "statement_size"
	LimitScalarSetBytes      Limit = "scalar_set_bytes"
	LimitStatementAliases    Limit = "statement_aliases"
	LimitBatchRows           Limit = "batch_rows"
	LimitTake                Limit = "take"
	LimitFanout              Limit = "fanout"
	LimitSelectedFields      Limit = "selected_fields"
	LimitDepth               Limit = "depth"
	LimitListItems           Limit = "list_items"
	LimitHydratedRows        Limit = "hydrated_rows"
	LimitResultBytes         Limit = "result_bytes"
)

// Error is the transport-neutral public operation error. Cause is retained for
// trusted logs through Unwrap but is never part of Error's public text.
type Error struct {
	Code       ErrorCode
	Reason     Reason
	Operation  string
	Model      ModelID
	Field      FieldID
	InputField string
	Limit      Limit
	LimitMax   int
	Message    string
	Unreadable int
	cause      error
}

// RuntimeReadError is the narrow trusted-runtime constructor for a stable
// public read failure. The wrapped cause remains available to trusted logging
// through errors.Unwrap but is never included in Error().
func RuntimeReadError(code ErrorCode, operation string, model ModelID, field FieldID, message string, cause error) error {
	return RuntimeOperationError(code, operation, model, field, message, cause)
}

// RuntimeOperationError is the transport-neutral trusted-runtime constructor
// shared by reads and mutations. A code other than BAD_USER_INPUT, NOT_FOUND,
// UNAUTHENTICATED, FORBIDDEN, CONFLICT or LIMIT_EXCEEDED is replaced by
// BAD_USER_INPUT. RuntimeReadError is an equivalent spelling.
func RuntimeOperationError(code ErrorCode, operation string, model ModelID, field FieldID, message string, cause error) error {
	if code != CodeBadUserInput && code != CodeNotFound && code != CodeUnauthenticated && code != CodeForbidden && code != CodeConflict && code != CodeLimitExceeded {
		code = CodeBadUserInput
	}
	return &Error{Code: code, Operation: operation, Model: model, Field: field, Message: message, cause: cause}
}

// RuntimeOperationErrorWithReason is RuntimeOperationError with reason set. It
// is called by the golem runtime; applications do not call it directly.
func RuntimeOperationErrorWithReason(code ErrorCode, reason Reason, operation string, model ModelID, field FieldID, message string, cause error) error {
	failure := RuntimeOperationError(code, operation, model, field, message, cause).(*Error)
	failure.Reason = reason
	return failure
}

// InputError returns a BAD_USER_INPUT *Error with reason that refuses the
// caller input named field. Application code uses it to refuse input it
// validated itself, such as in a custom resolver. operation names the
// operation and message is the public text. cause is kept for logs through
// Unwrap and is never shown to the caller. Over GraphQL, field reaches the
// client as extensions.field.
func InputError(reason Reason, operation, field, message string, cause error) error {
	failure := RuntimeOperationErrorWithReason(CodeBadUserInput, reason, operation, ModelID{}, FieldID{}, message, cause).(*Error)
	failure.InputField = field
	return failure
}

// RuntimeCommittedResultError returns a COMMITTED_RESULT_UNAVAILABLE *Error
// for a write that committed but whose result cannot be returned. unreadable
// is recorded in Error.Unreadable, and limit and limitMax name an exceeded
// limit when there is one. It is called by the golem runtime; applications do
// not call it directly.
func RuntimeCommittedResultError(operation string, reason Reason, unreadable int, limit Limit, limitMax int, message string, cause error) error {
	return &Error{Code: CodeCommittedResultUnavailable, Reason: reason, Operation: operation, Limit: limit, LimitMax: limitMax, Unreadable: unreadable, Message: message, cause: cause}
}

// RuntimeLimitError returns a LIMIT_EXCEEDED *Error with ReasonLimitExceeded
// that names limit and its maximum. It is called by the golem runtime;
// applications do not call it directly.
func RuntimeLimitError(operation string, model ModelID, limit Limit, maximum int, message string, cause error) error {
	failure := RuntimeOperationError(CodeLimitExceeded, operation, model, FieldID{}, message, cause).(*Error)
	failure.Reason = ReasonLimitExceeded
	failure.Limit = limit
	failure.LimitMax = maximum
	return failure
}

// Error returns "CODE: message". It never includes the cause. A nil *Error
// returns the empty string.
func (failure *Error) Error() string {
	if failure == nil {
		return ""
	}
	return string(failure.Code) + ": " + failure.Message
}

// Unwrap returns the internal cause, for trusted logs only.
func (failure *Error) Unwrap() error {
	if failure == nil {
		return nil
	}
	return failure.cause
}

// Is reports whether target is the error's ErrorCode or its non-empty Reason,
// which lets errors.Is match codes and reasons.
func (failure *Error) Is(target error) bool {
	if failure == nil {
		return false
	}
	switch typed := target.(type) {
	case ErrorCode:
		return failure.Code == typed
	case Reason:
		return failure.Reason != "" && failure.Reason == typed
	}
	return false
}

// ReadOperation identifies the kind of read a FrozenReadRequest performs.
type ReadOperation uint8

const (
	ReadFindUnique ReadOperation = iota + 1
	ReadFindFirst
	ReadFindMany
	ReadCount
)

// FrozenReadOrder is one validated sort term of a FrozenReadRequest.
type FrozenReadOrder struct {
	field     FieldID
	direction SortDirection
}

// FieldID returns the field the term sorts by.
func (order FrozenReadOrder) FieldID() FieldID { return order.field }

// Direction returns the term's sort direction.
func (order FrozenReadOrder) Direction() SortDirection { return order.direction }

// FrozenReadSelection is one validated entry of a frozen Select or Include: a
// scalar field, a relation with its child findMany request, or a relation
// count with its child count request.
type FrozenReadSelection struct {
	kind       readSelectionKind
	field      FieldID
	relation   RelationID
	target     ModelID
	occurrence RuntimeOccurrenceID
	request    *FrozenReadRequest
}

// ReadProjectionMode records how a FrozenReadRequest projects its rows: the
// default projection, an explicit Select, or Include.
type ReadProjectionMode uint8

const (
	ProjectionDefault ReadProjectionMode = iota + 1
	ProjectionSelect
	ProjectionInclude
)

// FieldID returns the selected field.
func (selection FrozenReadSelection) FieldID() FieldID { return selection.field }

// RelationID returns the selected relation, or the zero identity for a scalar
// field.
func (selection FrozenReadSelection) RelationID() RelationID { return selection.relation }

// TargetModelID returns the related model, or the zero identity for a scalar
// field.
func (selection FrozenReadSelection) TargetModelID() ModelID { return selection.target }

// OccurrenceID returns the GraphQL response occurrence of the selection, or
// zero for the ordinary projection.
func (selection FrozenReadSelection) OccurrenceID() RuntimeOccurrenceID {
	return selection.occurrence
}

// IsRelation reports whether the entry selects a relation's rows.
func (selection FrozenReadSelection) IsRelation() bool {
	return selection.kind == readSelectionRelation
}

// IsRelationCount reports whether the entry selects a relation count.
func (selection FrozenReadSelection) IsRelationCount() bool {
	return selection.kind == readSelectionRelationCount
}

// Request returns a copy of the child request of a relation or relation count,
// and false for a scalar field.
func (selection FrozenReadSelection) Request() (FrozenReadRequest, bool) {
	if selection.request == nil {
		return FrozenReadRequest{}, false
	}
	return selection.request.clone(), true
}

// FrozenReadRequest is a schema-agnostic immutable read request. The runtime
// binder validates every identity against the active fingerprinted schema.
type FrozenReadRequest struct {
	operation  ReadOperation
	model      ModelID
	where      *FrozenPredicate
	orders     []FrozenReadOrder
	take       *int
	skip       *int
	distinct   []FieldID
	selection  []FrozenReadSelection
	projection ReadProjectionMode
	omit       []FieldID
	selector   *FrozenUniqueSelector
	cursor     *FrozenReadCursor
	seek       *FrozenPredicate
	hydration  *frozenIdentityHydration
}

// FrozenUniqueSelector identifies the unique key used by a findUnique or a
// Cursor.
type FrozenUniqueSelector struct {
	model  ModelID
	key    KeyID
	fields []FieldID
}

// ModelID returns the model the key belongs to.
func (selector FrozenUniqueSelector) ModelID() ModelID { return selector.model }

// KeyID returns the unique key's identity.
func (selector FrozenUniqueSelector) KeyID() KeyID { return selector.key }

// Fields returns a copy of the key's fields, in selector order.
func (selector FrozenUniqueSelector) Fields() []FieldID {
	return append([]FieldID(nil), selector.fields...)
}

// FrozenReadCursor is a frozen Cursor: its unique selector and the equality
// predicate on the selector's fields.
type FrozenReadCursor struct {
	selector  FrozenUniqueSelector
	predicate FrozenPredicate
}

// Selector returns a copy of the cursor's unique selector.
func (cursor FrozenReadCursor) Selector() FrozenUniqueSelector {
	value := cursor.selector
	value.fields = value.Fields()
	return value
}

// Predicate returns the equality predicate that locates the cursor row.
func (cursor FrozenReadCursor) Predicate() FrozenPredicate { return cursor.predicate }

// Operation returns the kind of read.
func (request FrozenReadRequest) Operation() ReadOperation { return request.operation }

// ModelID returns the model the read is on.
func (request FrozenReadRequest) ModelID() ModelID { return request.model }

// RuntimeIdentityCorrelation is the generated hydration bridge. The binder
// must validate these fields against the active model's complete primary key;
// RuntimeRowIdentity construction alone does not establish schema authority.
func (request FrozenReadRequest) RuntimeIdentityCorrelation() (FrozenPredicate, []FieldID, bool) {
	if request.hydration == nil {
		return FrozenPredicate{}, nil, false
	}
	return request.hydration.predicate, append([]FieldID(nil), request.hydration.fields...), true
}

// Where returns the request's filter and true, or false when it has none. For
// a findUnique it is the selector's equality predicate.
func (request FrozenReadRequest) Where() (FrozenPredicate, bool) {
	if request.where == nil {
		return FrozenPredicate{}, false
	}
	return *request.where, true
}

// OrderBy returns a copy of the sort terms, in priority order.
func (request FrozenReadRequest) OrderBy() []FrozenReadOrder {
	return append([]FrozenReadOrder(nil), request.orders...)
}

// Take returns the Take value and true, or false when the request has none.
func (request FrozenReadRequest) Take() (int, bool) {
	if request.take == nil {
		return 0, false
	}
	return *request.take, true
}

// Skip returns the Skip value and true, or false when the request has none.
func (request FrozenReadRequest) Skip() (int, bool) {
	if request.skip == nil {
		return 0, false
	}
	return *request.skip, true
}

// Distinct returns a copy of the Distinct fields.
func (request FrozenReadRequest) Distinct() []FieldID {
	return append([]FieldID(nil), request.distinct...)
}

// Selection returns copies of the Select or Include entries.
func (request FrozenReadRequest) Selection() []FrozenReadSelection {
	result := make([]FrozenReadSelection, len(request.selection))
	for index, value := range request.selection {
		result[index] = value.clone()
	}
	return result
}

// ProjectionMode returns how the request projects its rows.
func (request FrozenReadRequest) ProjectionMode() ReadProjectionMode { return request.projection }

// Omitted returns a copy of the Omit fields.
func (request FrozenReadRequest) Omitted() []FieldID { return append([]FieldID(nil), request.omit...) }

// Cursor returns a copy of the request's cursor and true, or false when it has
// none.
func (request FrozenReadRequest) Cursor() (FrozenReadCursor, bool) {
	if request.cursor == nil {
		return FrozenReadCursor{}, false
	}
	value := *request.cursor
	value.selector.fields = value.selector.Fields()
	return value, true
}

// Seek returns a copy of the request's seek boundary predicate and true, or
// false when it has none.
func (request FrozenReadRequest) Seek() (FrozenPredicate, bool) {
	if request.seek == nil {
		return FrozenPredicate{}, false
	}
	return cloneFrozenPredicate(*request.seek), true
}

// Selector returns a copy of a findUnique's unique selector and true, or false
// for other reads.
func (request FrozenReadRequest) Selector() (FrozenUniqueSelector, bool) {
	if request.selector == nil {
		return FrozenUniqueSelector{}, false
	}
	value := *request.selector
	value.fields = value.Fields()
	return value, true
}

func (request FrozenReadRequest) clone() FrozenReadRequest {
	result := request
	if request.hydration != nil {
		result.hydration = &frozenIdentityHydration{predicate: request.hydration.predicate, fields: append([]FieldID(nil), request.hydration.fields...)}
	}
	result.orders = request.OrderBy()
	if request.seek != nil {
		value := cloneFrozenPredicate(*request.seek)
		result.seek = &value
	}
	result.distinct = request.Distinct()
	result.selection = request.Selection()
	result.omit = request.Omitted()
	if request.take != nil {
		value := *request.take
		result.take = &value
	}
	if request.skip != nil {
		value := *request.skip
		result.skip = &value
	}
	if request.where != nil {
		value := *request.where
		result.where = &value
	}
	if request.selector != nil {
		value := *request.selector
		value.fields = value.Fields()
		result.selector = &value
	}
	if request.cursor != nil {
		value := *request.cursor
		value.selector.fields = value.selector.Fields()
		result.cursor = &value
	}
	return result
}

func (selection FrozenReadSelection) clone() FrozenReadSelection {
	if selection.request != nil {
		request := selection.request.clone()
		selection.request = &request
	}
	return selection
}

// FreezeFindMany validates options as a findMany on the descriptor's model and
// returns the immutable request. It checks the request's shape only; the
// runtime binder later validates its identities against the active schema.
// Invalid options fail with a CodeBadUserInput *Error. Applications read
// through the generated client rather than calling it.
func FreezeFindMany[M any](descriptor ModelDescriptor[M], options ...ReadOption[M]) (FrozenReadRequest, error) {
	return freezeReadRequest(ReadFindMany, descriptor, options)
}

// FreezeFindUnique validates a findUnique that locates one row by selector,
// with options limited to a projection, and returns the immutable request. A
// selector of another model, an incomplete selector or any other option fails
// with a CodeBadUserInput *Error. Applications read through the generated
// client rather than calling it.
func FreezeFindUnique[M any](descriptor ModelDescriptor[M], selector UniqueSelectorValue[M], options ...ReadOption[M]) (FrozenReadRequest, error) {
	model := descriptor.Metadata().ModelID()
	metadata, predicate, err := freezeUniqueSelector[M](ReadFindUnique, model, selector.model, selector.key, selector.components)
	if err != nil {
		return FrozenReadRequest{}, err
	}
	where := Where(predicate)
	allOptions := make([]ReadOption[M], 0, len(options)+1)
	allOptions = append(allOptions, where)
	allOptions = append(allOptions, options...)
	request, err := freezeReadRequest(ReadFindUnique, descriptor, allOptions)
	if err != nil {
		return FrozenReadRequest{}, err
	}
	request.selector = &metadata
	return request, nil
}

func freezeUniqueSelector[M any](operation ReadOperation, model, selectorModel ModelID, key KeyID, components []selectorComponent) (FrozenUniqueSelector, Predicate[M], error) {
	if model == (ModelID{}) || selectorModel != model || key == (KeyID{}) || len(components) == 0 {
		return FrozenUniqueSelector{}, Predicate[M]{}, invalidRead(operation, model, FieldID{}, "unique selector is incomplete or belongs to another model")
	}
	seen := make(map[FieldID]bool, len(components))
	nodes := make([]*predicateNode, len(components))
	fields := make([]FieldID, len(components))
	for index, component := range components {
		if component.field == (FieldID{}) || seen[component.field] {
			return FrozenUniqueSelector{}, Predicate[M]{}, invalidRead(operation, model, component.field, "unique selector has a zero or duplicate field")
		}
		if err := validateFrozenOperand(component.operand); err != nil || component.operand.kind != FrozenOperandOne {
			return FrozenUniqueSelector{}, Predicate[M]{}, invalidReadCause(operation, model, component.field, "unique selector value is invalid", err)
		}
		seen[component.field], fields[index] = true, component.field
		nodes[index] = &predicateNode{kind: FrozenConditionScalar, field: component.field, operator: frozenOperatorEq, mode: FrozenComparisonSensitive, operand: cloneFrozenOperand(component.operand)}
	}
	root := nodes[0]
	if len(nodes) > 1 {
		root = &predicateNode{kind: FrozenConditionLogical, operator: FrozenOperatorAnd, operand: noOperand(), children: nodes}
	}
	return FrozenUniqueSelector{model: model, key: key, fields: fields}, Predicate[M]{node: root}, nil
}

// FreezeFindFirst validates options as a findFirst on the descriptor's model
// and returns the immutable request. Invalid options fail with a
// CodeBadUserInput *Error. Applications read through the generated client
// rather than calling it.
func FreezeFindFirst[M any](descriptor ModelDescriptor[M], options ...ReadOption[M]) (FrozenReadRequest, error) {
	return freezeReadRequest(ReadFindFirst, descriptor, options)
}

// FreezeCount validates options as a count on the descriptor's model and
// returns the immutable request. Only Where is accepted; any other option
// fails with a CodeBadUserInput *Error. Applications read through the
// generated client rather than calling it.
func FreezeCount[M any](descriptor ModelDescriptor[M], options ...ReadOption[M]) (FrozenReadRequest, error) {
	return freezeReadRequest(ReadCount, descriptor, options)
}

func freezeReadRequest[M any](operation ReadOperation, descriptor ModelDescriptor[M], options []ReadOption[M]) (FrozenReadRequest, error) {
	model := descriptor.Metadata().ModelID()
	if model == (ModelID{}) {
		return FrozenReadRequest{}, invalidRead(operation, model, FieldID{}, "model descriptor has a zero identity")
	}
	nodes := make([]readOptionNode, len(options))
	var witness M
	for index, option := range options {
		if option == nil {
			return FrozenReadRequest{}, invalidRead(operation, model, FieldID{}, fmt.Sprintf("option %d is nil", index))
		}
		nodes[index] = option.readOption(witness)
	}
	return freezeReadNodes(operation, model, nodes, 0)
}

func freezeReadNodes(operation ReadOperation, model ModelID, nodes []readOptionNode, depth int) (FrozenReadRequest, error) {
	if depth > 64 {
		return FrozenReadRequest{}, invalidRead(operation, model, FieldID{}, "relation selection exceeds the structural depth limit")
	}
	result := FrozenReadRequest{operation: operation, model: model, projection: ProjectionDefault}
	seen := make(map[readOptionKind]bool)
	for index, node := range nodes {
		if node.kind < readOptionWhere || node.kind > readOptionSeek {
			return FrozenReadRequest{}, invalidRead(operation, model, FieldID{}, fmt.Sprintf("option %d has an invalid kind", index))
		}
		if seen[node.kind] {
			return FrozenReadRequest{}, invalidRead(operation, model, FieldID{}, fmt.Sprintf("option kind %d appears more than once", node.kind))
		}
		seen[node.kind] = true
		switch node.kind {
		case readOptionSeek:
			if node.freezePredicate == nil {
				return FrozenReadRequest{}, invalidRead(operation, model, FieldID{}, "seek boundary is absent")
			}
			boundary, err := node.freezePredicate(model)
			if err != nil {
				return FrozenReadRequest{}, invalidReadCause(operation, model, FieldID{}, "seek boundary is invalid", err)
			}
			if boundary.rootModel != model {
				return FrozenReadRequest{}, invalidRead(operation, model, FieldID{}, "seek boundary model does not match request model")
			}
			if err := validateFrozenSeek(boundary); err != nil {
				return FrozenReadRequest{}, invalidReadCause(operation, model, FieldID{}, "seek boundary is invalid", err)
			}
			result.seek = &boundary
		case readOptionWhere:
			if node.freezePredicate == nil {
				return FrozenReadRequest{}, invalidRead(operation, model, FieldID{}, "where has no predicate")
			}
			predicate, err := node.freezePredicate(model)
			if err != nil {
				return FrozenReadRequest{}, invalidReadCause(operation, model, FieldID{}, "where predicate is invalid", err)
			}
			result.where = &predicate
		case readOptionOrderBy:
			if len(node.orders) == 0 {
				return FrozenReadRequest{}, invalidRead(operation, model, FieldID{}, "orderBy is empty")
			}
			ordered := make(map[FieldID]bool, len(node.orders))
			for _, order := range node.orders {
				if order.field == (FieldID{}) || (order.direction != SortAscending && order.direction != SortDescending) || ordered[order.field] {
					return FrozenReadRequest{}, invalidRead(operation, model, order.field, "orderBy contains a zero, duplicate, or invalid term")
				}
				ordered[order.field] = true
				result.orders = append(result.orders, FrozenReadOrder{field: order.field, direction: order.direction})
			}
		case readOptionTake:
			value := node.integer
			result.take = &value
		case readOptionSkip:
			if node.integer < 0 {
				return FrozenReadRequest{}, invalidRead(operation, model, FieldID{}, "skip must be non-negative")
			}
			value := node.integer
			result.skip = &value
		case readOptionDistinct:
			if len(node.fields) == 0 {
				return FrozenReadRequest{}, invalidRead(operation, model, FieldID{}, "distinct is empty")
			}
			fields := make(map[FieldID]bool, len(node.fields))
			for _, field := range node.fields {
				if field == (FieldID{}) || fields[field] {
					return FrozenReadRequest{}, invalidRead(operation, model, field, "distinct contains a zero or duplicate field")
				}
				fields[field] = true
				result.distinct = append(result.distinct, field)
			}
		case readOptionSelect:
			selection, err := freezeReadSelection(operation, model, node.selection, depth)
			if err != nil {
				return FrozenReadRequest{}, err
			}
			result.selection = selection
			result.projection = ProjectionSelect
		case readOptionCursor:
			metadata, predicate, err := freezeUniqueSelector[struct{}](operation, model, node.selectorModel, node.selectorKey, node.selectorValues)
			if err != nil {
				return FrozenReadRequest{}, err
			}
			frozen, err := predicate.freezeForModel(model)
			if err != nil {
				return FrozenReadRequest{}, invalidReadCause(operation, model, FieldID{}, "cursor selector is invalid", err)
			}
			result.cursor = &FrozenReadCursor{selector: metadata, predicate: frozen}
		case readOptionInclude:
			selection, err := freezeReadSelection(operation, model, node.selection, depth)
			if err != nil {
				return FrozenReadRequest{}, err
			}
			for _, item := range selection {
				if !item.IsRelation() && !item.IsRelationCount() {
					return FrozenReadRequest{}, invalidRead(operation, model, item.FieldID(), "include accepts relations and relation counts only")
				}
			}
			result.selection = selection
			result.projection = ProjectionInclude
		case readOptionOmit:
			if len(node.fields) == 0 {
				return FrozenReadRequest{}, invalidRead(operation, model, FieldID{}, "omit is empty")
			}
			fields := make(map[FieldID]bool, len(node.fields))
			for _, field := range node.fields {
				if field == (FieldID{}) || fields[field] {
					return FrozenReadRequest{}, invalidRead(operation, model, field, "omit contains a zero or duplicate field")
				}
				fields[field] = true
				result.omit = append(result.omit, field)
			}
		}
	}
	if seen[readOptionSelect] && seen[readOptionInclude] {
		return FrozenReadRequest{}, invalidRead(operation, model, FieldID{}, "select and include cannot be combined")
	}
	if result.projection == ProjectionSelect && len(result.omit) != 0 {
		return FrozenReadRequest{}, invalidRead(operation, model, FieldID{}, "select and omit cannot be combined")
	}
	if result.take != nil && *result.take < 0 && len(result.orders) == 0 {
		return FrozenReadRequest{}, invalidRead(operation, model, FieldID{}, "negative take requires orderBy")
	}
	if operation == ReadCount {
		if len(result.orders) != 0 || result.take != nil || result.skip != nil || len(result.distinct) != 0 || len(result.selection) != 0 || len(result.omit) != 0 || result.cursor != nil {
			return FrozenReadRequest{}, invalidRead(operation, model, FieldID{}, "count accepts only where")
		}
	}
	if result.seek != nil && (operation != ReadFindMany && operation != ReadFindFirst || result.cursor != nil || result.skip != nil || len(result.distinct) != 0 || result.take != nil && *result.take < 0) {
		return FrozenReadRequest{}, invalidRead(operation, model, FieldID{}, "seek requires findFirst/findMany without cursor, skip, distinct or negative take")
	}
	if operation == ReadFindUnique && (len(result.orders) != 0 || result.take != nil || result.skip != nil || len(result.distinct) != 0 || result.cursor != nil) {
		return FrozenReadRequest{}, invalidRead(operation, model, FieldID{}, "findUnique accepts only its selector and projection")
	}
	return result, nil
}

func freezeReadSelection(operation ReadOperation, model ModelID, nodes []readSelectionNode, depth int) ([]FrozenReadSelection, error) {
	if len(nodes) == 0 {
		return nil, invalidRead(operation, model, FieldID{}, "select is empty")
	}
	type selectionIdentity struct {
		field      FieldID
		kind       readSelectionKind
		occurrence RuntimeOccurrenceID
	}
	seen := make(map[selectionIdentity]bool, len(nodes))
	result := make([]FrozenReadSelection, 0, len(nodes))
	for _, node := range nodes {
		if node.kind == readSelectionMCPComputed {
			return nil, invalidRead(operation, model, node.field, "computed selections are only supported by MCPSelect")
		}
		identity := selectionIdentity{field: node.field, kind: node.kind, occurrence: node.occurrence}
		if node.field == (FieldID{}) || seen[identity] {
			return nil, invalidRead(operation, model, node.field, "select contains a zero or duplicate field")
		}
		seen[identity] = true
		selection := FrozenReadSelection{kind: node.kind, field: node.field, occurrence: node.occurrence}
		switch node.kind {
		case readSelectionScalar:
			if node.relation != (RelationID{}) || node.target != (ModelID{}) || len(node.options) != 0 {
				return nil, invalidRead(operation, model, node.field, "scalar selection carries relation data")
			}
		case readSelectionRelation:
			if node.relation == (RelationID{}) || node.target == (ModelID{}) {
				return nil, invalidRead(operation, model, node.field, "relation selection has incomplete generated identity")
			}
			child, err := freezeReadNodes(ReadFindMany, node.target, node.options, depth+1)
			if err != nil {
				return nil, err
			}
			selection.relation, selection.target, selection.request = node.relation, node.target, &child
		case readSelectionRelationCount:
			if node.relation == (RelationID{}) || node.target == (ModelID{}) {
				return nil, invalidRead(operation, model, node.field, "relation-count selection has incomplete generated identity")
			}
			child, err := freezeReadNodes(ReadCount, node.target, node.options, depth+1)
			if err != nil {
				return nil, err
			}
			selection.relation, selection.target, selection.request = node.relation, node.target, &child
		default:
			return nil, invalidRead(operation, model, node.field, "selection has an invalid kind")
		}
		result = append(result, selection)
	}
	return result, nil
}

func invalidRead(operation ReadOperation, model ModelID, field FieldID, message string) error {
	return &Error{Code: CodeBadUserInput, Operation: readOperationName(operation), Model: model, Field: field, Message: message}
}

func invalidReadCause(operation ReadOperation, model ModelID, field FieldID, message string, cause error) error {
	failure := invalidRead(operation, model, field, message).(*Error)
	failure.cause = cause
	return failure
}

func readOperationName(operation ReadOperation) string {
	switch operation {
	case ReadFindUnique:
		return "findUnique"
	case ReadFindFirst:
		return "findFirst"
	case ReadFindMany:
		return "findMany"
	case ReadCount:
		return "count"
	default:
		return "read"
	}
}

func typedRowFromRuntime[M any](runtime RuntimeModelRow) Row[M] {
	return Row[M]{model: runtime.model, cells: cloneReadCells(runtime.cells), counts: cloneReadCounts(runtime.counts), occurrences: cloneOccurrences(runtime.occurrences), identity: runtime.identity}
}
