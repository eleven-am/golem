package p6metrics

import (
	"time"

	golem "github.com/eleven-am/golem/go/golem"
)

// Status is the two-valued classification used to filter and group measurements.
type Status string

const (
	// StatusAlpha classifies a measurement in the alpha group.
	StatusAlpha Status = "alpha"
	// StatusOmega classifies a measurement in the omega group.
	StatusOmega Status = "omega"
)

func (Status) GolemEnum() golem.EnumSpec[Status] {
	return golem.DefineEnum(golem.EnumValue(StatusAlpha), golem.EnumValue(StatusOmega))
}

// Metric is a measurement record with values and dimensions used for counts, aggregates, and grouping.
type Metric struct {
	_ struct{} `golem:"model;id=p6metrics.Metric;table=p6_metrics;graphql=Metric"`

	// ID identifies the measurement record.
	ID golem.UUID `db:"id" golem:"id=p6metrics.Metric.ID;pk"`
	// Flag records the Boolean classification of the measurement.
	Flag bool `db:"flag"`
	// Small is the signed sixteen-bit measurement value.
	Small int16 `db:"small"`
	// Integer is the signed thirty-two-bit measurement value.
	Integer int32 `db:"integer_value"`
	// Big is the signed sixty-four-bit measurement value.
	Big int64 `db:"big_value"`
	// Float is the single-precision measurement value.
	Float float32 `db:"float_value"`
	// Double is the double-precision measurement value.
	Double float64 `db:"double_value"`
	// Amount is an exact decimal measurement with four fractional places.
	Amount golem.Decimal `db:"amount" golem:"type=decimal(18,4)"`
	// Label is the text used to identify a measurement group.
	Label string `db:"label" golem:"type=varchar(120)"`
	// Reference is a UUID stored as a grouping dimension.
	Reference golem.UUID `db:"reference"`
	// Day is the calendar date associated with the measurement.
	Day golem.Date `db:"day"`
	// Clock is the time of day associated with the measurement.
	Clock golem.Time `db:"clock"`
	// OccurredAt is the instant when the measurement was recorded.
	OccurredAt time.Time `db:"occurred_at"`
	// State is the status used to classify the measurement.
	State Status `db:"state"`
	// OptionalBig is a nullable signed sixty-four-bit measurement.
	OptionalBig golem.Null[int64] `db:"optional_big"`
	// OptionalAmount is a nullable exact decimal measurement.
	OptionalAmount golem.Null[golem.Decimal] `db:"optional_amount" golem:"type=decimal(18,4)"`
	// OptionalLabel is an additional text label that may be absent.
	OptionalLabel golem.Null[string] `db:"optional_label" golem:"type=varchar(120)"`
	// OptionalDay is an additional calendar date that may be absent.
	OptionalDay golem.Null[golem.Date] `db:"optional_day"`
	// OptionalClock is an additional time of day that may be absent.
	OptionalClock golem.Null[golem.Time] `db:"optional_clock"`
	// OptionalInstant is an additional timestamp that may be absent.
	OptionalInstant golem.Null[time.Time] `db:"optional_instant"`
	// CategoryID identifies the filing category when one has been assigned.
	CategoryID golem.Null[golem.UUID] `db:"category_id"`
	// Category is the optional category under which the measurement is filed.
	Category *Category `db:"-" golem:"relation=belongs_to;fields=category_id;references=id"`
}

func (Metric) GolemModel() golem.ModelSpec[Metric] {
	return golem.DefineModel(
		golem.ScopedReads[Metric](),
		golem.Analytics[Metric](
			golem.AnalyticsRelationDimensions(
				golem.NamedRelationDimension("categoryParentName", golem.Via(Metrics.Category, golem.Via(Categories.Parent, golem.DimensionField(Categories.Name)))),
			),
			golem.AnalyticsLimits[Metric](100, 10_000),
		),
		golem.GraphQL[Metric](golem.GraphQLOperations(golem.GraphQLCreate, golem.GraphQLAggregate, golem.GraphQLGroupBy)),
	)
}

// Category is a named grouping for measurements that can belong to a larger category.
type Category struct {
	_ struct{} `golem:"model;id=p6metrics.Category;table=p6_categories;graphql=Category"`

	// ID identifies the category.
	ID golem.UUID `db:"id" golem:"id=p6metrics.Category.ID;pk"`
	// Name is the label displayed for the category.
	Name string `db:"name" golem:"type=varchar(120)"`
	// ParentID identifies the enclosing category when present.
	ParentID golem.Null[golem.UUID] `db:"parent_id"`
	// Parent is the enclosing category, if any.
	Parent *Category `db:"-" golem:"relation=belongs_to;name=CategoryTree;fields=parent_id;references=id"`
	// Children lists categories immediately below this category.
	Children []Category `db:"-" golem:"relation=has_many;name=CategoryTree;fields=id;references=parent_id"`
	// Metrics lists measurements filed directly in this category.
	Metrics []Metric `db:"-" golem:"relation=has_many;fields=id;references=category_id"`
}

func (Category) GolemModel() golem.ModelSpec[Category] {
	return golem.DefineModel(golem.GraphQL[Category](golem.GraphQLOperations(golem.GraphQLCreate)))
}
