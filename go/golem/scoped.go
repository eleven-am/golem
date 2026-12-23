package golem

import (
	"crypto/sha256"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"sync/atomic"
	"time"
)

// Scope is one schema-owned model occurrence in a scoped read. Its query
// identity, occurrence number, and join path are intentionally opaque.
type Scope[M any] struct {
	queryID    uint64
	occurrence uint32
	model      ModelID
	joins      []FrozenScopedJoin
	next       *atomic.Uint32
	_          func() M
}

var nextScopedQueryIdentity atomic.Uint64

// GeneratedScope is emitted only for models whose contract enables scoped
// reads. Application code cannot supply a model identity through the generated
// surface.
func GeneratedScope[M any](model ModelID) Scope[M] {
	identity := nextScopedQueryIdentity.Add(1)
	if identity == 0 || model == (ModelID{}) {
		return Scope[M]{}
	}
	return Scope[M]{queryID: identity, model: model, next: &atomic.Uint32{}}
}

type scopedRelationIdentity struct {
	field       FieldID
	relation    RelationID
	target      ModelID
	cardinality ScopedRelationCardinality
}

// Relation is sealed to generated readable relation handles.
type Relation[M, R any] interface {
	scopedRelation(M, R) scopedRelationIdentity
}

// ScopedRelationCardinality records whether a scoped join follows a to-one
// relation (ScopedRelationToOne) or a to-many relation (ScopedRelationToMany).
type ScopedRelationCardinality uint8

const (
	ScopedRelationToOne ScopedRelationCardinality = iota + 1
	ScopedRelationToMany
)

func (field ToOne[M, R]) scopedRelation(M, R) scopedRelationIdentity {
	return scopedRelationIdentity{field: field.fieldID, relation: field.relationID, target: field.targetModel, cardinality: ScopedRelationToOne}
}
func (field ToMany[M, R]) scopedRelation(M, R) scopedRelationIdentity {
	return scopedRelationIdentity{field: field.fieldID, relation: field.relationID, target: field.targetModel, cardinality: ScopedRelationToMany}
}

// ScopedJoinKind is the join kind of a scoped join: ScopedInnerJoin or
// ScopedLeftJoin.
type ScopedJoinKind uint8

const (
	ScopedInnerJoin ScopedJoinKind = iota + 1
	ScopedLeftJoin
)

// InnerJoin returns a new occurrence of relation's target model, inner-joined
// to from, so rows of from without a matching visible related row are left out.
// Each call creates a distinct occurrence. Add the result to the query with
// ScopedQuery.Join. If from or relation is invalid, InnerJoin returns a zero
// Scope, and a query that uses it fails when it runs.
func InnerJoin[M, R any](from Scope[M], relation Relation[M, R]) Scope[R] {
	return deriveScope(from, relation, ScopedInnerJoin)
}

// LeftJoin returns a new occurrence of relation's target model, left-joined to
// from, so rows of from are kept and the target's fields are null when no
// visible related row matches. Each call creates a distinct occurrence. Add the
// result to the query with ScopedQuery.Join. If from or relation is invalid,
// LeftJoin returns a zero Scope, and a query that uses it fails when it runs.
func LeftJoin[M, R any](from Scope[M], relation Relation[M, R]) Scope[R] {
	return deriveScope(from, relation, ScopedLeftJoin)
}
func deriveScope[M, R any](from Scope[M], relation Relation[M, R], kind ScopedJoinKind) Scope[R] {
	if from.queryID == 0 || from.model == (ModelID{}) || relation == nil {
		return Scope[R]{}
	}
	identity := relation.scopedRelation(*new(M), *new(R))
	if identity.field == (FieldID{}) || identity.relation == (RelationID{}) || identity.target == (ModelID{}) {
		return Scope[R]{}
	}
	if from.next == nil {
		return Scope[R]{}
	}
	occurrence := from.next.Add(1)
	if occurrence == 0 {
		return Scope[R]{}
	}
	join := FrozenScopedJoin{Occurrence: occurrence, ParentOccurrence: from.occurrence, ParentModel: from.model, Model: identity.target, Field: identity.field, Relation: identity.relation, Kind: kind, Cardinality: identity.cardinality}
	joins := append(append([]FrozenScopedJoin(nil), from.joins...), join)
	return Scope[R]{queryID: from.queryID, occurrence: occurrence, model: identity.target, joins: joins, next: from.next}
}

// ScopedExpressionKind identifies what a scoped expression computes: a field
// value, a row count, a field count, or a sum, average, minimum or maximum.
type ScopedExpressionKind uint8

const (
	ScopedExpressionField ScopedExpressionKind = iota + 1
	ScopedExpressionCountAll
	ScopedExpressionCountField
	ScopedExpressionSum
	ScopedExpressionAverage
	ScopedExpressionMinimum
	ScopedExpressionMaximum
)

type scopedExpression struct {
	queryID    uint64
	occurrence uint32
	model      ModelID
	field      FieldID
	kind       ScopedExpressionKind
}

func (value scopedExpression) key() string {
	return fmt.Sprintf("%d:%x:%x:%d", value.occurrence, value.model, value.field, value.kind)
}

// ScopedSelection is a scoped field or ScopedMeasure that ScopedQuery.Select
// can return. It is sealed to those types.
type ScopedSelection interface{ scopedSelection() scopedExpression }

// ScopedDimension is a scoped field that ScopedQuery.GroupBy can group by. It
// is sealed to the scoped field types.
type ScopedDimension interface{ scopedDimension() scopedExpression }

// ScopedJoin is sealed to Scope values returned by GeneratedScope,
// InnerJoin, and LeftJoin.
type ScopedJoin interface {
	runtimeScopedIdentity() (uint64, []FrozenScopedJoin)
}

// ScopedResult is a selection whose value has Go type V. ScopedValue uses it to
// read a typed cell from a ScopedRow.
type ScopedResult[V any] interface {
	ScopedSelection
	scopedResult(V) scopedExpression
}

type scopedField[V any] struct {
	expression scopedExpression
	_          func() V
}

func (field scopedField[V]) scopedSelection() scopedExpression { return field.expression }
func (field scopedField[V]) scopedDimension() scopedExpression { return field.expression }
func (field scopedField[V]) scopedResult(V) scopedExpression   { return field.expression }
func (field scopedField[V]) Asc() ScopedOrder                  { return ScopedOrder{expression: field.expression} }
func (field scopedField[V]) Desc() ScopedOrder {
	return ScopedOrder{expression: field.expression, descending: true}
}
func (field scopedField[V]) Count() ScopedMeasure[int64] {
	return scopedMeasure[int64](field.expression, ScopedExpressionCountField)
}

// ScopedEqualField is a field of one scoped occurrence that supports equality
// and set comparisons. Every scoped field can also be selected, grouped by,
// ordered with Asc or Desc, and counted with Count.
type ScopedEqualField[V EqualValue] struct{ scopedField[V] }

// ScopedOrderedField is a ScopedEqualField whose values are ordered. It adds
// LT, LTE, GT and GTE comparisons and the Min and Max measures.
type ScopedOrderedField[V OrderedValue] struct{ ScopedEqualField[V] }

// ScopedTextField is a ScopedOrderedField over text. It adds the Contains,
// StartsWith and EndsWith comparisons.
type ScopedTextField[V ~string] struct{ ScopedOrderedField[V] }

// ScopedIntegerField is a ScopedOrderedField over integers. It adds Sum,
// measured as an ExactInteger, and Avg, measured as a float64.
type ScopedIntegerField[V ~int16 | ~int32 | ~int64] struct{ ScopedOrderedField[V] }

// ScopedFloatField is a ScopedOrderedField over floating-point values. It adds
// Sum and Avg, both measured as float64.
type ScopedFloatField[V ~float32 | ~float64] struct{ ScopedOrderedField[V] }

// ScopedDecimalField is a ScopedOrderedField over Decimal values. It adds Sum
// and Avg, both measured as ExactDecimal.
type ScopedDecimalField struct{ ScopedOrderedField[Decimal] }

// ScopedNullableEqualField is a ScopedEqualField for a nullable column. It adds
// IsNull and IsNotNull.
type ScopedNullableEqualField[V EqualValue] struct{ ScopedEqualField[V] }

// ScopedNullableOrderedField is a ScopedOrderedField for a nullable column. It
// adds IsNull and IsNotNull.
type ScopedNullableOrderedField[V OrderedValue] struct{ ScopedOrderedField[V] }

// ScopedNullableTextField is a ScopedTextField for a nullable column. It adds
// IsNull and IsNotNull.
type ScopedNullableTextField[V ~string] struct{ ScopedTextField[V] }

// ScopedNullableIntegerField is a ScopedIntegerField for a nullable column. It
// adds IsNull and IsNotNull.
type ScopedNullableIntegerField[V ~int16 | ~int32 | ~int64] struct{ ScopedIntegerField[V] }

// ScopedNullableFloatField is a ScopedFloatField for a nullable column. It adds
// IsNull and IsNotNull.
type ScopedNullableFloatField[V ~float32 | ~float64] struct{ ScopedFloatField[V] }

// ScopedNullableDecimalField is a ScopedDecimalField for a nullable column. It
// adds IsNull and IsNotNull.
type ScopedNullableDecimalField struct{ ScopedDecimalField }

func scopedFieldAt[M, V any](scope Scope[M], field ScalarColumn[M, V]) scopedField[V] {
	if scope.queryID == 0 || scope.model == (ModelID{}) || field == nil {
		return scopedField[V]{}
	}
	return scopedField[V]{expression: scopedExpression{queryID: scope.queryID, occurrence: scope.occurrence, model: scope.model, field: field.fieldIdentity(), kind: ScopedExpressionField}}
}

// GeneratedScopedEqualField returns field as a ScopedEqualField of scope's
// occurrence. It is called by generated code; applications do not call it
// directly.
func GeneratedScopedEqualField[M any, V EqualValue](scope Scope[M], field ScalarColumn[M, V]) ScopedEqualField[V] {
	return ScopedEqualField[V]{scopedField: scopedFieldAt(scope, field)}
}

// GeneratedScopedOrderedField returns field as a ScopedOrderedField of scope's
// occurrence. It is called by generated code; applications do not call it
// directly.
func GeneratedScopedOrderedField[M any, V OrderedValue](scope Scope[M], field ScalarColumn[M, V]) ScopedOrderedField[V] {
	return ScopedOrderedField[V]{ScopedEqualField: GeneratedScopedEqualField(scope, field)}
}

// GeneratedScopedTextField returns field as a ScopedTextField of scope's
// occurrence. It is called by generated code; applications do not call it
// directly.
func GeneratedScopedTextField[M any, V ~string](scope Scope[M], field ScalarColumn[M, V]) ScopedTextField[V] {
	return ScopedTextField[V]{ScopedOrderedField: GeneratedScopedOrderedField(scope, field)}
}

// GeneratedScopedIntegerField returns field as a ScopedIntegerField of scope's
// occurrence. It is called by generated code; applications do not call it
// directly.
func GeneratedScopedIntegerField[M any, V ~int16 | ~int32 | ~int64](scope Scope[M], field ScalarColumn[M, V]) ScopedIntegerField[V] {
	return ScopedIntegerField[V]{ScopedOrderedField: GeneratedScopedOrderedField(scope, field)}
}

// GeneratedScopedFloatField returns field as a ScopedFloatField of scope's
// occurrence. It is called by generated code; applications do not call it
// directly.
func GeneratedScopedFloatField[M any, V ~float32 | ~float64](scope Scope[M], field ScalarColumn[M, V]) ScopedFloatField[V] {
	return ScopedFloatField[V]{ScopedOrderedField: GeneratedScopedOrderedField(scope, field)}
}

// GeneratedScopedDecimalField returns field as a ScopedDecimalField of scope's
// occurrence. It is called by generated code; applications do not call it
// directly.
func GeneratedScopedDecimalField[M any](scope Scope[M], field ScalarColumn[M, Decimal]) ScopedDecimalField {
	return ScopedDecimalField{ScopedOrderedField: GeneratedScopedOrderedField(scope, field)}
}

// GeneratedScopedNullableEqualField returns field as a ScopedNullableEqualField
// of scope's occurrence. It is called by generated code; applications do not
// call it directly.
func GeneratedScopedNullableEqualField[M any, V EqualValue](scope Scope[M], field ScalarColumn[M, V]) ScopedNullableEqualField[V] {
	return ScopedNullableEqualField[V]{ScopedEqualField: GeneratedScopedEqualField(scope, field)}
}

// GeneratedScopedNullableOrderedField returns field as a
// ScopedNullableOrderedField of scope's occurrence. It is called by generated
// code; applications do not call it directly.
func GeneratedScopedNullableOrderedField[M any, V OrderedValue](scope Scope[M], field ScalarColumn[M, V]) ScopedNullableOrderedField[V] {
	return ScopedNullableOrderedField[V]{ScopedOrderedField: GeneratedScopedOrderedField(scope, field)}
}

// GeneratedScopedNullableTextField returns field as a ScopedNullableTextField
// of scope's occurrence. It is called by generated code; applications do not
// call it directly.
func GeneratedScopedNullableTextField[M any, V ~string](scope Scope[M], field ScalarColumn[M, V]) ScopedNullableTextField[V] {
	return ScopedNullableTextField[V]{ScopedTextField: GeneratedScopedTextField(scope, field)}
}

// GeneratedScopedNullableIntegerField returns field as a
// ScopedNullableIntegerField of scope's occurrence. It is called by generated
// code; applications do not call it directly.
func GeneratedScopedNullableIntegerField[M any, V ~int16 | ~int32 | ~int64](scope Scope[M], field ScalarColumn[M, V]) ScopedNullableIntegerField[V] {
	return ScopedNullableIntegerField[V]{ScopedIntegerField: GeneratedScopedIntegerField(scope, field)}
}

// GeneratedScopedNullableFloatField returns field as a ScopedNullableFloatField
// of scope's occurrence. It is called by generated code; applications do not
// call it directly.
func GeneratedScopedNullableFloatField[M any, V ~float32 | ~float64](scope Scope[M], field ScalarColumn[M, V]) ScopedNullableFloatField[V] {
	return ScopedNullableFloatField[V]{ScopedFloatField: GeneratedScopedFloatField(scope, field)}
}

// GeneratedScopedNullableDecimalField returns field as a
// ScopedNullableDecimalField of scope's occurrence. It is called by generated
// code; applications do not call it directly.
func GeneratedScopedNullableDecimalField[M any](scope Scope[M], field ScalarColumn[M, Decimal]) ScopedNullableDecimalField {
	return ScopedNullableDecimalField{ScopedDecimalField: GeneratedScopedDecimalField(scope, field)}
}

// ScopedPredicateOperator identifies the comparison or logical operator of a
// scoped predicate node.
type ScopedPredicateOperator uint8

const (
	ScopedPredicateEqual ScopedPredicateOperator = iota + 1
	ScopedPredicateNotEqual
	ScopedPredicateIn
	ScopedPredicateNotIn
	ScopedPredicateLessThan
	ScopedPredicateLessThanOrEqual
	ScopedPredicateGreaterThan
	ScopedPredicateGreaterThanOrEqual
	ScopedPredicateContains
	ScopedPredicateStartsWith
	ScopedPredicateEndsWith
	ScopedPredicateIsNull
	ScopedPredicateIsNotNull
	ScopedPredicateAnd
	ScopedPredicateOr
	ScopedPredicateNot
)

type scopedPredicateNode struct {
	operator   ScopedPredicateOperator
	expression scopedExpression
	values     []any
	children   []*scopedPredicateNode
}

// ScopedPredicate is a row filter for ScopedQuery.Where. Build it from scoped
// field comparisons and combine it with AndScoped, OrScoped and NotScoped.
type ScopedPredicate struct{ node *scopedPredicateNode }

func scopedComparison[V any](expression scopedExpression, operator ScopedPredicateOperator, values ...V) ScopedPredicate {
	operands := make([]any, len(values))
	for index := range values {
		operands[index] = values[index]
	}
	return ScopedPredicate{node: &scopedPredicateNode{operator: operator, expression: expression, values: operands}}
}

// Eq matches rows where the field equals value.
func (field ScopedEqualField[V]) Eq(value V) ScopedPredicate {
	return scopedComparison(field.expression, ScopedPredicateEqual, value)
}

// Ne matches rows where the field does not equal value.
func (field ScopedEqualField[V]) Ne(value V) ScopedPredicate {
	return scopedComparison(field.expression, ScopedPredicateNotEqual, value)
}

// In matches rows where the field equals one of values.
func (field ScopedEqualField[V]) In(values ...V) ScopedPredicate {
	return scopedComparison(field.expression, ScopedPredicateIn, values...)
}

// NotIn matches rows where the field equals none of values.
func (field ScopedEqualField[V]) NotIn(values ...V) ScopedPredicate {
	return scopedComparison(field.expression, ScopedPredicateNotIn, values...)
}

// LT matches rows where the field is less than value.
func (field ScopedOrderedField[V]) LT(value V) ScopedPredicate {
	return scopedComparison(field.expression, ScopedPredicateLessThan, value)
}

// LTE matches rows where the field is less than or equal to value.
func (field ScopedOrderedField[V]) LTE(value V) ScopedPredicate {
	return scopedComparison(field.expression, ScopedPredicateLessThanOrEqual, value)
}

// GT matches rows where the field is greater than value.
func (field ScopedOrderedField[V]) GT(value V) ScopedPredicate {
	return scopedComparison(field.expression, ScopedPredicateGreaterThan, value)
}

// GTE matches rows where the field is greater than or equal to value.
func (field ScopedOrderedField[V]) GTE(value V) ScopedPredicate {
	return scopedComparison(field.expression, ScopedPredicateGreaterThanOrEqual, value)
}

// Contains matches rows where the field contains value.
func (field ScopedTextField[V]) Contains(value V) ScopedPredicate {
	return scopedComparison(field.expression, ScopedPredicateContains, value)
}

// StartsWith matches rows where the field starts with value.
func (field ScopedTextField[V]) StartsWith(value V) ScopedPredicate {
	return scopedComparison(field.expression, ScopedPredicateStartsWith, value)
}

// EndsWith matches rows where the field ends with value.
func (field ScopedTextField[V]) EndsWith(value V) ScopedPredicate {
	return scopedComparison(field.expression, ScopedPredicateEndsWith, value)
}

func scopedPresence[V any](field scopedField[V], operator ScopedPredicateOperator) ScopedPredicate {
	return ScopedPredicate{node: &scopedPredicateNode{operator: operator, expression: field.expression}}
}

// IsNull matches rows where the field is null.
func (field ScopedNullableEqualField[V]) IsNull() ScopedPredicate {
	return scopedPresence(field.scopedField, ScopedPredicateIsNull)
}

// IsNotNull matches rows where the field is not null.
func (field ScopedNullableEqualField[V]) IsNotNull() ScopedPredicate {
	return scopedPresence(field.scopedField, ScopedPredicateIsNotNull)
}

// IsNull matches rows where the field is null.
func (field ScopedNullableOrderedField[V]) IsNull() ScopedPredicate {
	return scopedPresence(field.scopedField, ScopedPredicateIsNull)
}

// IsNotNull matches rows where the field is not null.
func (field ScopedNullableOrderedField[V]) IsNotNull() ScopedPredicate {
	return scopedPresence(field.scopedField, ScopedPredicateIsNotNull)
}

// IsNull matches rows where the field is null.
func (field ScopedNullableTextField[V]) IsNull() ScopedPredicate {
	return scopedPresence(field.scopedField, ScopedPredicateIsNull)
}

// IsNotNull matches rows where the field is not null.
func (field ScopedNullableTextField[V]) IsNotNull() ScopedPredicate {
	return scopedPresence(field.scopedField, ScopedPredicateIsNotNull)
}

// IsNull matches rows where the field is null.
func (field ScopedNullableIntegerField[V]) IsNull() ScopedPredicate {
	return scopedPresence(field.scopedField, ScopedPredicateIsNull)
}

// IsNotNull matches rows where the field is not null.
func (field ScopedNullableIntegerField[V]) IsNotNull() ScopedPredicate {
	return scopedPresence(field.scopedField, ScopedPredicateIsNotNull)
}

// IsNull matches rows where the field is null.
func (field ScopedNullableFloatField[V]) IsNull() ScopedPredicate {
	return scopedPresence(field.scopedField, ScopedPredicateIsNull)
}

// IsNotNull matches rows where the field is not null.
func (field ScopedNullableFloatField[V]) IsNotNull() ScopedPredicate {
	return scopedPresence(field.scopedField, ScopedPredicateIsNotNull)
}

// IsNull matches rows where the field is null.
func (field ScopedNullableDecimalField) IsNull() ScopedPredicate {
	return scopedPresence(field.scopedField, ScopedPredicateIsNull)
}

// IsNotNull matches rows where the field is not null.
func (field ScopedNullableDecimalField) IsNotNull() ScopedPredicate {
	return scopedPresence(field.scopedField, ScopedPredicateIsNotNull)
}

// AndScoped matches rows that satisfy every given predicate.
func AndScoped(first ScopedPredicate, rest ...ScopedPredicate) ScopedPredicate {
	return scopedLogical(ScopedPredicateAnd, first, rest...)
}

// OrScoped matches rows that satisfy at least one given predicate.
func OrScoped(first ScopedPredicate, rest ...ScopedPredicate) ScopedPredicate {
	return scopedLogical(ScopedPredicateOr, first, rest...)
}

// NotScoped matches rows that do not satisfy value.
func NotScoped(value ScopedPredicate) ScopedPredicate {
	return ScopedPredicate{node: &scopedPredicateNode{operator: ScopedPredicateNot, children: []*scopedPredicateNode{value.node}}}
}
func scopedLogical(operator ScopedPredicateOperator, first ScopedPredicate, rest ...ScopedPredicate) ScopedPredicate {
	values := append([]ScopedPredicate{first}, rest...)
	children := make([]*scopedPredicateNode, len(values))
	for index := range values {
		children[index] = values[index].node
	}
	return ScopedPredicate{node: &scopedPredicateNode{operator: operator, children: children}}
}

// ScopedMeasure is an aggregate over one scoped occurrence, such as a count,
// sum or average, whose result has Go type V. It can be selected, used to order
// results, and compared in ScopedQuery.Having.
type ScopedMeasure[V any] struct {
	expression scopedExpression
	_          func() V
}

func scopedMeasure[V any](source scopedExpression, kind ScopedExpressionKind) ScopedMeasure[V] {
	source.kind = kind
	return ScopedMeasure[V]{expression: source}
}
func (measure ScopedMeasure[V]) scopedSelection() scopedExpression { return measure.expression }
func (measure ScopedMeasure[V]) scopedResult(V) scopedExpression   { return measure.expression }

// Asc orders results by the measure in ascending order.
func (measure ScopedMeasure[V]) Asc() ScopedOrder { return ScopedOrder{expression: measure.expression} }

// Desc orders results by the measure in descending order.
func (measure ScopedMeasure[V]) Desc() ScopedOrder {
	return ScopedOrder{expression: measure.expression, descending: true}
}

// Eq matches groups whose measure equals value.
func (measure ScopedMeasure[V]) Eq(value V) ScopedGroupPredicate {
	return scopedGroupComparison(measure.expression, ScopedPredicateEqual, value)
}

// Ne matches groups whose measure does not equal value.
func (measure ScopedMeasure[V]) Ne(value V) ScopedGroupPredicate {
	return scopedGroupComparison(measure.expression, ScopedPredicateNotEqual, value)
}

// LT matches groups whose measure is less than value.
func (measure ScopedMeasure[V]) LT(value V) ScopedGroupPredicate {
	return scopedGroupComparison(measure.expression, ScopedPredicateLessThan, value)
}

// LTE matches groups whose measure is less than or equal to value.
func (measure ScopedMeasure[V]) LTE(value V) ScopedGroupPredicate {
	return scopedGroupComparison(measure.expression, ScopedPredicateLessThanOrEqual, value)
}

// GT matches groups whose measure is greater than value.
func (measure ScopedMeasure[V]) GT(value V) ScopedGroupPredicate {
	return scopedGroupComparison(measure.expression, ScopedPredicateGreaterThan, value)
}

// GTE matches groups whose measure is greater than or equal to value.
func (measure ScopedMeasure[V]) GTE(value V) ScopedGroupPredicate {
	return scopedGroupComparison(measure.expression, ScopedPredicateGreaterThanOrEqual, value)
}

// IsNull matches groups whose measure is null.
func (measure ScopedMeasure[V]) IsNull() ScopedGroupPredicate {
	return scopedGroupComparison(measure.expression, ScopedPredicateIsNull, false)
}

// IsNotNull matches groups whose measure is not null.
func (measure ScopedMeasure[V]) IsNotNull() ScopedGroupPredicate {
	return scopedGroupComparison(measure.expression, ScopedPredicateIsNotNull, false)
}

// Count returns a measure that counts the rows of the scope's occurrence.
func (scope Scope[M]) Count() ScopedMeasure[int64] {
	return scopedMeasure[int64](scopedExpression{queryID: scope.queryID, occurrence: scope.occurrence, model: scope.model}, ScopedExpressionCountAll)
}

// Sum returns a measure of the field's sum as an ExactInteger.
func (field ScopedIntegerField[V]) Sum() ScopedMeasure[ExactInteger] {
	return scopedMeasure[ExactInteger](field.expression, ScopedExpressionSum)
}

// Avg returns a measure of the field's average as a float64.
func (field ScopedIntegerField[V]) Avg() ScopedMeasure[float64] {
	return scopedMeasure[float64](field.expression, ScopedExpressionAverage)
}

// Sum returns a measure of the field's sum as a float64.
func (field ScopedFloatField[V]) Sum() ScopedMeasure[float64] {
	return scopedMeasure[float64](field.expression, ScopedExpressionSum)
}

// Avg returns a measure of the field's average as a float64.
func (field ScopedFloatField[V]) Avg() ScopedMeasure[float64] {
	return scopedMeasure[float64](field.expression, ScopedExpressionAverage)
}

// Sum returns a measure of the field's sum as an ExactDecimal.
func (field ScopedDecimalField) Sum() ScopedMeasure[ExactDecimal] {
	return scopedMeasure[ExactDecimal](field.expression, ScopedExpressionSum)
}

// Avg returns a measure of the field's average as an ExactDecimal.
func (field ScopedDecimalField) Avg() ScopedMeasure[ExactDecimal] {
	return scopedMeasure[ExactDecimal](field.expression, ScopedExpressionAverage)
}

// Min returns a measure of the field's smallest value.
func (field ScopedOrderedField[V]) Min() ScopedMeasure[V] {
	return scopedMeasure[V](field.expression, ScopedExpressionMinimum)
}

// Max returns a measure of the field's largest value.
func (field ScopedOrderedField[V]) Max() ScopedMeasure[V] {
	return scopedMeasure[V](field.expression, ScopedExpressionMaximum)
}

// ScopedGroupPredicate is a group filter for ScopedQuery.Having. Build it from
// ScopedMeasure comparisons and combine it with AndScopedGroup, OrScopedGroup
// and NotScopedGroup.
type ScopedGroupPredicate struct{ node *scopedPredicateNode }

func scopedGroupComparison[V any](expression scopedExpression, operator ScopedPredicateOperator, value V) ScopedGroupPredicate {
	return ScopedGroupPredicate{node: &scopedPredicateNode{operator: operator, expression: expression, values: []any{value}}}
}

// AndScopedGroup matches groups that satisfy every given predicate.
func AndScopedGroup(first ScopedGroupPredicate, rest ...ScopedGroupPredicate) ScopedGroupPredicate {
	return scopedGroupLogical(ScopedPredicateAnd, first, rest...)
}

// OrScopedGroup matches groups that satisfy at least one given predicate.
func OrScopedGroup(first ScopedGroupPredicate, rest ...ScopedGroupPredicate) ScopedGroupPredicate {
	return scopedGroupLogical(ScopedPredicateOr, first, rest...)
}

// NotScopedGroup matches groups that do not satisfy value.
func NotScopedGroup(value ScopedGroupPredicate) ScopedGroupPredicate {
	return ScopedGroupPredicate{node: &scopedPredicateNode{operator: ScopedPredicateNot, children: []*scopedPredicateNode{value.node}}}
}
func scopedGroupLogical(operator ScopedPredicateOperator, first ScopedGroupPredicate, rest ...ScopedGroupPredicate) ScopedGroupPredicate {
	values := append([]ScopedGroupPredicate{first}, rest...)
	children := make([]*scopedPredicateNode, len(values))
	for index := range values {
		children[index] = values[index].node
	}
	return ScopedGroupPredicate{node: &scopedPredicateNode{operator: operator, children: children}}
}

// ScopedOrder is one ordering term for ScopedQuery.OrderBy, created by Asc or
// Desc on a scoped field or ScopedMeasure.
type ScopedOrder struct {
	expression scopedExpression
	descending bool
}

// ScopedQuery is a scoped read rooted at model M: a policy-checked query that
// can join related models and filter, group, aggregate and order their fields.
// Each method returns an updated copy. Run it with the generated client's
// Scoped method, which validates it first; a query may only use fields and
// measures of its root and of scopes added with Join.
type ScopedQuery[M any] struct {
	root       Scope[M]
	joins      []FrozenScopedJoin
	where      *scopedPredicateNode
	groupBy    []scopedExpression
	having     *scopedPredicateNode
	selections []scopedExpression
	orders     []ScopedOrder
	take       *int
	skip       *int
	_          func() M
}

// From starts a scoped query rooted at root, which comes from the generated
// model's Scope method.
func From[M any](root Scope[M]) ScopedQuery[M] { return ScopedQuery[M]{root: root} }

// Join adds scope, and every join on its path from the root, to the query.
// scope must come from InnerJoin or LeftJoin applied to this query's root or to
// one of its joins; a scope from another query makes the query fail when it
// runs. Adding the same occurrence again has no effect.
func (query ScopedQuery[M]) Join(scope ScopedJoin) ScopedQuery[M] {
	identity, joins := runtimeScopeIdentity(scope)
	if identity == 0 || identity != query.root.queryID {
		query.joins = append(query.joins, FrozenScopedJoin{})
		return query
	}
	present := make(map[uint32]bool, len(query.joins))
	for _, join := range query.joins {
		present[join.Occurrence] = true
	}
	for _, join := range joins {
		if !present[join.Occurrence] {
			query.joins = append(query.joins, join)
			present[join.Occurrence] = true
		}
	}
	sort.SliceStable(query.joins, func(i, j int) bool { return query.joins[i].Occurrence < query.joins[j].Occurrence })
	return query
}
func runtimeScopeIdentity(value ScopedJoin) (uint64, []FrozenScopedJoin) {
	if value == nil {
		return 0, nil
	}
	return value.runtimeScopedIdentity()
}
func (scope Scope[M]) runtimeScopedIdentity() (uint64, []FrozenScopedJoin) {
	return scope.queryID, append([]FrozenScopedJoin(nil), scope.joins...)
}

// Where sets the row filter, replacing any earlier one.
func (query ScopedQuery[M]) Where(predicate ScopedPredicate) ScopedQuery[M] {
	query.where = predicate.node
	return query
}

// GroupBy sets the grouping fields, replacing any earlier ones. A repeated
// field makes the query fail when it runs.
func (query ScopedQuery[M]) GroupBy(first ScopedDimension, rest ...ScopedDimension) ScopedQuery[M] {
	values := append([]ScopedDimension{first}, rest...)
	query.groupBy = make([]scopedExpression, len(values))
	for i, value := range values {
		query.groupBy[i] = value.scopedDimension()
	}
	return query
}

// Having sets the group filter, replacing any earlier one.
func (query ScopedQuery[M]) Having(predicate ScopedGroupPredicate) ScopedQuery[M] {
	query.having = predicate.node
	return query
}

// Select sets the returned fields and measures, replacing any earlier
// selection. A query must select at least one item, and a repeated item makes
// it fail when it runs. Read the results with ScopedValue.
func (query ScopedQuery[M]) Select(first ScopedSelection, rest ...ScopedSelection) ScopedQuery[M] {
	values := append([]ScopedSelection{first}, rest...)
	query.selections = make([]scopedExpression, len(values))
	for i, value := range values {
		query.selections[i] = value.scopedSelection()
	}
	return query
}

// OrderBy sets the result order, replacing any earlier one.
func (query ScopedQuery[M]) OrderBy(first ScopedOrder, rest ...ScopedOrder) ScopedQuery[M] {
	query.orders = append([]ScopedOrder{first}, rest...)
	return query
}

// Take limits the number of result rows. Zero makes the query fail when it
// runs, and so does a value beyond the runtime's result-row limit.
func (query ScopedQuery[M]) Take(value int) ScopedQuery[M] { query.take = &value; return query }

// Skip skips the first value result rows. A negative value makes the query fail
// when it runs.
func (query ScopedQuery[M]) Skip(value int) ScopedQuery[M] { query.skip = &value; return query }

// FrozenScopedJoin and the frozen request are immutable-by-copy runtime bridge
// values. They contain stable logical IDs only, never SQL identifiers.
type FrozenScopedJoin struct {
	Occurrence       uint32
	ParentOccurrence uint32
	ParentModel      ModelID
	Model            ModelID
	Field            FieldID
	Relation         RelationID
	Kind             ScopedJoinKind
	Cardinality      ScopedRelationCardinality
}

// FrozenScopedExpression is the validated form of a scoped field or measure:
// its occurrence, model, field and kind. Field is zero for a row count.
type FrozenScopedExpression struct {
	Occurrence uint32
	Model      ModelID
	Field      FieldID
	Kind       ScopedExpressionKind
}

// FrozenScopedPredicate is one validated node of a scoped Where or Having
// predicate. A comparison carries Expression and its Values; an And, Or or Not
// node carries Children.
type FrozenScopedPredicate struct {
	Operator   ScopedPredicateOperator
	Expression FrozenScopedExpression
	Values     []any
	Children   []FrozenScopedPredicate
}

// FrozenScopedOrder is one validated ordering term of a scoped query.
type FrozenScopedOrder struct {
	Expression FrozenScopedExpression
	Descending bool
}

// FrozenScopedQuery is the validated form of a ScopedQuery, produced by
// RuntimeFreezeScopedQuery. Its accessors return copies.
type FrozenScopedQuery struct {
	root       ModelID
	joins      []FrozenScopedJoin
	where      *FrozenScopedPredicate
	groupBy    []FrozenScopedExpression
	having     *FrozenScopedPredicate
	selections []FrozenScopedExpression
	orders     []FrozenScopedOrder
	take       *int
	skip       *int
}

// RootModelID returns the query's root model.
func (query FrozenScopedQuery) RootModelID() ModelID { return query.root }

// Joins returns the query's joins in occurrence order.
func (query FrozenScopedQuery) Joins() []FrozenScopedJoin {
	return append([]FrozenScopedJoin(nil), query.joins...)
}

// Where returns the row filter and true, or false when the query has none.
func (query FrozenScopedQuery) Where() (FrozenScopedPredicate, bool) {
	if query.where == nil {
		return FrozenScopedPredicate{}, false
	}
	return cloneFrozenScopedPredicate(*query.where), true
}

// GroupBy returns the grouping expressions in the order given.
func (query FrozenScopedQuery) GroupBy() []FrozenScopedExpression {
	return append([]FrozenScopedExpression(nil), query.groupBy...)
}

// Having returns the group filter and true, or false when the query has none.
func (query FrozenScopedQuery) Having() (FrozenScopedPredicate, bool) {
	if query.having == nil {
		return FrozenScopedPredicate{}, false
	}
	return cloneFrozenScopedPredicate(*query.having), true
}

// Selections returns the selected expressions in the order given.
func (query FrozenScopedQuery) Selections() []FrozenScopedExpression {
	return append([]FrozenScopedExpression(nil), query.selections...)
}

// Orders returns the ordering terms in the order given.
func (query FrozenScopedQuery) Orders() []FrozenScopedOrder {
	return append([]FrozenScopedOrder(nil), query.orders...)
}

// Take returns the row limit and true, or false when none was set.
func (query FrozenScopedQuery) Take() (int, bool) {
	if query.take == nil {
		return 0, false
	}
	return *query.take, true
}

// Skip returns the number of rows to skip and true, or false when none was set.
func (query FrozenScopedQuery) Skip() (int, bool) {
	if query.skip == nil {
		return 0, false
	}
	return *query.skip, true
}

// PredicateNodeCount returns the total number of nodes in the Where and Having
// predicates.
func (query FrozenScopedQuery) PredicateNodeCount() int {
	return frozenScopedPredicateNodes(query.where) + frozenScopedPredicateNodes(query.having)
}
func frozenScopedPredicateNodes(value *FrozenScopedPredicate) int {
	if value == nil {
		return 0
	}
	result := 1
	for index := range value.Children {
		result += frozenScopedPredicateNodes(&value.Children[index])
	}
	return result
}

// RuntimeFreezeScopedQuery validates query and returns its frozen form. It
// fails when the root or selection is missing, a join or expression belongs to
// another query or to a scope that was not joined, an expression is repeated,
// Take is zero or Skip is negative. It is called by the golem runtime;
// applications do not call it directly.
func RuntimeFreezeScopedQuery[M any](query ScopedQuery[M]) (FrozenScopedQuery, error) {
	if query.root.queryID == 0 || query.root.model == (ModelID{}) || len(query.selections) == 0 {
		return FrozenScopedQuery{}, fmt.Errorf("P6_SCOPED_SHAPE: root and selection are required")
	}
	known := map[uint32]ModelID{0: query.root.model}
	seenOccurrences := map[uint32]bool{}
	for index, join := range query.joins {
		_ = index
		if join.Occurrence == 0 || seenOccurrences[join.Occurrence] || known[join.ParentOccurrence] != join.ParentModel || join.Model == (ModelID{}) || join.Field == (FieldID{}) || join.Relation == (RelationID{}) || (join.Kind != ScopedInnerJoin && join.Kind != ScopedLeftJoin) {
			return FrozenScopedQuery{}, fmt.Errorf("P6_SCOPED_JOIN: invalid or foreign join")
		}
		seenOccurrences[join.Occurrence] = true
		known[join.Occurrence] = join.Model
	}
	freezeExpression := func(value scopedExpression) (FrozenScopedExpression, error) {
		if value.queryID != query.root.queryID || known[value.occurrence] != value.model || value.kind == 0 || (value.kind != ScopedExpressionCountAll && value.field == (FieldID{})) {
			return FrozenScopedExpression{}, fmt.Errorf("P6_SCOPED_EXPRESSION: mixed, omitted, or forged scope")
		}
		return FrozenScopedExpression{Occurrence: value.occurrence, Model: value.model, Field: value.field, Kind: value.kind}, nil
	}
	freezeList := func(values []scopedExpression) ([]FrozenScopedExpression, error) {
		result := make([]FrozenScopedExpression, len(values))
		seen := map[string]bool{}
		for i, value := range values {
			frozen, err := freezeExpression(value)
			if err != nil {
				return nil, err
			}
			key := value.key()
			if seen[key] {
				return nil, fmt.Errorf("P6_SCOPED_EXPRESSION: duplicate expression")
			}
			seen[key] = true
			result[i] = frozen
		}
		return result, nil
	}
	selections, err := freezeList(query.selections)
	if err != nil {
		return FrozenScopedQuery{}, err
	}
	groups, err := freezeList(query.groupBy)
	if err != nil {
		return FrozenScopedQuery{}, err
	}
	freezePredicate := func(node *scopedPredicateNode) (*FrozenScopedPredicate, error) {
		return freezeScopedPredicate(node, query.root.queryID, known, freezeExpression, 0)
	}
	where, err := freezePredicate(query.where)
	if err != nil {
		return FrozenScopedQuery{}, err
	}
	having, err := freezePredicate(query.having)
	if err != nil {
		return FrozenScopedQuery{}, err
	}
	orders := make([]FrozenScopedOrder, len(query.orders))
	for i, order := range query.orders {
		expression, freezeErr := freezeExpression(order.expression)
		if freezeErr != nil {
			return FrozenScopedQuery{}, freezeErr
		}
		orders[i] = FrozenScopedOrder{Expression: expression, Descending: order.descending}
	}
	if query.skip != nil && *query.skip < 0 {
		return FrozenScopedQuery{}, fmt.Errorf("P6_SCOPED_SKIP: skip cannot be negative")
	}
	if query.take != nil && *query.take == 0 {
		return FrozenScopedQuery{}, fmt.Errorf("P6_SCOPED_TAKE: take cannot be zero")
	}
	return FrozenScopedQuery{root: query.root.model, joins: append([]FrozenScopedJoin(nil), query.joins...), where: where, groupBy: groups, having: having, selections: selections, orders: orders, take: cloneInt(query.take), skip: cloneInt(query.skip)}, nil
}
func freezeScopedPredicate(node *scopedPredicateNode, queryID uint64, known map[uint32]ModelID, freezeExpression func(scopedExpression) (FrozenScopedExpression, error), depth int) (*FrozenScopedPredicate, error) {
	if node == nil {
		return nil, nil
	}
	if depth > 8192 || node.operator == 0 {
		return nil, fmt.Errorf("P6_SCOPED_PREDICATE: invalid predicate")
	}
	result := &FrozenScopedPredicate{Operator: node.operator, Values: cloneScopedOperands(node.values)}
	if node.operator == ScopedPredicateAnd || node.operator == ScopedPredicateOr || node.operator == ScopedPredicateNot {
		if len(node.children) == 0 || (node.operator == ScopedPredicateNot && len(node.children) != 1) {
			return nil, fmt.Errorf("P6_SCOPED_PREDICATE: invalid logical arity")
		}
		result.Children = make([]FrozenScopedPredicate, len(node.children))
		for i, child := range node.children {
			frozen, err := freezeScopedPredicate(child, queryID, known, freezeExpression, depth+1)
			if err != nil {
				return nil, err
			}
			result.Children[i] = *frozen
		}
		return result, nil
	}
	expression, err := freezeExpression(node.expression)
	if err != nil {
		return nil, err
	}
	result.Expression = expression
	return result, nil
}
func cloneInt(value *int) *int {
	if value == nil {
		return nil
	}
	result := *value
	return &result
}
func cloneFrozenScopedPredicate(value FrozenScopedPredicate) FrozenScopedPredicate {
	value.Values = cloneScopedOperands(value.Values)
	value.Children = append([]FrozenScopedPredicate(nil), value.Children...)
	for i := range value.Children {
		value.Children[i] = cloneFrozenScopedPredicate(value.Children[i])
	}
	return value
}
func cloneScopedOperands(values []any) []any {
	result := make([]any, len(values))
	for index, value := range values {
		result[index] = cloneScopedOperand(value)
	}
	return result
}
func cloneScopedOperand(value any) any {
	if value == nil {
		return nil
	}
	reflected := reflect.ValueOf(value)
	if reflected.Kind() != reflect.Slice {
		return value
	}
	clone := reflect.MakeSlice(reflected.Type(), reflected.Len(), reflected.Len())
	reflect.Copy(clone, reflected)
	return clone.Interface()
}

// ScopedRow is one result row of a scoped read. Read its cells with
// ScopedValue.
type ScopedRow struct{ cells map[string]readCell }

// ScopedValue returns the value of expression in row. The result is present or
// null, or unselected when expression was not selected by the query or its
// value does not convert to V.
func ScopedValue[V any](row ScopedRow, expression ScopedResult[V]) ReadValue[V] {
	if expression == nil {
		return ReadValue[V]{}
	}
	cell, ok := row.cells[expression.scopedResult(*new(V)).key()]
	if !ok {
		return ReadValue[V]{}
	}
	return typedAnalyticsCell[V](cell)
}

// RuntimeScopedCell is one decoded cell of a scoped result row. It is built by
// the golem runtime; applications do not build it directly.
type RuntimeScopedCell struct {
	key   string
	state ReadState
	value any
}

// RuntimePresentScopedCell returns a cell holding value for expression. It is
// called by the golem runtime; applications do not call it directly.
func RuntimePresentScopedCell(expression FrozenScopedExpression, value any) RuntimeScopedCell {
	return RuntimeScopedCell{key: RuntimeScopedExpressionKey(expression), state: ReadPresent, value: value}
}

// RuntimeNullScopedCell returns a null cell for expression. It is called by the
// golem runtime; applications do not call it directly.
func RuntimeNullScopedCell(expression FrozenScopedExpression) RuntimeScopedCell {
	return RuntimeScopedCell{key: RuntimeScopedExpressionKey(expression), state: ReadNull}
}

// RuntimeScopedRow returns a ScopedRow holding cells. It is called by the golem
// runtime; applications do not call it directly.
func RuntimeScopedRow(cells ...RuntimeScopedCell) ScopedRow {
	result := ScopedRow{cells: make(map[string]readCell, len(cells))}
	for key, cell := range cells {
		_ = key
		result.cells[cell.key] = readCell{state: cell.state, value: cell.value}
	}
	return result
}

// RuntimeScopedExpressionKey returns the key that identifies expression's cell
// within a ScopedRow. It is called by the golem runtime; applications do not
// call it directly.
func RuntimeScopedExpressionKey(expression FrozenScopedExpression) string {
	return fmt.Sprintf("%d:%x:%x:%d", expression.Occurrence, expression.Model, expression.Field, expression.Kind)
}

// ScopedOutcome records how a scoped read ended in its ScopedAuditRecord: it
// succeeded, was refused as invalid or over a limit, was cancelled, or failed.
type ScopedOutcome uint8

const (
	ScopedOutcomeSucceeded ScopedOutcome = iota + 1
	ScopedOutcomeRefused
	ScopedOutcomeCancelled
	ScopedOutcomeFailed
)

// ScopedAuditRecord is immutable and intentionally contains inventories and
// fingerprints only. The runtime bridge accepts rendered SQL solely to hash it;
// no SQL text, binds, principal values, actors, identifiers, or errors survive.
type ScopedAuditRecord struct {
	models      []ModelID
	relations   []RelationID
	fields      []FieldID
	joins       []ScopedJoinKind
	expressions []ScopedExpressionKind
	principal   string
	execution   uint64
	system      bool
	provider    Provider
	shape       SchemaDigest
	sql         SchemaDigest
	duration    time.Duration
	rows        int64
	outcome     ScopedOutcome
}

// Models returns the models the query read, root first, each once.
func (record ScopedAuditRecord) Models() []ModelID { return append([]ModelID(nil), record.models...) }

// Relations returns the relation of each join, in join order.
func (record ScopedAuditRecord) Relations() []RelationID {
	return append([]RelationID(nil), record.relations...)
}

// Fields returns the distinct fields the query referenced through joins and
// expressions, sorted by identity.
func (record ScopedAuditRecord) Fields() []FieldID { return append([]FieldID(nil), record.fields...) }

// JoinKinds returns the kind of each join, in join order.
func (record ScopedAuditRecord) JoinKinds() []ScopedJoinKind {
	return append([]ScopedJoinKind(nil), record.joins...)
}

// ExpressionKinds returns the distinct expression kinds the query used, in
// ascending order.
func (record ScopedAuditRecord) ExpressionKinds() []ScopedExpressionKind {
	return append([]ScopedExpressionKind(nil), record.expressions...)
}

// PrincipalAuditID returns the caller's audit identifier. It is empty for a
// System read.
func (record ScopedAuditRecord) PrincipalAuditID() string { return record.principal }

// ExecutionID returns the identifier of the execution that ran the read.
func (record ScopedAuditRecord) ExecutionID() uint64 { return record.execution }

// IsSystem reports whether the read ran as System rather than as a caller.
func (record ScopedAuditRecord) IsSystem() bool { return record.system }

// Provider returns the database provider the application runs on.
func (record ScopedAuditRecord) Provider() Provider { return record.provider }

// ShapeFingerprint returns a SHA-256 digest of the query's shape: its models,
// joins, expressions, operators, take and skip, without comparison values.
func (record ScopedAuditRecord) ShapeFingerprint() SchemaDigest { return record.shape }

// SQLFingerprint returns a SHA-256 digest of the rendered SQL text.
func (record ScopedAuditRecord) SQLFingerprint() SchemaDigest { return record.sql }

// Duration returns how long the read took.
func (record ScopedAuditRecord) Duration() time.Duration { return record.duration }

// RowCount returns the number of rows the read returned.
func (record ScopedAuditRecord) RowCount() int64 { return record.rows }

// Outcome returns how the read ended.
func (record ScopedAuditRecord) Outcome() ScopedOutcome { return record.outcome }

// RuntimeScopedAuditRecord builds the audit record for a scoped read from its
// frozen query, keeping only a digest of sqlText. It is called by the golem
// runtime; applications do not call it directly.
func RuntimeScopedAuditRecord(query FrozenScopedQuery, principal string, execution uint64, system bool, provider Provider, sqlText string, duration time.Duration, rows int64, outcome ScopedOutcome) ScopedAuditRecord {
	models := []ModelID{}
	modelSeen := map[ModelID]bool{}
	if query.root != (ModelID{}) {
		models = append(models, query.root)
		modelSeen[query.root] = true
	}
	relations := make([]RelationID, 0, len(query.joins))
	joins := make([]ScopedJoinKind, 0, len(query.joins))
	fieldSeen := map[FieldID]bool{}
	expressionSeen := map[ScopedExpressionKind]bool{}
	for _, join := range query.joins {
		if !modelSeen[join.Model] {
			models = append(models, join.Model)
			modelSeen[join.Model] = true
		}
		relations = append(relations, join.Relation)
		joins = append(joins, join.Kind)
		fieldSeen[join.Field] = true
	}
	visitExpression := func(value FrozenScopedExpression) {
		if value.Field != (FieldID{}) {
			fieldSeen[value.Field] = true
		}
		expressionSeen[value.Kind] = true
	}
	for _, value := range query.selections {
		visitExpression(value)
	}
	for _, value := range query.groupBy {
		visitExpression(value)
	}
	for _, value := range query.orders {
		visitExpression(value.Expression)
	}
	visitPredicateInventory(query.where, visitExpression)
	visitPredicateInventory(query.having, visitExpression)
	fields := make([]FieldID, 0, len(fieldSeen))
	for value := range fieldSeen {
		fields = append(fields, value)
	}
	sort.Slice(fields, func(i, j int) bool { return string(fields[i][:]) < string(fields[j][:]) })
	expressions := make([]ScopedExpressionKind, 0, len(expressionSeen))
	for value := range expressionSeen {
		expressions = append(expressions, value)
	}
	sort.Slice(expressions, func(i, j int) bool { return expressions[i] < expressions[j] })
	shapeText := fmt.Sprintf("%x|%v|%v|%v|%v|take=%s|skip=%s|where=%s|having=%s", query.root, query.joins, query.selections, query.groupBy, query.orders, scopedPageShape(query.take), scopedPageShape(query.skip), scopedPredicateShape(query.where), scopedPredicateShape(query.having))
	return ScopedAuditRecord{models: models, relations: relations, fields: fields, joins: joins, expressions: expressions, principal: principal, execution: execution, system: system, provider: provider, shape: SchemaDigest(sha256.Sum256([]byte(shapeText))), sql: SchemaDigest(sha256.Sum256([]byte(sqlText))), duration: duration, rows: rows, outcome: outcome}
}
func scopedPageShape(value *int) string {
	if value == nil {
		return "-"
	}
	return fmt.Sprint(*value)
}
func visitPredicateInventory(value *FrozenScopedPredicate, visit func(FrozenScopedExpression)) {
	if value == nil {
		return
	}
	if value.Expression.Kind != 0 {
		visit(value.Expression)
	}
	for index := range value.Children {
		visitPredicateInventory(&value.Children[index], visit)
	}
}
func scopedPredicateShape(value *FrozenScopedPredicate) string {
	if value == nil {
		return "-"
	}
	children := make([]string, len(value.Children))
	for index := range value.Children {
		children[index] = scopedPredicateShape(&value.Children[index])
	}
	return fmt.Sprintf("%d:%d:%x:%x:%d[%s]", value.Operator, value.Expression.Occurrence, value.Expression.Model, value.Expression.Field, value.Expression.Kind, strings.Join(children, ","))
}
