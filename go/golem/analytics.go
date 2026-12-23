package golem

import (
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"time"
)

const maxExactDigits = 128

// ExactInteger is an immutable, canonical arbitrary-precision analytical
// integer. Its representation is deliberately not exposed as math/big state.
type ExactInteger struct{ canonical string }

// NewExactInteger returns value as an ExactInteger.
func NewExactInteger(value int64) ExactInteger {
	return ExactInteger{canonical: strconv.FormatInt(value, 10)}
}

// ParseExactInteger parses base-ten text with an optional leading minus sign
// into an ExactInteger. It fails on empty text, a leading plus sign, any other
// non-digit character, or more than 128 digits.
func ParseExactInteger(text string) (ExactInteger, error) {
	integer := new(big.Int)
	if strings.HasPrefix(text, "+") || text == "" {
		return ExactInteger{}, fmt.Errorf("P6_EXACT_INTEGER: non-canonical integer")
	}
	if _, ok := integer.SetString(text, 10); !ok {
		return ExactInteger{}, fmt.Errorf("P6_EXACT_INTEGER: invalid integer")
	}
	canonical := integer.String()
	digits := strings.TrimPrefix(canonical, "-")
	if len(digits) > maxExactDigits {
		return ExactInteger{}, fmt.Errorf("P6_ANALYTICAL_OVERFLOW: integer exceeds %d digits", maxExactDigits)
	}
	return ExactInteger{canonical: canonical}, nil
}

// MustParseExactInteger is like ParseExactInteger but panics when text is
// invalid.
func MustParseExactInteger(text string) ExactInteger {
	value, err := ParseExactInteger(text)
	if err != nil {
		panic(err)
	}
	return value
}

// String returns the canonical base-ten form of value. The zero ExactInteger is
// "0".
func (value ExactInteger) String() string {
	if value.canonical == "" {
		return "0"
	}
	return value.canonical
}

// Int64 returns value as an int64 and true, or false when it does not fit.
func (value ExactInteger) Int64() (int64, bool) {
	result, err := strconv.ParseInt(value.String(), 10, 64)
	return result, err == nil
}

// Cmp returns -1, 0 or +1 as value is less than, equal to, or greater than
// other.
func (value ExactInteger) Cmp(other ExactInteger) int {
	left, _ := new(big.Int).SetString(value.String(), 10)
	right, _ := new(big.Int).SetString(other.String(), 10)
	return left.Cmp(right)
}

// ExactDecimal stores canonical base-ten text. Parsing accepts at most scale 18
// and 128 significant digits; arithmetic providers may return coefficients
// larger than the portable Decimal envelope without losing precision.
type ExactDecimal struct{ canonical string }

// ExactDecimalFrom returns value as an ExactDecimal.
func ExactDecimalFrom(value Decimal) ExactDecimal { return ExactDecimal{canonical: value.String()} }

// ParseExactDecimal parses plain base-ten text with an optional leading minus
// sign into an ExactDecimal. It fails on empty text, a leading plus sign, an
// exponent, a missing integer part, more than 18 fractional digits, or more
// than 128 significant digits. The result drops leading and trailing zeros, and
// negative zero becomes 0.
func ParseExactDecimal(text string) (ExactDecimal, error) {
	if text == "" || strings.HasPrefix(text, "+") || strings.ContainsAny(text, "eE") {
		return ExactDecimal{}, fmt.Errorf("P6_EXACT_DECIMAL: invalid decimal")
	}
	negative := strings.HasPrefix(text, "-")
	unsigned := strings.TrimPrefix(text, "-")
	parts := strings.Split(unsigned, ".")
	if len(parts) > 2 || parts[0] == "" {
		return ExactDecimal{}, fmt.Errorf("P6_EXACT_DECIMAL: invalid decimal")
	}
	for _, part := range parts {
		for _, r := range part {
			if r < '0' || r > '9' {
				return ExactDecimal{}, fmt.Errorf("P6_EXACT_DECIMAL: invalid decimal")
			}
		}
	}
	fraction := ""
	if len(parts) == 2 {
		fraction = parts[1]
	}
	if len(fraction) > 18 {
		return ExactDecimal{}, fmt.Errorf("P6_ANALYTICAL_OVERFLOW: decimal scale exceeds 18")
	}
	whole := strings.TrimLeft(parts[0], "0")
	if whole == "" {
		whole = "0"
	}
	fraction = strings.TrimRight(fraction, "0")
	digits := strings.TrimLeft(whole+fraction, "0")
	if digits == "" {
		digits = "0"
	}
	if len(digits) > maxExactDigits {
		return ExactDecimal{}, fmt.Errorf("P6_ANALYTICAL_OVERFLOW: decimal exceeds %d digits", maxExactDigits)
	}
	canonical := whole
	if fraction != "" {
		canonical += "." + fraction
	}
	if negative && canonical != "0" {
		canonical = "-" + canonical
	}
	return ExactDecimal{canonical: canonical}, nil
}

// MustParseExactDecimal is like ParseExactDecimal but panics when text is
// invalid.
func MustParseExactDecimal(text string) ExactDecimal {
	value, err := ParseExactDecimal(text)
	if err != nil {
		panic(err)
	}
	return value
}

// String returns the canonical base-ten form of value. The zero ExactDecimal is
// "0".
func (value ExactDecimal) String() string {
	if value.canonical == "" {
		return "0"
	}
	return value.canonical
}

// Decimal returns value as a Decimal and true, or false when ParseDecimal does
// not accept it.
func (value ExactDecimal) Decimal() (Decimal, bool) {
	parsed, err := ParseDecimal(value.String())
	return parsed, err == nil
}

// Cmp returns -1, 0 or +1 as value is less than, equal to, or greater than
// other.
func (value ExactDecimal) Cmp(other ExactDecimal) int {
	left, _ := new(big.Rat).SetString(value.String())
	right, _ := new(big.Rat).SetString(other.String())
	return left.Cmp(right)
}

// AggregateOperator identifies the aggregate a Measure computes: a row count, a
// field count, or a sum, average, minimum or maximum.
type AggregateOperator uint8

const (
	AggregateCountAll AggregateOperator = iota + 1
	AggregateCountField
	AggregateSum
	AggregateAverage
	AggregateMinimum
	AggregateMaximum
)

type aggregateIdentity struct {
	model    ModelID
	field    FieldID
	operator AggregateOperator
	relation string
	path     []RelationID
}

func (identity aggregateIdentity) key() string {
	return fmt.Sprintf("%x:%x:%d:%s:%s", identity.model, identity.field, identity.operator, identity.relation, relationPathKey(identity.path))
}

// Dimension is a field of model M with Go type V used as a grouping key in
// group requests. It also builds group filters and group orderings. A Dimension
// compared or ordered in a request must also be one of its grouping keys.
type Dimension[M, V any] struct {
	identity aggregateIdentity
	ordered  bool
	_        func(M) V
}

// RelationDimension is a grouping key of model M with Go type V, reached
// through a configured path of forward to-one relations. It is valid only in
// relation group requests, and it also builds group filters and group
// orderings.
type RelationDimension[M, V any] struct {
	identity aggregateIdentity
	path     []RelationID
	ordered  bool
	_        func(M) V
}

// Measure is an aggregate over model M, such as a count, sum or average, whose
// result has Go type V. Use it in aggregate and group selections, group filters
// and group orderings.
type Measure[M, V any] struct {
	identity aggregateIdentity
	_        func(M) V
}

// LocalGroupDimension is a grouping key accepted by a group request: a
// Dimension of M.
type LocalGroupDimension[M any] interface {
	localGroupDimension(M)
	analyticsIdentity() aggregateIdentity
}

// RelationGroupDimension is a grouping key accepted by a relation group
// request: a Dimension or RelationDimension of M.
type RelationGroupDimension[M any] interface {
	relationGroupDimension(M)
	analyticsIdentity() aggregateIdentity
}

// OrderedGroupDimension is a Dimension or RelationDimension that DimensionLT,
// DimensionLTE, DimensionGT and DimensionGTE can compare.
type OrderedGroupDimension[M, V any] interface {
	orderedGroupDimension(M, V)
	analyticsIdentity() aggregateIdentity
}

// OrderedAnalyticsValue is the closed set accepted by ordered dimension
// predicates. In particular Bool and UUID cannot type-check here even though
// both remain valid equality/grouping dimensions.
type OrderedAnalyticsValue interface {
	~int16 | ~int32 | ~int64 | ~float32 | ~float64 | ~string | Decimal | Date | Time | time.Time
}

// AggregateMeasure is a Measure of M accepted in aggregate and group
// selections.
type AggregateMeasure[M any] interface {
	aggregateMeasure(M)
	analyticsIdentity() aggregateIdentity
}

// GroupCell is a Dimension or Measure whose value GroupValue reads from a
// GroupRow.
type GroupCell[M, V any] interface {
	groupCell(M, V)
	analyticsIdentity() aggregateIdentity
}

// RelationGroupCell is a Dimension, RelationDimension or Measure whose value
// RelationGroupValue reads from a RelationGroupRow.
type RelationGroupCell[M, V any] interface {
	relationGroupCell(M, V)
	analyticsIdentity() aggregateIdentity
}

func (value Dimension[M, V]) analyticsIdentity() aggregateIdentity         { return value.identity }
func (Dimension[M, V]) localGroupDimension(M)                              {}
func (Dimension[M, V]) relationGroupDimension(M)                           {}
func (Dimension[M, V]) orderedGroupDimension(M, V)                         {}
func (Dimension[M, V]) groupCell(M, V)                                     {}
func (Dimension[M, V]) relationGroupCell(M, V)                             {}
func (value RelationDimension[M, V]) analyticsIdentity() aggregateIdentity { return value.identity }
func (RelationDimension[M, V]) relationGroupDimension(M)                   {}
func (RelationDimension[M, V]) orderedGroupDimension(M, V)                 {}
func (RelationDimension[M, V]) relationGroupCell(M, V)                     {}
func (value Measure[M, V]) analyticsIdentity() aggregateIdentity           { return value.identity }
func (Measure[M, V]) aggregateMeasure(M)                                   {}
func (Measure[M, V]) groupCell(M, V)                                       {}
func (Measure[M, V]) relationGroupCell(M, V)                               {}

// GeneratedDimension returns field of model as a Dimension. It is called by
// generated code; applications do not call it directly.
func GeneratedDimension[M, V any](model ModelID, field ScalarColumn[M, V], ordered bool) Dimension[M, V] {
	return Dimension[M, V]{identity: aggregateIdentity{model: model, field: field.fieldIdentity()}, ordered: ordered}
}

// GeneratedRelationDimension returns the named relation dimension of model that
// follows path to the terminal field. It is called by generated code;
// applications do not call it directly.
func GeneratedRelationDimension[M, V any](model ModelID, name string, path []RelationID, terminal FieldID, ordered bool) RelationDimension[M, V] {
	clonedPath := append([]RelationID(nil), path...)
	return RelationDimension[M, V]{identity: aggregateIdentity{model: model, field: terminal, relation: name, path: clonedPath}, path: append([]RelationID(nil), clonedPath...), ordered: ordered}
}

// GeneratedMeasure returns the measure that applies operator to field of model.
// It is called by generated code; applications do not call it directly.
func GeneratedMeasure[M, Input, Output any](model ModelID, field ScalarColumn[M, Input], operator AggregateOperator) Measure[M, Output] {
	return Measure[M, Output]{identity: aggregateIdentity{model: model, field: field.fieldIdentity(), operator: operator}}
}

// GeneratedCountAll returns the measure that counts the rows of model. It is
// called by generated code; applications do not call it directly.
func GeneratedCountAll[M any](model ModelID) Measure[M, int64] {
	return Measure[M, int64]{identity: aggregateIdentity{model: model, operator: AggregateCountAll}}
}

type groupPredicateKind uint8

const (
	groupCompare groupPredicateKind = iota + 1
	groupAnd
	groupOr
	groupNot
)

// GroupPredicate is a filter over the groups of a group request, applied after
// grouping. Build it from Measure and Dimension comparisons and combine it with
// AndGroup, OrGroup and NotGroup.
type GroupPredicate[M any] struct {
	kind     groupPredicateKind
	identity aggregateIdentity
	operator string
	value    any
	mode     FrozenComparisonMode
	children []GroupPredicate[M]
}

// GroupOrder is one ordering term for group results, created by Asc or Desc on
// a Measure, Dimension or RelationDimension. A request may not repeat a term.
type GroupOrder[M any] struct {
	identity   aggregateIdentity
	descending bool
}

func groupComparison[M, V any](identity aggregateIdentity, operator string, value V) GroupPredicate[M] {
	return GroupPredicate[M]{kind: groupCompare, identity: identity, operator: operator, value: value, mode: FrozenComparisonSensitive}
}

func textMeasureComparison[M any, V ~string](measure Measure[M, V], value V, mode ComparisonMode, operator string) GroupPredicate[M] {
	comparison := FrozenComparisonMode(0)
	if mode != nil {
		comparison = mode.comparisonMode()
	}
	return GroupPredicate[M]{kind: groupCompare, identity: measure.identity, operator: operator, value: value, mode: comparison}
}

// TextMeasureContains matches groups whose text measure contains value. mode
// must be DefaultComparison or ASCIIInsensitive; a nil mode makes the request
// fail when it runs.
func TextMeasureContains[M any, V ~string](measure Measure[M, V], value V, mode ComparisonMode) GroupPredicate[M] {
	return textMeasureComparison(measure, value, mode, "contains")
}

// TextMeasureStartsWith matches groups whose text measure starts with value.
// mode must be DefaultComparison or ASCIIInsensitive; a nil mode makes the
// request fail when it runs.
func TextMeasureStartsWith[M any, V ~string](measure Measure[M, V], value V, mode ComparisonMode) GroupPredicate[M] {
	return textMeasureComparison(measure, value, mode, "startsWith")
}

// TextMeasureEndsWith matches groups whose text measure ends with value. mode
// must be DefaultComparison or ASCIIInsensitive; a nil mode makes the request
// fail when it runs.
func TextMeasureEndsWith[M any, V ~string](measure Measure[M, V], value V, mode ComparisonMode) GroupPredicate[M] {
	return textMeasureComparison(measure, value, mode, "endsWith")
}

// Eq matches groups whose measure equals v.
func (m Measure[M, V]) Eq(v V) GroupPredicate[M] { return groupComparison[M](m.identity, "eq", v) }

// Ne matches groups whose measure does not equal v.
func (m Measure[M, V]) Ne(v V) GroupPredicate[M] { return groupComparison[M](m.identity, "ne", v) }

// LT matches groups whose measure is less than v.
func (m Measure[M, V]) LT(v V) GroupPredicate[M] { return groupComparison[M](m.identity, "lt", v) }

// LTE matches groups whose measure is less than or equal to v.
func (m Measure[M, V]) LTE(v V) GroupPredicate[M] { return groupComparison[M](m.identity, "lte", v) }

// GT matches groups whose measure is greater than v.
func (m Measure[M, V]) GT(v V) GroupPredicate[M] { return groupComparison[M](m.identity, "gt", v) }

// GTE matches groups whose measure is greater than or equal to v.
func (m Measure[M, V]) GTE(v V) GroupPredicate[M] { return groupComparison[M](m.identity, "gte", v) }

// IsNull matches groups whose measure is null.
func (m Measure[M, V]) IsNull() GroupPredicate[M] {
	return groupComparison[M](m.identity, "isNull", true)
}

// IsNotNull matches groups whose measure is not null.
func (m Measure[M, V]) IsNotNull() GroupPredicate[M] {
	return groupComparison[M](m.identity, "isNotNull", true)
}

// Eq matches groups whose dimension value equals v.
func (d Dimension[M, V]) Eq(v V) GroupPredicate[M] { return groupComparison[M](d.identity, "eq", v) }

// Ne matches groups whose dimension value does not equal v.
func (d Dimension[M, V]) Ne(v V) GroupPredicate[M] { return groupComparison[M](d.identity, "ne", v) }

// IsNull matches groups whose dimension value is null.
func (d Dimension[M, V]) IsNull() GroupPredicate[M] {
	return groupComparison[M](d.identity, "isNull", true)
}

// IsNotNull matches groups whose dimension value is not null.
func (d Dimension[M, V]) IsNotNull() GroupPredicate[M] {
	return groupComparison[M](d.identity, "isNotNull", true)
}

// Eq matches groups whose relation dimension value equals v.
func (d RelationDimension[M, V]) Eq(v V) GroupPredicate[M] {
	return groupComparison[M](d.identity, "eq", v)
}

// Ne matches groups whose relation dimension value does not equal v.
func (d RelationDimension[M, V]) Ne(v V) GroupPredicate[M] {
	return groupComparison[M](d.identity, "ne", v)
}

// IsNull matches groups whose relation dimension value is null.
func (d RelationDimension[M, V]) IsNull() GroupPredicate[M] {
	return groupComparison[M](d.identity, "isNull", true)
}

// IsNotNull matches groups whose relation dimension value is not null.
func (d RelationDimension[M, V]) IsNotNull() GroupPredicate[M] {
	return groupComparison[M](d.identity, "isNotNull", true)
}

// DimensionLT matches groups whose value of the ordered dimension d is less
// than v.
func DimensionLT[M any, V OrderedAnalyticsValue](d OrderedGroupDimension[M, V], v V) GroupPredicate[M] {
	return groupComparison[M](d.analyticsIdentity(), "lt", v)
}

// DimensionLTE matches groups whose value of the ordered dimension d is less
// than or equal to v.
func DimensionLTE[M any, V OrderedAnalyticsValue](d OrderedGroupDimension[M, V], v V) GroupPredicate[M] {
	return groupComparison[M](d.analyticsIdentity(), "lte", v)
}

// DimensionGT matches groups whose value of the ordered dimension d is greater
// than v.
func DimensionGT[M any, V OrderedAnalyticsValue](d OrderedGroupDimension[M, V], v V) GroupPredicate[M] {
	return groupComparison[M](d.analyticsIdentity(), "gt", v)
}

// DimensionGTE matches groups whose value of the ordered dimension d is greater
// than or equal to v.
func DimensionGTE[M any, V OrderedAnalyticsValue](d OrderedGroupDimension[M, V], v V) GroupPredicate[M] {
	return groupComparison[M](d.analyticsIdentity(), "gte", v)
}

// AndGroup matches groups that satisfy every given predicate.
func AndGroup[M any](first GroupPredicate[M], rest ...GroupPredicate[M]) GroupPredicate[M] {
	return GroupPredicate[M]{kind: groupAnd, children: append([]GroupPredicate[M]{first}, rest...)}
}

// OrGroup matches groups that satisfy at least one given predicate.
func OrGroup[M any](first GroupPredicate[M], rest ...GroupPredicate[M]) GroupPredicate[M] {
	return GroupPredicate[M]{kind: groupOr, children: append([]GroupPredicate[M]{first}, rest...)}
}

// NotGroup matches groups that do not satisfy value.
func NotGroup[M any](value GroupPredicate[M]) GroupPredicate[M] {
	return GroupPredicate[M]{kind: groupNot, children: []GroupPredicate[M]{value}}
}

// Asc orders groups by the measure in ascending order.
func (m Measure[M, V]) Asc() GroupOrder[M] { return GroupOrder[M]{identity: m.identity} }

// Desc orders groups by the measure in descending order.
func (m Measure[M, V]) Desc() GroupOrder[M] {
	return GroupOrder[M]{identity: m.identity, descending: true}
}

// Asc orders groups by the dimension in ascending order.
func (d Dimension[M, V]) Asc() GroupOrder[M] { return GroupOrder[M]{identity: d.identity} }

// Desc orders groups by the dimension in descending order.
func (d Dimension[M, V]) Desc() GroupOrder[M] {
	return GroupOrder[M]{identity: d.identity, descending: true}
}

// Asc orders groups by the relation dimension in ascending order.
func (d RelationDimension[M, V]) Asc() GroupOrder[M] { return GroupOrder[M]{identity: d.identity} }

// Desc orders groups by the relation dimension in descending order.
func (d RelationDimension[M, V]) Desc() GroupOrder[M] {
	return GroupOrder[M]{identity: d.identity, descending: true}
}

type aggregateOptionKind uint8

const (
	aggregateWhere aggregateOptionKind = iota + 1
	aggregateSelect
)

// AggregateOption configures an aggregate request with a row filter or a
// measure selection. Each kind of option may appear once.
type AggregateOption[M any] interface {
	aggregateOption(M) aggregateOptionValue[M]
}
type aggregateOptionValue[M any] struct {
	kind     aggregateOptionKind
	where    *Predicate[M]
	measures []aggregateIdentity
}

func (value aggregateOptionValue[M]) aggregateOption(M) aggregateOptionValue[M] { return value }

// AggregateRequest computes measures over all rows of model M that match its
// filter. It must select at least one measure; an invalid, nil or repeated
// option is reported when the request runs.
type AggregateRequest[M any] struct {
	model    ModelID
	where    *Predicate[M]
	measures []aggregateIdentity
	err      error
}

// AggregateResult holds the measures computed by an aggregate request. Read
// them with AggregateValue.
type AggregateResult[M any] struct {
	model ModelID
	cells map[string]readCell
}

// GeneratedAggregateWhere returns the option that filters the rows an aggregate
// request measures. It is called by generated code; applications do not call it
// directly.
func GeneratedAggregateWhere[M any](predicate Predicate[M]) AggregateOption[M] {
	return aggregateOptionValue[M]{kind: aggregateWhere, where: &predicate}
}

// GeneratedAggregateSelect returns the option that selects an aggregate
// request's measures. It is called by generated code; applications do not call
// it directly.
func GeneratedAggregateSelect[M any](first AggregateMeasure[M], rest ...AggregateMeasure[M]) AggregateOption[M] {
	values := []AggregateMeasure[M]{first}
	values = append(values, rest...)
	ids := make([]aggregateIdentity, len(values))
	for i, v := range values {
		ids[i] = v.analyticsIdentity()
	}
	return aggregateOptionValue[M]{kind: aggregateSelect, measures: ids}
}

// GeneratedAggregate builds an aggregate request for model from options,
// recording any option error for the request to report when it runs. It is
// called by generated code; applications do not call it directly.
func GeneratedAggregate[M any](model ModelID, options ...AggregateOption[M]) AggregateRequest[M] {
	result := AggregateRequest[M]{model: model}
	seen := map[aggregateOptionKind]bool{}
	for _, option := range options {
		if option == nil {
			result.err = fmt.Errorf("P6_AGGREGATE_OPTION: nil option")
			continue
		}
		value := option.aggregateOption(*new(M))
		if seen[value.kind] {
			result.err = fmt.Errorf("P6_AGGREGATE_OPTION: duplicate option")
		}
		seen[value.kind] = true
		if value.kind == aggregateWhere {
			result.where = value.where
		} else if value.kind == aggregateSelect {
			result.measures = append([]aggregateIdentity(nil), value.measures...)
		}
	}
	if len(result.measures) == 0 {
		result.err = fmt.Errorf("P6_AGGREGATE_SELECT: non-empty select is required")
	}
	return result
}

// AggregateValue returns measure's value from result. The value is present or
// null, or unselected when measure belongs to another model, was not selected,
// or does not convert to V.
func AggregateValue[M, V any](result AggregateResult[M], measure Measure[M, V]) ReadValue[V] {
	if result.model != measure.identity.model {
		return ReadValue[V]{}
	}
	return typedAnalyticsCell[V](result.cells[measure.identity.key()])
}

type groupOptionKind uint8

const (
	groupDimensions groupOptionKind = iota + 1
	groupMeasures
	groupWhere
	groupHaving
	groupOrdering
	groupTake
	groupSkip
)

// GroupOption configures a group request with its dimensions, measures, row
// filter, group filter, order, take or skip. Each kind of option may appear
// once.
type GroupOption[M any] interface{ groupOption(M) groupOptionValue[M] }
type groupOptionValue[M any] struct {
	kind                 groupOptionKind
	dimensions, measures []aggregateIdentity
	where                *Predicate[M]
	having               *GroupPredicate[M]
	orders               []GroupOrder[M]
	number               int
}

func (value groupOptionValue[M]) groupOption(M) groupOptionValue[M] { return value }

// GroupRequest groups the rows of model M by local dimensions and computes
// measures per group. It requires at least one dimension; Take must not be zero
// and Skip must not be negative. An invalid, nil or repeated option is reported
// when the request runs.
type GroupRequest[M any] struct {
	model                ModelID
	dimensions, measures []aggregateIdentity
	where                *Predicate[M]
	having               *GroupPredicate[M]
	orders               []GroupOrder[M]
	take, skip           *int
	err                  error
}

// GroupRow is one group in a group result. Read its dimensions and measures
// with GroupValue.
type GroupRow[M any] struct {
	model ModelID
	cells map[string]readCell
}

// GeneratedGroupDimensions returns the option that sets a group request's
// dimensions. It is called by generated code; applications do not call it
// directly.
func GeneratedGroupDimensions[M any](first LocalGroupDimension[M], rest ...LocalGroupDimension[M]) GroupOption[M] {
	values := []LocalGroupDimension[M]{first}
	values = append(values, rest...)
	ids := make([]aggregateIdentity, len(values))
	for i, v := range values {
		ids[i] = v.analyticsIdentity()
	}
	return groupOptionValue[M]{kind: groupDimensions, dimensions: ids}
}

// GeneratedGroupMeasures returns the option that sets a group request's
// measures. It is called by generated code; applications do not call it
// directly.
func GeneratedGroupMeasures[M any](values ...AggregateMeasure[M]) GroupOption[M] {
	ids := make([]aggregateIdentity, len(values))
	for i, v := range values {
		ids[i] = v.analyticsIdentity()
	}
	return groupOptionValue[M]{kind: groupMeasures, measures: ids}
}

// GeneratedGroupWhere returns the option that filters the rows a group request
// groups. It is called by generated code; applications do not call it directly.
func GeneratedGroupWhere[M any](value Predicate[M]) GroupOption[M] {
	return groupOptionValue[M]{kind: groupWhere, where: &value}
}

// GeneratedGroupHaving returns the option that filters a group request's
// groups. It is called by generated code; applications do not call it directly.
func GeneratedGroupHaving[M any](value GroupPredicate[M]) GroupOption[M] {
	return groupOptionValue[M]{kind: groupHaving, having: &value}
}

// GeneratedGroupOrderBy returns the option that orders a group request's
// groups. It is called by generated code; applications do not call it directly.
func GeneratedGroupOrderBy[M any](first GroupOrder[M], rest ...GroupOrder[M]) GroupOption[M] {
	return groupOptionValue[M]{kind: groupOrdering, orders: append([]GroupOrder[M]{first}, rest...)}
}

// GeneratedGroupTake returns the option that limits the number of groups
// returned. It is called by generated code; applications do not call it
// directly.
func GeneratedGroupTake[M any](value int) GroupOption[M] {
	return groupOptionValue[M]{kind: groupTake, number: value}
}

// GeneratedGroupSkip returns the option that skips leading groups. It is called
// by generated code; applications do not call it directly.
func GeneratedGroupSkip[M any](value int) GroupOption[M] {
	return groupOptionValue[M]{kind: groupSkip, number: value}
}

// GeneratedGroupBy builds a group request for model from options, recording any
// option error for the request to report when it runs. It is called by
// generated code; applications do not call it directly.
func GeneratedGroupBy[M any](model ModelID, options ...GroupOption[M]) GroupRequest[M] {
	result := GroupRequest[M]{model: model}
	seen := map[groupOptionKind]bool{}
	for _, option := range options {
		if option == nil {
			result.err = fmt.Errorf("P6_GROUP_OPTION: nil option")
			continue
		}
		value := option.groupOption(*new(M))
		if seen[value.kind] {
			result.err = fmt.Errorf("P6_GROUP_OPTION: duplicate option")
		}
		seen[value.kind] = true
		switch value.kind {
		case groupDimensions:
			result.dimensions = append([]aggregateIdentity(nil), value.dimensions...)
		case groupMeasures:
			result.measures = append([]aggregateIdentity(nil), value.measures...)
		case groupWhere:
			result.where = value.where
		case groupHaving:
			result.having = value.having
		case groupOrdering:
			result.orders = append([]GroupOrder[M](nil), value.orders...)
		case groupTake:
			v := value.number
			result.take = &v
		case groupSkip:
			v := value.number
			result.skip = &v
		}
	}
	if len(result.dimensions) == 0 {
		result.err = fmt.Errorf("P6_GROUP_DIMENSIONS: non-empty dimensions required")
	}
	if result.take != nil && *result.take == 0 {
		result.err = fmt.Errorf("P6_GROUP_TAKE: zero take")
	}
	if result.skip != nil && *result.skip < 0 {
		result.err = fmt.Errorf("P6_GROUP_SKIP: negative skip")
	}
	return result
}

// GroupValue returns cell's value from row. The value is present or null, or
// unselected when cell belongs to another model, was not requested, or does not
// convert to V.
func GroupValue[M, V any](row GroupRow[M], cell GroupCell[M, V]) ReadValue[V] {
	identity := cell.analyticsIdentity()
	if row.model != identity.model {
		return ReadValue[V]{}
	}
	return typedAnalyticsCell[V](row.cells[identity.key()])
}

// RelationGroupOption configures a relation group request. It accepts the same
// kinds of option as GroupOption, and each kind may appear once.
type RelationGroupOption[M any] interface{ relationGroupOption(M) groupOptionValue[M] }
type relationGroupOptionValue[M any] struct{ groupOptionValue[M] }

func (value relationGroupOptionValue[M]) relationGroupOption(M) groupOptionValue[M] {
	return value.groupOptionValue
}

// RelationGroupRequest groups the rows of model M by local dimensions and at
// least one RelationDimension and computes measures over M per group. Measures
// over related models are not supported. Errors in its options are reported
// when the request runs.
type RelationGroupRequest[M any] struct{ request GroupRequest[M] }

// RelationGroupRow is one group in a relation group result. Read its cells with
// RelationGroupValue.
type RelationGroupRow[M any] struct {
	model ModelID
	cells map[string]readCell
}

// GeneratedRelationGroupDimensions returns the option that sets a relation
// group request's dimensions. It is called by generated code; applications do
// not call it directly.
func GeneratedRelationGroupDimensions[M any](first RelationGroupDimension[M], rest ...RelationGroupDimension[M]) RelationGroupOption[M] {
	values := []RelationGroupDimension[M]{first}
	values = append(values, rest...)
	ids := make([]aggregateIdentity, len(values))
	for i, v := range values {
		ids[i] = v.analyticsIdentity()
	}
	return relationGroupOptionValue[M]{groupOptionValue[M]{kind: groupDimensions, dimensions: ids}}
}

// GeneratedRelationGroupMeasures returns the option that sets a relation group
// request's measures. It is called by generated code; applications do not call
// it directly.
func GeneratedRelationGroupMeasures[M any](values ...AggregateMeasure[M]) RelationGroupOption[M] {
	ids := make([]aggregateIdentity, len(values))
	for i, v := range values {
		ids[i] = v.analyticsIdentity()
	}
	return relationGroupOptionValue[M]{groupOptionValue[M]{kind: groupMeasures, measures: ids}}
}

// GeneratedRelationGroupWhere returns the option that filters the rows a
// relation group request groups. It is called by generated code; applications
// do not call it directly.
func GeneratedRelationGroupWhere[M any](v Predicate[M]) RelationGroupOption[M] {
	return relationGroupOptionValue[M]{groupOptionValue[M]{kind: groupWhere, where: &v}}
}

// GeneratedRelationGroupHaving returns the option that filters a relation group
// request's groups. It is called by generated code; applications do not call it
// directly.
func GeneratedRelationGroupHaving[M any](v GroupPredicate[M]) RelationGroupOption[M] {
	return relationGroupOptionValue[M]{groupOptionValue[M]{kind: groupHaving, having: &v}}
}

// GeneratedRelationGroupOrderBy returns the option that orders a relation group
// request's groups. It is called by generated code; applications do not call it
// directly.
func GeneratedRelationGroupOrderBy[M any](first GroupOrder[M], rest ...GroupOrder[M]) RelationGroupOption[M] {
	return relationGroupOptionValue[M]{groupOptionValue[M]{kind: groupOrdering, orders: append([]GroupOrder[M]{first}, rest...)}}
}

// GeneratedRelationGroupTake returns the option that limits the number of
// groups returned. It is called by generated code; applications do not call it
// directly.
func GeneratedRelationGroupTake[M any](v int) RelationGroupOption[M] {
	return relationGroupOptionValue[M]{groupOptionValue[M]{kind: groupTake, number: v}}
}

// GeneratedRelationGroupSkip returns the option that skips leading groups. It
// is called by generated code; applications do not call it directly.
func GeneratedRelationGroupSkip[M any](v int) RelationGroupOption[M] {
	return relationGroupOptionValue[M]{groupOptionValue[M]{kind: groupSkip, number: v}}
}

// GeneratedRelationGroupBy builds a relation group request for model from
// options, recording any option error for the request to report when it runs.
// It is called by generated code; applications do not call it directly.
func GeneratedRelationGroupBy[M any](model ModelID, options ...RelationGroupOption[M]) RelationGroupRequest[M] {
	ordinary := make([]GroupOption[M], 0, len(options))
	for _, option := range options {
		ordinary = append(ordinary, optionAdapter[M]{option})
	}
	return RelationGroupRequest[M]{request: GeneratedGroupBy(model, ordinary...)}
}

type optionAdapter[M any] struct{ RelationGroupOption[M] }

func (value optionAdapter[M]) groupOption(model M) groupOptionValue[M] {
	return value.relationGroupOption(model)
}

// RelationGroupValue returns cell's value from row. The value is present or
// null, or unselected when cell belongs to another model, was not requested, or
// does not convert to V.
func RelationGroupValue[M, V any](row RelationGroupRow[M], cell RelationGroupCell[M, V]) ReadValue[V] {
	identity := cell.analyticsIdentity()
	if row.model != identity.model {
		return ReadValue[V]{}
	}
	return typedAnalyticsCell[V](row.cells[identity.key()])
}

func typedAnalyticsCell[V any](cell readCell) ReadValue[V] {
	if cell.state == ReadNull {
		return ReadValue[V]{state: ReadNull}
	}
	typed, ok := coerceReadValue[V](cell.value)
	if !ok {
		return ReadValue[V]{}
	}
	return ReadValue[V]{state: ReadPresent, value: typed}
}

// Runtime constructors are the representation-safe decoder handoff.
type RuntimeAnalyticsCell struct {
	key   string
	state ReadState
	value any
}

// RuntimePresentAnalyticsCell returns a cell holding value under key. It is
// called by the golem runtime; applications do not call it directly.
func RuntimePresentAnalyticsCell(key string, value any) RuntimeAnalyticsCell {
	return RuntimeAnalyticsCell{key: key, state: ReadPresent, value: value}
}

// RuntimeNullAnalyticsCell returns a null cell under key. It is called by the
// golem runtime; applications do not call it directly.
func RuntimeNullAnalyticsCell(key string) RuntimeAnalyticsCell {
	return RuntimeAnalyticsCell{key: key, state: ReadNull}
}

// RuntimeAggregateResult returns an AggregateResult for model holding cells. It
// is called by the golem runtime; applications do not call it directly.
func RuntimeAggregateResult[M any](model ModelID, cells ...RuntimeAnalyticsCell) AggregateResult[M] {
	return AggregateResult[M]{model: model, cells: runtimeAnalyticsCells(cells)}
}

// RuntimeGroupRow returns a GroupRow for model holding cells. It is called by
// the golem runtime; applications do not call it directly.
func RuntimeGroupRow[M any](model ModelID, cells ...RuntimeAnalyticsCell) GroupRow[M] {
	return GroupRow[M]{model: model, cells: runtimeAnalyticsCells(cells)}
}

// RuntimeRelationGroupRow returns a RelationGroupRow for model holding cells.
// It is called by the golem runtime; applications do not call it directly.
func RuntimeRelationGroupRow[M any](model ModelID, cells ...RuntimeAnalyticsCell) RelationGroupRow[M] {
	return RelationGroupRow[M]{model: model, cells: runtimeAnalyticsCells(cells)}
}
func runtimeAnalyticsCells(values []RuntimeAnalyticsCell) map[string]readCell {
	result := map[string]readCell{}
	for _, v := range values {
		result[v.key] = readCell{state: v.state, value: v.value}
	}
	return result
}

// AnalyticsOperation identifies the kind of request a FrozenAnalyticsRequest
// holds: an aggregate, a group request, or a relation group request.
type AnalyticsOperation uint8

const (
	AnalyticsAggregate AnalyticsOperation = iota + 1
	AnalyticsGroupBy
	AnalyticsRelationGroupBy
)

// FrozenAnalyticsTerm is the validated identity of a dimension or measure.
// Operator is zero for a dimension, Field is zero for a row count, and
// RelationName and RelationPath are set only for a relation dimension.
type FrozenAnalyticsTerm struct {
	Model        ModelID
	Field        FieldID
	Operator     AggregateOperator
	RelationName string
	RelationPath []RelationID
}

// RuntimeAnalyticsTermKey returns the key that identifies term's cell within an
// analytics result. It is called by the golem runtime; applications do not call
// it directly.
func RuntimeAnalyticsTermKey(term FrozenAnalyticsTerm) string {
	return aggregateIdentity{model: term.Model, field: term.Field, operator: term.Operator, relation: term.RelationName, path: term.RelationPath}.key()
}

// FrozenAnalyticsOrder is one validated ordering term of a group request.
type FrozenAnalyticsOrder struct {
	Term       FrozenAnalyticsTerm
	Descending bool
}

// FrozenGroupPredicate is one validated node of a group filter. A comparison
// node carries Term, Operator, Value and Mode; an And, Or or Not node carries
// Children.
type FrozenGroupPredicate struct {
	Kind     uint8
	Term     FrozenAnalyticsTerm
	Operator string
	Value    any
	Mode     FrozenComparisonMode
	Children []FrozenGroupPredicate
}

// FrozenAnalyticsRequest is the validated form of an aggregate, group or
// relation group request, produced by RuntimeFreezeAggregateRequest,
// RuntimeFreezeGroupRequest or RuntimeFreezeRelationGroupRequest.
type FrozenAnalyticsRequest struct {
	operation            AnalyticsOperation
	model                ModelID
	where                *FrozenPredicate
	dimensions, measures []FrozenAnalyticsTerm
	having               *FrozenGroupPredicate
	orders               []FrozenAnalyticsOrder
	take, skip           *int
}

// Operation returns the kind of request.
func (r FrozenAnalyticsRequest) Operation() AnalyticsOperation { return r.operation }

// ModelID returns the model the request reads.
func (r FrozenAnalyticsRequest) ModelID() ModelID { return r.model }

// Where returns the row filter and true, or false when the request has none.
func (r FrozenAnalyticsRequest) Where() (FrozenPredicate, bool) {
	if r.where == nil {
		return FrozenPredicate{}, false
	}
	return *r.where, true
}

// Dimensions returns a copy of the grouping dimensions in the order given. It
// is empty for an aggregate request.
func (r FrozenAnalyticsRequest) Dimensions() []FrozenAnalyticsTerm {
	return cloneFrozenAnalyticsTerms(r.dimensions)
}

// Measures returns a copy of the measures in the order given.
func (r FrozenAnalyticsRequest) Measures() []FrozenAnalyticsTerm {
	return cloneFrozenAnalyticsTerms(r.measures)
}

// Having returns a copy of the group filter and true, or false when the request
// has none.
func (r FrozenAnalyticsRequest) Having() (FrozenGroupPredicate, bool) {
	if r.having == nil {
		return FrozenGroupPredicate{}, false
	}
	return cloneFrozenGroupPredicate(*r.having), true
}

// OrderBy returns a copy of the ordering terms in the order given.
func (r FrozenAnalyticsRequest) OrderBy() []FrozenAnalyticsOrder {
	result := make([]FrozenAnalyticsOrder, len(r.orders))
	for index, order := range r.orders {
		result[index] = order
		result[index].Term = cloneFrozenAnalyticsTerm(order.Term)
	}
	return result
}

// Take returns the group limit and true, or false when none was set.
func (r FrozenAnalyticsRequest) Take() (int, bool) {
	if r.take == nil {
		return 0, false
	}
	return *r.take, true
}

// Skip returns the number of groups to skip and true, or false when none was
// set.
func (r FrozenAnalyticsRequest) Skip() (int, bool) {
	if r.skip == nil {
		return 0, false
	}
	return *r.skip, true
}

// RuntimeFreezeAggregateRequest validates request and returns its frozen form,
// failing with any error recorded while it was built. It is called by the golem
// runtime; applications do not call it directly.
func RuntimeFreezeAggregateRequest[M any](request AggregateRequest[M]) (FrozenAnalyticsRequest, error) {
	if request.err != nil {
		return FrozenAnalyticsRequest{}, request.err
	}
	result := FrozenAnalyticsRequest{operation: AnalyticsAggregate, model: request.model, measures: freezeAnalyticsTerms(request.measures)}
	if request.where != nil {
		value, err := request.where.freezeForModel(request.model)
		if err != nil {
			return FrozenAnalyticsRequest{}, err
		}
		result.where = &value
	}
	if err := validateFrozenAnalytics(result); err != nil {
		return FrozenAnalyticsRequest{}, err
	}
	return result, nil
}

// RuntimeFreezeGroupRequest validates request and returns its frozen form,
// failing with any error recorded while it was built. It is called by the golem
// runtime; applications do not call it directly.
func RuntimeFreezeGroupRequest[M any](request GroupRequest[M]) (FrozenAnalyticsRequest, error) {
	return freezeGroupRequest(request, AnalyticsGroupBy)
}

// RuntimeFreezeRelationGroupRequest validates request and returns its frozen
// form, failing with any error recorded while it was built. It is called by the
// golem runtime; applications do not call it directly.
func RuntimeFreezeRelationGroupRequest[M any](request RelationGroupRequest[M]) (FrozenAnalyticsRequest, error) {
	return freezeGroupRequest(request.request, AnalyticsRelationGroupBy)
}
func freezeGroupRequest[M any](request GroupRequest[M], operation AnalyticsOperation) (FrozenAnalyticsRequest, error) {
	if request.err != nil {
		return FrozenAnalyticsRequest{}, request.err
	}
	result := FrozenAnalyticsRequest{operation: operation, model: request.model, dimensions: freezeAnalyticsTerms(request.dimensions), measures: freezeAnalyticsTerms(request.measures), take: request.take, skip: request.skip}
	if request.where != nil {
		value, err := request.where.freezeForModel(request.model)
		if err != nil {
			return FrozenAnalyticsRequest{}, err
		}
		result.where = &value
	}
	if request.having != nil {
		value := freezeGroupPredicateTyped(*request.having)
		result.having = &value
	}
	for _, order := range request.orders {
		result.orders = append(result.orders, FrozenAnalyticsOrder{Term: freezeAnalyticsTerm(order.identity), Descending: order.descending})
	}
	if err := validateFrozenAnalytics(result); err != nil {
		return FrozenAnalyticsRequest{}, err
	}
	return result, nil
}
func freezeAnalyticsTerm(value aggregateIdentity) FrozenAnalyticsTerm {
	return FrozenAnalyticsTerm{Model: value.model, Field: value.field, Operator: value.operator, RelationName: value.relation, RelationPath: append([]RelationID(nil), value.path...)}
}
func freezeAnalyticsTerms(values []aggregateIdentity) []FrozenAnalyticsTerm {
	result := make([]FrozenAnalyticsTerm, len(values))
	for i, v := range values {
		result[i] = freezeAnalyticsTerm(v)
	}
	return result
}
func cloneFrozenAnalyticsTerm(value FrozenAnalyticsTerm) FrozenAnalyticsTerm {
	value.RelationPath = append([]RelationID(nil), value.RelationPath...)
	return value
}
func cloneFrozenAnalyticsTerms(values []FrozenAnalyticsTerm) []FrozenAnalyticsTerm {
	result := make([]FrozenAnalyticsTerm, len(values))
	for index, value := range values {
		result[index] = cloneFrozenAnalyticsTerm(value)
	}
	return result
}
func freezeGroupPredicateTyped[M any](value GroupPredicate[M]) FrozenGroupPredicate {
	result := FrozenGroupPredicate{Kind: uint8(value.kind), Term: freezeAnalyticsTerm(value.identity), Operator: value.operator, Value: value.value, Mode: value.mode}
	for _, child := range value.children {
		result.Children = append(result.Children, freezeGroupPredicateTyped(child))
	}
	return result
}
func cloneFrozenGroupPredicate(value FrozenGroupPredicate) FrozenGroupPredicate {
	result := value
	result.Term = cloneFrozenAnalyticsTerm(value.Term)
	result.Children = make([]FrozenGroupPredicate, len(value.Children))
	for i, c := range value.Children {
		result.Children[i] = cloneFrozenGroupPredicate(c)
	}
	return result
}
func validateFrozenAnalytics(value FrozenAnalyticsRequest) error {
	if value.model == (ModelID{}) {
		return fmt.Errorf("P6_ANALYTICS_MODEL: zero model identity")
	}
	switch value.operation {
	case AnalyticsAggregate:
		if len(value.dimensions) != 0 || len(value.measures) == 0 || value.having != nil || len(value.orders) != 0 || value.take != nil || value.skip != nil {
			return fmt.Errorf("P6_ANALYTICS_SHAPE: invalid aggregate request")
		}
	case AnalyticsGroupBy, AnalyticsRelationGroupBy:
		if len(value.dimensions) == 0 {
			return fmt.Errorf("P6_GROUP_DIMENSIONS: non-empty dimensions required")
		}
	default:
		return fmt.Errorf("P6_ANALYTICS_OPERATION: invalid operation")
	}
	if value.take != nil && *value.take == 0 {
		return fmt.Errorf("P6_GROUP_TAKE: zero take")
	}
	if value.skip != nil && *value.skip < 0 {
		return fmt.Errorf("P6_GROUP_SKIP: negative skip")
	}
	dimensions := map[string]bool{}
	seenRelation := false
	for _, term := range value.dimensions {
		if err := validateFrozenTerm(value.model, term, false); err != nil {
			return err
		}
		if term.Operator != 0 {
			return fmt.Errorf("P6_ANALYTICS_DIMENSION: dimension has an aggregate operator")
		}
		if value.operation == AnalyticsGroupBy && term.RelationName != "" {
			return fmt.Errorf("P6_ANALYTICS_RELATION: relation dimension in local group request")
		}
		seenRelation = seenRelation || term.RelationName != ""
		key := frozenTermKey(term)
		if dimensions[key] {
			return fmt.Errorf("P6_ANALYTICS_DUPLICATE: duplicate dimension")
		}
		dimensions[key] = true
	}
	if value.operation == AnalyticsRelationGroupBy && !seenRelation {
		return fmt.Errorf("P6_ANALYTICS_RELATION: relation group requires a relation dimension")
	}
	measures := map[string]bool{}
	for _, term := range value.measures {
		if err := validateFrozenTerm(value.model, term, true); err != nil {
			return err
		}
		key := frozenTermKey(term)
		if measures[key] {
			return fmt.Errorf("P6_ANALYTICS_DUPLICATE: duplicate measure")
		}
		measures[key] = true
	}
	if value.having != nil {
		if err := validateFrozenHaving(value.model, *value.having); err != nil {
			return err
		}
		var havingTerms []FrozenAnalyticsTerm
		collectFrozenHavingTerms(*value.having, &havingTerms)
		for _, term := range havingTerms {
			if term.Operator == 0 && !dimensions[frozenTermKey(term)] {
				return fmt.Errorf("P6_ANALYTICS_HAVING: dimension is not grouped")
			}
		}
	}
	orders := map[string]bool{}
	for _, order := range value.orders {
		if err := validateFrozenTerm(value.model, order.Term, order.Term.Operator != 0); err != nil {
			return err
		}
		key := frozenTermKey(order.Term)
		if orders[key] {
			return fmt.Errorf("P6_ANALYTICS_ORDER: duplicate order term")
		}
		orders[key] = true
		if order.Term.Operator == 0 && !dimensions[key] {
			return fmt.Errorf("P6_ANALYTICS_ORDER: ordered dimension is not grouped")
		}
	}
	return nil
}

func collectFrozenHavingTerms(value FrozenGroupPredicate, result *[]FrozenAnalyticsTerm) {
	if groupPredicateKind(value.Kind) == groupCompare {
		*result = append(*result, value.Term)
	}
	for _, child := range value.Children {
		collectFrozenHavingTerms(child, result)
	}
}

func validateFrozenTerm(model ModelID, term FrozenAnalyticsTerm, measure bool) error {
	if term.Model != model {
		return fmt.Errorf("P6_ANALYTICS_MODEL: foreign-model term")
	}
	if measure {
		if term.RelationName != "" {
			return fmt.Errorf("P6_ANALYTICS_RELATION: measures over related models are not supported")
		}
		if term.Operator < AggregateCountAll || term.Operator > AggregateMaximum {
			return fmt.Errorf("P6_ANALYTICS_MEASURE: invalid aggregate operator")
		}
		if term.Operator == AggregateCountAll {
			if term.Field != (FieldID{}) || term.RelationName != "" {
				return fmt.Errorf("P6_ANALYTICS_MEASURE: malformed count-all")
			}
			return nil
		}
	}
	if term.RelationName == "" && len(term.RelationPath) != 0 {
		return fmt.Errorf("P6_ANALYTICS_RELATION: local term carries a relation path")
	}
	if term.RelationName != "" {
		if len(term.RelationPath) == 0 {
			return fmt.Errorf("P6_ANALYTICS_RELATION: relation dimension has an empty path")
		}
		for _, relation := range term.RelationPath {
			if relation == (RelationID{}) {
				return fmt.Errorf("P6_ANALYTICS_RELATION: relation dimension has a zero path identity")
			}
		}
	}
	if term.Field == (FieldID{}) {
		return fmt.Errorf("P6_ANALYTICS_FIELD: zero field identity")
	}
	return nil
}

func validateFrozenHaving(model ModelID, value FrozenGroupPredicate) error {
	switch groupPredicateKind(value.Kind) {
	case groupCompare:
		if len(value.Children) != 0 {
			return fmt.Errorf("P6_ANALYTICS_HAVING: comparison cannot have children")
		}
		if err := validateFrozenTerm(model, value.Term, value.Term.Operator != 0); err != nil {
			return err
		}
		switch value.Operator {
		case "eq", "ne", "lt", "lte", "gt", "gte":
			if value.Value == nil {
				return fmt.Errorf("P6_ANALYTICS_HAVING: comparison value is nil")
			}
			if value.Mode != 0 && value.Mode != FrozenComparisonSensitive {
				return fmt.Errorf("P6_ANALYTICS_HAVING: ordered/equality comparison mode is invalid")
			}
		case "contains", "startsWith", "endsWith":
			if value.Value == nil || (value.Mode != FrozenComparisonSensitive && value.Mode != FrozenComparisonASCIIInsensitive) {
				return fmt.Errorf("P6_ANALYTICS_HAVING: text comparison value or mode is invalid")
			}
		case "isNull", "isNotNull":
		default:
			return fmt.Errorf("P6_ANALYTICS_HAVING: invalid operator")
		}
	case groupAnd, groupOr:
		if len(value.Children) == 0 {
			return fmt.Errorf("P6_ANALYTICS_HAVING: logical predicate has no children")
		}
		for _, child := range value.Children {
			if err := validateFrozenHaving(model, child); err != nil {
				return err
			}
		}
	case groupNot:
		if len(value.Children) != 1 {
			return fmt.Errorf("P6_ANALYTICS_HAVING: not requires one child")
		}
		return validateFrozenHaving(model, value.Children[0])
	default:
		return fmt.Errorf("P6_ANALYTICS_HAVING: invalid predicate kind")
	}
	return nil
}

func frozenTermKey(term FrozenAnalyticsTerm) string {
	return fmt.Sprintf("%x:%x:%d:%s:%s", term.Model, term.Field, term.Operator, term.RelationName, relationPathKey(term.RelationPath))
}

func relationPathKey(path []RelationID) string {
	if len(path) == 0 {
		return "-"
	}
	parts := make([]string, len(path))
	for index, relation := range path {
		parts[index] = fmt.Sprintf("%x", relation)
	}
	return strings.Join(parts, "/")
}
