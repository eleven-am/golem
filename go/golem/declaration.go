// Package golem exposes compile-time declaration shells and generated-handle
// types. DefineSchema and model declaration calls are statically interpreted by
// the compiler; executing these functions does not construct a runtime schema.
package golem

import "time"

// Schema is the parameter of an application's schema root, func
// DefineSchema(schema *golem.Schema). The root's body may contain only direct
// calls to the golem schema declarations, such as SchemaName, Actor, Model,
// Providers and WithoutGraphQL, each passing the schema parameter. The golem
// compiler reads that body from source; a Schema value holds no state.
type Schema struct{ _ schemaMarker }
type schemaMarker struct{}

// Provider names a supported database provider in Providers and ForProvider.
// Only the SQLite and PostgreSQL constants are accepted.
type Provider string

const (
	// SQLite selects the SQLite provider.
	SQLite Provider = "sqlite"
	// PostgreSQL selects the PostgreSQL provider.
	PostgreSQL Provider = "postgresql"
)

// SchemaName declares the schema's name. It is required exactly once in
// DefineSchema, and the name must be a string literal matching
// [a-z][a-z0-9_]{0,62}; otherwise golem generate fails with a P1_SCHEMA_NAME_*
// diagnostic. The golem compiler reads the call from source; calling it has no
// run-time effect.
func SchemaName(_ *Schema, _ string) {}

// Actor registers A, a named exported type, as the schema's actor: the value
// golem resolves for each caller and passes to every model's DefinePolicy
// method. It is required exactly once in DefineSchema. The golem compiler reads
// the call from source; calling it has no run-time effect.
func Actor[A any](_ *Schema) {}

// Model registers M, a named exported model struct, with the schema. Call it
// once for each model in DefineSchema; at least one model is required and
// registering a model twice fails generation. The model's struct tags and its
// optional GolemModel method then declare its table, fields and options. The
// golem compiler reads the call from source; calling it has no run-time effect.
func Model[M any](_ *Schema) {}

// Providers declares the database providers the schema supports, golem.SQLite,
// golem.PostgreSQL or both, each listed once. It may be declared once in
// DefineSchema, with at least one provider. The golem compiler reads the call
// from source; calling it has no run-time effect.
func Providers(_ *Schema, _ ...Provider) {}

// WithoutGraphQL puts the schema in kernel mode: golem generate writes the
// model, binding, event and registry files and no GraphQL schema, GraphQL
// bindings or gqlgen package, and the generated App has no GraphQL method.
// Callers, transactions, hooks, events, the queue and both kinds of operation
// are unchanged. golem.Query and computed fields then fail generation with
// P5_GRAPHQL_DISABLED_EXTENSION, while golem.Mutation, graphql= tags and GraphQL
// options are still accepted. It may be declared once in DefineSchema. The golem
// compiler reads the call from source; calling it has no run-time effect.
func WithoutGraphQL(_ *Schema) {}

// NestedWriteLevel is how much of a related model GraphQL clients may write
// through one relation field of a parent's create and update inputs. It
// binds only generated GraphQL input; typed Go writes keep every nested
// action the relation's field modes allow.
type NestedWriteLevel string

const (
	// NestedNone offers clients no relation input for the field.
	NestedNone NestedWriteLevel = "none"
	// NestedConnect offers clients connect, plus disconnect and set where
	// the relation's shape allows them; a create input offers connect only.
	NestedConnect NestedWriteLevel = "connect"
	// NestedWrite offers clients every nested action the relation's shape
	// allows: create, connect-or-create, update, upsert and delete included.
	NestedWrite NestedWriteLevel = "write"
)

// NestedWrites sets the schema-wide nested write level of every relation field
// that neither a nested= tag nor GraphQLNestedWrites names. Without it a
// belongs_to field is NestedConnect and a has_one or has_many field is
// NestedNone. golem.NestedWrites(schema, golem.NestedWrite) restores the
// surface of releases before v0.12. It may be declared once in DefineSchema
// and takes one NestedWriteLevel constant. The golem compiler reads the call
// from source; calling it has no run-time effect.
func NestedWrites(_ *Schema, _ NestedWriteLevel) {}

// EmbeddingSpace declares one schema-wide embedding space with a string literal
// or a package-local string constant. Dimensions are frozen into reviewed
// provider migrations; runtime configuration must supply an embedding.Provider
// with the same dimensions.
func EmbeddingSpace(_ *Schema, _ string, _ uint16) {}

type (
	// Descriptor IDs are fixed-width values rather than string aliases. The
	// compiler IR owns hexadecimal serialization; generated Go emits array
	// literals and application code cannot inject arbitrary string keys.
	ModelID [16]byte
	// FieldID is the stable generated identity of one model field.
	FieldID [16]byte
	// RelationID is the stable generated identity of one relation.
	RelationID [16]byte
)

// ModelDescriptor is the immutable typed anchor emitted once for each model.
// It stores stable logical scan/write order, identity, and relation metadata;
// relation targets remain IDs and are resolved only after package registries
// are composed, so generated package initialization cannot form pointer cycles.
type ModelDescriptor[M any] struct {
	metadata   ModelMetadata
	generation SchemaDigest
	_          func() M
}

// GeneratedModelDescriptor builds the descriptor of model M from its identity
// and generated shape, without a generation stamp. It is the unstamped form of
// GeneratedStampedModelDescriptor, which generated code calls; applications do
// not call either directly.
func GeneratedModelDescriptor[M any](id ModelID, shape GeneratedModelShape) ModelDescriptor[M] {
	metadata := ModelMetadata{id: id, scanFields: append([]FieldID(nil), shape.scanFields...), writeFields: append([]FieldID(nil), shape.writeFields...), identities: cloneIdentities(shape.identities), relations: append([]RelationMetadata(nil), shape.relations...)}
	return ModelDescriptor[M]{metadata: metadata}
}

// GeneratedStampedModelDescriptor builds the descriptor of model M stamped with
// the schema generation digest. It is called by generated code; applications do
// not call it directly.
func GeneratedStampedModelDescriptor[M any](generation SchemaDigest, id ModelID, shape GeneratedModelShape) ModelDescriptor[M] {
	result := GeneratedModelDescriptor[M](id, shape)
	result.generation = generation
	return result
}

// Metadata returns a copy of the model's metadata: its identity, field order,
// identities and relations.
func (descriptor ModelDescriptor[M]) Metadata() ModelMetadata { return descriptor.metadata.clone() }

// GenerationDigest returns the schema generation digest stamped into the
// descriptor, or the zero digest when it is unstamped.
func (descriptor ModelDescriptor[M]) GenerationDigest() SchemaDigest { return descriptor.generation }

// UUID is a 16-byte universally unique identifier used as a model field type.
// Its byte layout is opaque to applications; use NewUUID and ParseUUID to
// create values. The runtime owns parsing and the database codecs.
type UUID [16]byte

// Decimal is a portable exact decimal: a coefficient scaled by 10^-scale, with
// at most 18 coefficient digits and 18 fractional digits. Build one with
// NewDecimal or ParseDecimal. The zero value is 0.
type Decimal struct {
	coefficient int64
	scale       uint8
}

// Date is a calendar date without a time zone, from 0001-01-01 to 9999-12-31.
// Build one with NewDate, ParseDate or DateFromTime. The zero value is not a
// valid date.
type Date struct {
	year  int16
	month uint8
	day   uint8
}

// Time is a time of day without a date or time zone, at microsecond precision,
// in [00:00:00, 24:00:00). Build one with NewTime or ParseTime. The zero value
// is midnight.
type Time struct {
	microseconds int64
}

// JSON is the Go type of a JSON model field. T documents the application's shape
// of the document; it is not used to decode it. Build a value with
// NewJSONDocument, which validates and canonicalizes the input, and read it with
// Bytes.
type JSON[T any] struct {
	raw         []byte
	typeWitness func() T
}

// List is the Go type of a scalar list model field with element type T, which
// must satisfy ListElement.
type List[T any] []T

// Null is the Go type of a nullable scalar model field. Valid reports whether
// Value is present; when Valid is false the field is null.
type Null[T any] struct {
	Value T
	Valid bool
}

// ModelSpec is the result of DefineModel, returned by a model's GolemModel
// method. It carries no data.
type ModelSpec[M any] struct{ _ func() M }

// EnumSpec is the result of DefineEnum, returned by an enum type's GolemEnum
// method. It carries no data.
type EnumSpec[E ~string] struct{ _ func() E }

// ModelOption is one declaration passed to DefineModel for model M, such as
// PrimaryKey, Index, Check, RelationOptions, GraphQL, Subscriptions or
// Analytics. Applications cannot implement it.
type ModelOption[M any] interface{ modelOption(M) }
type modelOption[M any] struct{ _ func() M }

func (modelOption[M]) modelOption(M) {}

// DefineModel declares model M's options. It is valid only as the single
// returned expression of the model's GolemModel method, whose signature must be
// func (M) GolemModel() golem.ModelSpec[M] with a value receiver, and each
// argument must be a direct call to a golem model-option constructor. golem
// generate reports a violation as a P1_METHOD_* diagnostic. A model without a
// GolemModel method has no options beyond its struct tags. The golem compiler
// reads the call from source; calling it has no run-time effect.
func DefineModel[M any](_ ...ModelOption[M]) ModelSpec[M] { return ModelSpec[M]{} }

// SemanticIndex declares a named semantic projection over ordered text fields.
// The embedding space is declared once in DefineSchema. Golem owns projection
// storage, refresh, similarity queries, and authorization.
func SemanticIndex[M any](_, _ string, _ ...Column[M]) ModelOption[M] { return modelOption[M]{} }

// TextFoldingMode selects portable full-text normalization.
type TextFoldingMode string

const (
	// FoldDiacritics makes accented and unaccented forms match. SQLite writers
	// must use a connection opened by Golem's SQLite provider so its deterministic
	// folding function is available to the database-owned maintenance triggers.
	FoldDiacritics TextFoldingMode = "diacritics"
	// FoldNone preserves diacritics while tokenizing text.
	FoldNone TextFoldingMode = "none"
)

// TextRankingMode selects how a full-text index ranks matching rows.
type TextRankingMode string

const (
	// RankBM25 selects the provider's opt-in statistical relevance ranking.
	RankBM25 TextRankingMode = "bm25"
)

// FullTextOption configures one full-text index.
type FullTextOption interface{ fullTextOption() }
type fullTextOption struct{}

// FullTextFieldOption is a model-bound full-text field declaration.
type FullTextFieldOption[M any] struct{ _ [0]*M }

func (fullTextOption) fullTextOption()         {}
func (FullTextFieldOption[M]) fullTextOption() {}

// FullTextIndex declares a transactionally maintained ranked text index.
func FullTextIndex[M any](_ string, _ FullTextFieldOption[M], _ ...FullTextOption) ModelOption[M] {
	return modelOption[M]{}
}

// FullTextField adds one local String field with a positive ranking weight.
func FullTextField[M any](_ Column[M], _ float64) FullTextFieldOption[M] {
	return FullTextFieldOption[M]{}
}

// TextFolding selects the index's portable normalization mode.
func TextFolding(_ TextFoldingMode) FullTextOption {
	return fullTextOption{}
}

// TextRanking selects the index's ranking algorithm.
func TextRanking(_ TextRankingMode) FullTextOption {
	return fullTextOption{}
}

// TextPrefix enables prefix indexes for the declared token lengths.
func TextPrefix(_ ...uint8) FullTextOption {
	return fullTextOption{}
}

// GraphQLOperation names one generated GraphQL root of a model, for
// GraphQLOperations. A model that does not declare GraphQLOperations gets
// findOne, findMany, create, update, upsert, delete, updateMany and deleteMany.
// The aggregate, groupBy and relationGroupBy roots are enabled only by listing
// them, and require Analytics.
type GraphQLOperation string

const (
	// GraphQLFindOne is the query root that reads one row by a unique selector.
	GraphQLFindOne GraphQLOperation = "findOne"
	// GraphQLFindMany is the query root that lists rows.
	GraphQLFindMany GraphQLOperation = "findMany"
	// GraphQLCreate is the mutation root that creates one row.
	GraphQLCreate GraphQLOperation = "create"
	// GraphQLUpdate is the mutation root that updates one row.
	GraphQLUpdate GraphQLOperation = "update"
	// GraphQLUpsert is the mutation root that updates one row or creates it.
	GraphQLUpsert GraphQLOperation = "upsert"
	// GraphQLDelete is the mutation root that deletes one row.
	GraphQLDelete GraphQLOperation = "delete"
	// GraphQLUpdateMany is the mutation root that updates every matching row.
	GraphQLUpdateMany GraphQLOperation = "updateMany"
	// GraphQLDeleteMany is the mutation root that deletes every matching row.
	GraphQLDeleteMany GraphQLOperation = "deleteMany"
	// GraphQLAggregate is the analytics query root that aggregates rows. It
	// requires Analytics.
	GraphQLAggregate GraphQLOperation = "aggregate"
	// GraphQLGroupBy is the analytics query root that groups rows by local
	// fields. It requires Analytics.
	GraphQLGroupBy GraphQLOperation = "groupBy"
	// GraphQLRelationGroupBy is the analytics query root that groups rows by
	// relation dimensions. It requires Analytics with at least one
	// AnalyticsRelationDimensions entry.
	GraphQLRelationGroupBy GraphQLOperation = "relationGroupBy"
)

// GraphQLRootNames renames a model's GraphQL roots through GraphQLRoots. It must
// be written as a keyed literal of constant strings; an empty field keeps the
// default name. For a model whose GraphQL name is Note and plural Notes the
// defaults are note, notes, createNote, updateNote, upsertNote, deleteNote,
// updateManyNotes, deleteManyNotes, aggregateNotes, groupByNotes and
// relationGroupByNotes, and Events, the subscription root, defaults to
// noteEvents.
type GraphQLRootNames struct {
	FindOne         string
	FindMany        string
	Create          string
	Update          string
	Upsert          string
	Delete          string
	UpdateMany      string
	DeleteMany      string
	Aggregate       string
	GroupBy         string
	RelationGroupBy string
	Events          string
}

// Analytics declarations are compile-time-only shells. Their closed generic
// types let the compiler reject foreign-model fields before interpretation.
type AnalyticsOption[M any] interface{ analyticsOption(M) }
type analyticsOption[M any] struct{ _ func() M }

func (analyticsOption[M]) analyticsOption(M) {}

// RelationDimensionSpec is one named relation dimension of model M, built by
// NamedRelationDimension for AnalyticsRelationDimensions.
type RelationDimensionSpec[M any] struct{ _ func() M }

// RelationDimensionPath is a path from model M through forward to-one relations
// to a field of value type V, built by Via and DimensionField.
type RelationDimensionPath[M any, V any] struct{ _ func(M) V }

// Analytics declares model M's analytics contract, which the aggregate, groupBy
// and relationGroupBy GraphQL roots require. Its options restrict the dimension
// and measure fields, add relation dimensions and set group limits; each may
// appear once. Without AnalyticsLimits, GraphQL grouping returns at most 100
// groups and relation grouping inspects at most 10,000 intermediate groups.
// Analytics may be declared once in DefineModel and cannot be inside
// ForProvider. The golem compiler reads the call from source; calling it has no
// run-time effect.
func Analytics[M any](_ ...AnalyticsOption[M]) ModelOption[M] { return modelOption[M]{} }

// AnalyticsDimensions lists the fields of M that analytics may group by. Each
// must be a field handle of M, named once, that is not bytes, JSON or a scalar
// list. Enabling groupBy with an explicit empty list fails generation.
func AnalyticsDimensions[M any](_ ...Column[M]) AnalyticsOption[M] { return analyticsOption[M]{} }

// AnalyticsMeasures lists the fields of M that analytics may aggregate. Each
// must be a field handle of M, named once, that is not bytes, JSON or a scalar
// list. Enabling an analytics root with an explicit empty list fails generation.
func AnalyticsMeasures[M any](_ ...Column[M]) AnalyticsOption[M] { return analyticsOption[M]{} }

// AnalyticsRelationDimensions adds named dimensions read through forward to-one
// relations, which the relationGroupBy root requires. Every relation dimension
// of a model must follow the same relation path.
func AnalyticsRelationDimensions[M any](_ ...RelationDimensionSpec[M]) AnalyticsOption[M] {
	return analyticsOption[M]{}
}

// NamedRelationDimension names one relation dimension. The name must be a
// constant string that starts with a lowercase letter, contains only letters,
// digits and underscores, and is unique in the model. The path must start at M.
func NamedRelationDimension[M, V any](_ string, _ RelationDimensionPath[M, V]) RelationDimensionSpec[M] {
	return RelationDimensionSpec[M]{}
}

// DimensionField ends a relation dimension path at a field of the path's current
// model.
func DimensionField[M, V any](_ ScalarColumn[M, V]) RelationDimensionPath[M, V] {
	return RelationDimensionPath[M, V]{}
}

// Via extends a relation dimension path by one forward to-one relation of M,
// continuing the path at the relation's target R.
func Via[M, R, V any](_ ToOneRelation[M, R], _ RelationDimensionPath[R, V]) RelationDimensionPath[M, V] {
	return RelationDimensionPath[M, V]{}
}

// AnalyticsLimits sets the model's two analytics limits, both positive integer
// constants: the most groups a GraphQL groupBy or relationGroupBy returns
// (default 100, at most 10,000), and the most intermediate groups a relation
// grouping may inspect (default 10,000, at most 1,000,000).
func AnalyticsLimits[M any](_, _ int) AnalyticsOption[M] { return analyticsOption[M]{} }

// ScopedReads enables typed scoped reads rooted at model M: the generated model
// namespace gains a Scope method returning golem.Scope[M], and a scoped query
// rooted at a model without this declaration is refused. It takes no arguments
// and cannot be inside ForProvider. The golem compiler reads the call from
// source; calling it has no run-time effect.
func ScopedReads[M any]() ModelOption[M] { return modelOption[M]{} }

// GraphQLOption is one option of GraphQL, built by GraphQLOperations,
// GraphQLPlural, GraphQLRoots, GraphQLPageSizes, GraphQLHidden,
// GraphQLWithoutIndexSearch, GraphQLHookOwned or GraphQLNestedWrites.
type GraphQLOption struct{ _ graphqlOptionMarker }
type graphqlOptionMarker struct{}

func (GraphQLOption) transportOption() {}

// GraphQL customizes model M's generated GraphQL contract. Each option may
// appear once, GraphQL may be declared once per model, and it cannot be inside
// ForProvider. A model without it gets the default roots, root names and page
// sizes. It is still accepted under WithoutGraphQL. The golem compiler reads the
// call from source; calling it has no run-time effect.
func GraphQL[M any](_ ...GraphQLOption) ModelOption[M] { return modelOption[M]{} }

// GraphQLOperations replaces the model's generated GraphQL roots with exactly
// the listed operations, each a GraphQLOperation constant named once. With no
// arguments the model gets no roots. The default, when the option is absent, is
// findOne, findMany, create, update, upsert, delete, updateMany and deleteMany.
func GraphQLOperations(_ ...GraphQLOperation) GraphQLOption { return GraphQLOption{} }

// GraphQLPlural sets the plural of the model's GraphQL name, used by the
// findMany root and the many-row root names, instead of golem's English
// pluralization rule. It takes one constant string that must be a legal GraphQL
// name.
func GraphQLPlural(_ string) GraphQLOption { return GraphQLOption{} }

// GraphQLRoots renames individual GraphQL roots of the model; see
// GraphQLRootNames for the defaults. It takes one keyed GraphQLRootNames
// literal, applied after GraphQLPlural.
func GraphQLRoots(_ GraphQLRootNames) GraphQLOption { return GraphQLOption{} }

// GraphQLPageSizes sets the model's default and maximum GraphQL page size: the
// value a take argument defaults to and its ceiling. They default to 50 and 500,
// must be positive integer constants, and the default may not exceed the
// maximum, or generation fails with P5_GRAPHQL_PAGE_LIMIT.
func GraphQLPageSizes(_, _ int) GraphQLOption { return GraphQLOption{} }

// GraphQLHidden keeps the model out of GraphQL: it has no roots and GraphQL
// never exposes it. It may still declare Subscriptions.
func GraphQLHidden() GraphQLOption { return GraphQLOption{} }

// GraphQLWithoutIndexSearch removes the model's generated full-text and semantic
// search GraphQL roots, for when a custom operation owns the public search. The
// indexes and their typed Go search methods remain. Changing it needs
// regeneration, not a migration.
func GraphQLWithoutIndexSearch() GraphQLOption { return GraphQLOption{} }

// GraphQLHookOwned omits the named scalar fields from GraphQL create inputs.
// They remain ordinary typed programmatic create fields so a recognized
// BeforeCreate hook can populate them with SetCreate before mutation planning.
// When a named field participates in a canonical belongs-to key, the complete
// non-null key must be hook-owned and that relation is omitted from create
// inputs too.
func GraphQLHookOwned[M any](_ ...Column[M]) GraphQLOption { return GraphQLOption{} }

// GraphQLNestedWrites sets the nested write level of every relation field of
// the model that no nested= tag names, overriding the schema-wide NestedWrites
// level and the defaults. It takes one NestedWriteLevel constant. The level
// decides what the model's own create and update inputs offer through its
// relation fields, not what other models offer when writing it.
func GraphQLNestedWrites(_ NestedWriteLevel) GraphQLOption { return GraphQLOption{} }

// Subscriptions opts one model into durable event capture, generated typed
// events, and its GraphQL subscription root. It is a compile-time declaration;
// models that omit it remain subscription-disabled.
func Subscriptions[M any](_ ...SubscriptionOption[M]) ModelOption[M] { return modelOption[M]{} }

// SubscriptionOption is one option of Subscriptions: DeleteSnapshot,
// EventPayloadName, ScopeTemplate or FactTemplate.
type SubscriptionOption[M any] interface{ subscriptionOption(M) }
type subscriptionOption[M any] struct{ _ func() M }

func (subscriptionOption[M]) subscriptionOption(M) {}

// DeleteSnapshot sets the scalar fields of M stored with each update and delete
// event, alongside the primary key and the foreign keys of the model's forward
// to-one relations, which are always stored. Without it the snapshot holds every
// bounded scalar: booleans, numbers, decimals, dates, times, datetimes, UUIDs,
// enums and strings of at most 1,024 characters. A read rule or event filter
// that tests a field outside the snapshot cannot decide a delete, and ends that
// subscriber's stream with RESYNC. Each argument must be a field handle of M,
// named once, and DeleteSnapshot may appear once in Subscriptions. The golem
// compiler reads the call from source; calling it has no run-time effect.
func DeleteSnapshot[M any](_ ...Column[M]) SubscriptionOption[M] { return subscriptionOption[M]{} }

// EventPayloadName overrides the generated GraphQL and Go event payload type
// name for M. Use an exported ASCII identifier such as "CalendarChange" when
// the default name collides with another type. The subscription root, event
// identity, and durable event schema remain unchanged.
func EventPayloadName[M any](_ string) SubscriptionOption[M] { return subscriptionOption[M]{} }

// ScopeTemplate declares a parameterized positive policy domain. The compiler
// interprets the function's single predicate expression without executing it.
// Its argument must be a named struct; direct argument fields supply typed
// parameters. Capture paths and generated bindings share this expression.
// Related scopes remain unavailable until historical evidence is supported.
func ScopeTemplate[M, A any](_ string, _ func(A) Predicate[M]) SubscriptionOption[M] {
	return subscriptionOption[M]{}
}

// FactTemplate declares a static physical predicate and its named authority
// scope. Code generation produces a BoundFact for Rules.BindFact. The compiler
// interprets this function; runtime policy construction never executes it.
func FactTemplate[M, A any](_ string, _ string, _ func(A) Predicate[M]) SubscriptionOption[M] {
	return subscriptionOption[M]{}
}

// EnumValueOption is one option of EnumValue, built by GraphQLValue.
type EnumValueOption struct{ _ enumValueOptionMarker }
type enumValueOptionMarker struct{}

// EnumValueSpec is one enum value declared by EnumValue for DefineEnum.
type EnumValueSpec[E ~string] struct{ _ func() E }

// GraphQLValue sets the GraphQL name of an enum value.
func GraphQLValue(_ string) EnumValueOption { return EnumValueOption{} }

// EnumValue declares one value of enum type E, normally one of E's constants,
// for DefineEnum.
func EnumValue[E ~string](_ E, _ ...EnumValueOption) EnumValueSpec[E] { return EnumValueSpec[E]{} }

// DefineEnum declares the values of the string enum type E. It is returned by
// E's GolemEnum method, func (E) GolemEnum() golem.EnumSpec[E]. A model field of
// type E stores text, and migrations add a check constraint that admits only the
// declared values. The golem compiler reads the call from source; calling it has
// no run-time effect.
func DefineEnum[E ~string](_ ...EnumValueSpec[E]) EnumSpec[E] {
	return EnumSpec[E]{}
}

// ReferentialAction is the database action taken on dependent rows when their
// parent row is deleted or its referenced key is updated. Set it with
// RelationOptions(...).OnDelete and OnUpdate.
type ReferentialAction string

const (
	// NoAction is the SQL NO ACTION rule: a parent change that would leave
	// dependents referring to it fails.
	NoAction ReferentialAction = "noAction"
	// Restrict is the SQL RESTRICT rule: a parent change that would leave
	// dependents referring to it fails.
	Restrict ReferentialAction = "restrict"
	// Cascade deletes the dependents with their parent, or updates their foreign
	// keys with the parent's key. Permission to delete the parent covers every
	// row the cascade removes, including rows owned by others and rows the
	// caller cannot read; each removed row emits a deleted event, and a delete
	// whose cascade would touch more rows than MutationLimits.MaxTouchedRows is
	// refused.
	Cascade ReferentialAction = "cascade"
	// SetNull clears the dependents' foreign keys without checking a policy on
	// those rows; each cleared row emits an updated event.
	SetNull ReferentialAction = "setNull"
	// SetDefault resets the dependents' foreign keys to their column defaults.
	SetDefault ReferentialAction = "setDefault"
)

// GeneratedStorage selects how a Generated column is stored.
type GeneratedStorage string

const (
	// Stored computes the value when the row is written and stores it.
	Stored GeneratedStorage = "stored"
	// Virtual computes the value when it is read and does not store it.
	Virtual GeneratedStorage = "virtual"
)

// Predicate is an immutable, model-typed policy expression. Its representation
// remains private; only generated handles and the closed combinators below can
// construct nodes.
type Predicate[M any] struct {
	node *predicateNode
	_    func() M
}

// All returns the predicate that matches every row of M.
func All[M any]() Predicate[M] { return predicateConstant[M](true) }

// None returns the predicate that matches no row of M.
func None[M any]() Predicate[M] { return predicateConstant[M](false) }

// And returns a predicate matching the rows that every one of values matches.
func And[M any](values ...Predicate[M]) Predicate[M] {
	return predicateLogical(frozenOperatorAnd, values)
}

// Or returns a predicate matching the rows that at least one of values matches.
func Or[M any](values ...Predicate[M]) Predicate[M] {
	return predicateLogical(frozenOperatorOr, values)
}

// Not returns a predicate matching the rows that value does not match.
func Not[M any](value Predicate[M]) Predicate[M] { return predicateNot(value) }

// And returns a predicate matching the rows that value and every one of more
// match.
func (value Predicate[M]) And(more ...Predicate[M]) Predicate[M] {
	return And(append([]Predicate[M]{value}, more...)...)
}

// Or returns a predicate matching the rows that value or any one of more
// matches.
func (value Predicate[M]) Or(more ...Predicate[M]) Predicate[M] {
	return Or(append([]Predicate[M]{value}, more...)...)
}

// Not returns a predicate matching the rows that value does not match.
func (value Predicate[M]) Not() Predicate[M] { return Not(value) }

// SchemaExpr is a schema-time expression over model M's own fields with value
// type V, used by Check, Generated, IndexExpr and IndexSpec.Where. Build one
// from a generated field handle's Expr method, SchemaValueOf, or functions such
// as Lower and Coalesce. The golem compiler reads it from source; it carries no
// data and is distinct from Predicate, which policies and queries evaluate.
type SchemaExpr[M any, V any] struct{ _ func(M) V }

// SchemaPredicate is a schema-time condition over model M's own fields, used by
// Check and IndexSpec.Where and combined with And, Or and Not. Its comparisons
// accept only literals and typed constants. It is read from source by the
// compiler and carries no data.
type SchemaPredicate[M any] struct{ _ func() M }

// SchemaValue is sealed to generated scalar handles and schema expressions.
// It lets closed functions such as Lower accept either without accepting raw
// strings, SQL, callbacks, or arbitrary application values.
type SchemaValue[M any, V any] interface{ schemaValue(M, V) }

func (SchemaExpr[M, V]) schemaValue(M, V) {}

// Eq returns a condition that the expression equals the constant.
func (SchemaExpr[M, V]) Eq(_ V) SchemaPredicate[M] { return SchemaPredicate[M]{} }

// Ne returns a condition that the expression does not equal the constant.
func (SchemaExpr[M, V]) Ne(_ V) SchemaPredicate[M] { return SchemaPredicate[M]{} }

// LT returns a condition that the expression is less than the constant.
func (SchemaExpr[M, V]) LT(_ V) SchemaPredicate[M] { return SchemaPredicate[M]{} }

// LTE returns a condition that the expression is at most the constant.
func (SchemaExpr[M, V]) LTE(_ V) SchemaPredicate[M] { return SchemaPredicate[M]{} }

// GT returns a condition that the expression is greater than the constant.
func (SchemaExpr[M, V]) GT(_ V) SchemaPredicate[M] { return SchemaPredicate[M]{} }

// GTE returns a condition that the expression is at least the constant.
func (SchemaExpr[M, V]) GTE(_ V) SchemaPredicate[M] { return SchemaPredicate[M]{} }

// IsNull returns a condition that the expression is null.
func (SchemaExpr[M, V]) IsNull() SchemaPredicate[M] { return SchemaPredicate[M]{} }

// IsNotNull returns a condition that the expression is not null.
func (SchemaExpr[M, V]) IsNotNull() SchemaPredicate[M] { return SchemaPredicate[M]{} }

// Add returns the expression plus the operand.
func (SchemaExpr[M, V]) Add(_ SchemaValue[M, V]) SchemaExpr[M, V] { return SchemaExpr[M, V]{} }

// Sub returns the expression minus the operand.
func (SchemaExpr[M, V]) Sub(_ SchemaValue[M, V]) SchemaExpr[M, V] { return SchemaExpr[M, V]{} }

// Mul returns the expression multiplied by the operand.
func (SchemaExpr[M, V]) Mul(_ SchemaValue[M, V]) SchemaExpr[M, V] { return SchemaExpr[M, V]{} }

// Div returns the expression divided by the operand.
func (SchemaExpr[M, V]) Div(_ SchemaValue[M, V]) SchemaExpr[M, V] { return SchemaExpr[M, V]{} }

// Mod returns the remainder of the expression divided by the operand.
func (SchemaExpr[M, V]) Mod(_ SchemaValue[M, V]) SchemaExpr[M, V] { return SchemaExpr[M, V]{} }

// Or returns a condition that holds when either condition holds.
func (SchemaPredicate[M]) Or(_ SchemaPredicate[M]) SchemaPredicate[M] { return SchemaPredicate[M]{} }

// And returns a condition that holds when both conditions hold.
func (SchemaPredicate[M]) And(_ SchemaPredicate[M]) SchemaPredicate[M] { return SchemaPredicate[M]{} }

// Not returns the negation of the condition.
func (SchemaPredicate[M]) Not() SchemaPredicate[M] { return SchemaPredicate[M]{} }

// SchemaCast is a supported conversion from From to To for Cast. The package
// variables Int16ToInt32, Int16ToInt64, Int32ToInt64 and Int64ToString are its
// only values.
type SchemaCast[From any, To any] struct{ _ func(From) To }

var (
	Int16ToInt32  SchemaCast[int16, int32]
	Int16ToInt64  SchemaCast[int16, int64]
	Int32ToInt64  SchemaCast[int32, int64]
	Int64ToString SchemaCast[int64, string]
)

// SchemaValueOf turns a literal or typed constant into a schema expression.
func SchemaValueOf[M any, V any](_ V) SchemaExpr[M, V] { return SchemaExpr[M, V]{} }

// Lower returns the lower-case form of a text value.
func Lower[M any, V ~string](_ SchemaValue[M, V]) SchemaExpr[M, V] { return SchemaExpr[M, V]{} }

// Upper returns the upper-case form of a text value.
func Upper[M any, V ~string](_ SchemaValue[M, V]) SchemaExpr[M, V] { return SchemaExpr[M, V]{} }

// Length returns the length of a text or bytes value as an int64 expression.
func Length[M any, V ~string | ~[]byte](_ SchemaValue[M, V]) SchemaExpr[M, int64] {
	return SchemaExpr[M, int64]{}
}

// Coalesce returns the first of values that is not null.
func Coalesce[M any, V any](_ ...SchemaValue[M, V]) SchemaExpr[M, V] {
	return SchemaExpr[M, V]{}
}

// Cast converts value to another type with one of the SchemaCast variables.
func Cast[M any, From any, To any](_ SchemaValue[M, From], _ SchemaCast[From, To]) SchemaExpr[M, To] {
	return SchemaExpr[M, To]{}
}

// Field is the sealed identity shared by every generated scalar and relation
// handle. Application packages may accept Field[M] values, but cannot invent
// them because both methods are unexported.
type Field[M any] interface {
	fieldModel(M)
	fieldIdentity() FieldID
	fieldGeneration() SchemaDigest
}

// FieldIdentity reports the stable generated identity of a sealed field handle.
//
// It is the single read-only bridge that lets a separate package name a field
// the application already declared. It is not a constructor: it cannot mint an
// identity, look one up by name, reach a field of another model, or grant any
// read, write, or policy capability. The only handles it can answer for are the
// generated ones the application itself exposes.
//
// The second result is false for a nil, zero, or otherwise malformed handle,
// and the returned identity is then the zero FieldID.
func FieldIdentity[M any](field Field[M]) (identity FieldID, ok bool) {
	defer func() {
		if recover() != nil {
			identity, ok = FieldID{}, false
		}
	}()
	if field == nil {
		return FieldID{}, false
	}
	value := field.fieldIdentity()
	if value == (FieldID{}) {
		return FieldID{}, false
	}
	return value, true
}

// FieldGenerationDigest reports the schema generation digest stamped into a
// generated field handle. The second result is false for a nil, zero, unstamped
// or otherwise malformed handle, and the returned digest is then the zero
// SchemaDigest.
func FieldGenerationDigest[M any](field Field[M]) (generation SchemaDigest, ok bool) {
	defer func() {
		if recover() != nil {
			generation, ok = SchemaDigest{}, false
		}
	}()
	if field == nil {
		return SchemaDigest{}, false
	}
	generation = field.fieldGeneration()
	if generation == (SchemaDigest{}) {
		return SchemaDigest{}, false
	}
	return generation, true
}

// Column is a generated field handle of model M that has its own column: a
// scalar, list, bytes or JSON field. Relation handles are Fields but not
// Columns. Applications cannot implement it.
type Column[M any] interface {
	Field[M]
	columnModel(M)
}

// ScalarColumn is sealed to generated scalar, list, bytes, and opaque field
// handles. The value type is retained for schema expressions and later typed
// operation payloads without reflection.
type ScalarColumn[M any, V any] interface {
	Column[M]
	schemaValue(M, V)
	Expr() SchemaExpr[M, V]
}

type fieldCore[M any, V any] struct {
	id         FieldID
	generation SchemaDigest
	_          func(M) V
}

func (fieldCore[M, V]) columnModel(M)                       {}
func (fieldCore[M, V]) fieldModel(M)                        {}
func (field fieldCore[M, V]) fieldIdentity() FieldID        { return field.id }
func (field fieldCore[M, V]) fieldGeneration() SchemaDigest { return field.generation }
func (fieldCore[M, V]) schemaValue(M, V)                    {}
func (fieldCore[M, V]) Expr() SchemaExpr[M, V]              { return SchemaExpr[M, V]{} }
func (field fieldCore[M, V]) readSelection(M) readSelectionNode {
	return readSelectionNode{kind: readSelectionScalar, field: field.id}
}

// EqualValue is the closed portable V1 operand set for equality and membership.
// Bytes and scalar lists have distinct handles because slices are not scalar
// values and require different operator semantics.
type EqualValue interface {
	~bool | ~int16 | ~int32 | ~int64 | ~float32 | ~float64 | ~string |
		UUID | Decimal | Date | Time | time.Time
}

// OrderedValue is the portable V1 operand set with a total provider-neutral
// ordering. Boolean and UUID fields are deliberately excluded.
type OrderedValue interface {
	~int16 | ~int32 | ~int64 | ~float32 | ~float64 | ~string |
		Decimal | Date | Time | time.Time
}

// ListElement is the set of element types a scalar list field may hold.
type ListElement interface {
	~bool | ~int16 | ~int32 | ~int64 | ~float32 | ~float64 | ~string |
		UUID | Decimal | Date | Time | time.Time
}

// EqualField is the generated handle of a boolean, UUID or enum field of model
// M, with equality, membership and ordering terms.
type EqualField[M any, V EqualValue] struct{ fieldCore[M, V] }

// GeneratedEqualField builds an unstamped EqualField handle for an equality
// field from its field identity. It is the unstamped form of
// GeneratedStampedEqualField, which generated code calls; applications do not
// call either directly.
func GeneratedEqualField[M any, V EqualValue](id FieldID) EqualField[M, V] {
	return EqualField[M, V]{fieldCore: fieldCore[M, V]{id: id}}
}

// GeneratedStampedEqualField builds a EqualField handle stamped with the schema
// generation digest. It is called by generated code; applications do not call it
// directly.
func GeneratedStampedEqualField[M any, V EqualValue](generation SchemaDigest, id FieldID) EqualField[M, V] {
	return EqualField[M, V]{fieldCore: fieldCore[M, V]{id: id, generation: generation}}
}

// Eq returns a predicate matching rows whose field equals value.
func (field EqualField[M, V]) Eq(value V) Predicate[M] {
	return predicateScalar[M](field.fieldIdentity(), frozenOperatorEq, scalarOperand(value))
}

// Ne returns a predicate matching rows whose field does not equal value.
func (field EqualField[M, V]) Ne(value V) Predicate[M] {
	return predicateScalar[M](field.fieldIdentity(), frozenOperatorNe, scalarOperand(value))
}

// In returns a predicate matching rows whose field equals one of values.
func (field EqualField[M, V]) In(values ...V) Predicate[M] {
	return predicateScalar[M](field.fieldIdentity(), frozenOperatorIn, scalarOperands(values))
}

// NotIn returns a predicate matching rows whose field equals none of values.
func (field EqualField[M, V]) NotIn(values ...V) Predicate[M] {
	return predicateScalar[M](field.fieldIdentity(), frozenOperatorNotIn, scalarOperands(values))
}

// Asc returns an order term sorting by the field in ascending order.
func (field EqualField[M, V]) Asc() OrderTerm[M] {
	return orderTerm[M](field.fieldIdentity(), SortAscending)
}

// Desc returns an order term sorting by the field in descending order.
func (field EqualField[M, V]) Desc() OrderTerm[M] {
	return orderTerm[M](field.fieldIdentity(), SortDescending)
}

// OrderedField is the generated handle of a numeric, decimal, date, time or
// datetime field of model M. It adds range comparisons to EqualField.
type OrderedField[M any, V OrderedValue] struct{ EqualField[M, V] }

// GeneratedOrderedField builds an unstamped OrderedField handle for an ordered
// field from its field identity. It is the unstamped form of
// GeneratedStampedOrderedField, which generated code calls; applications do not
// call either directly.
func GeneratedOrderedField[M any, V OrderedValue](id FieldID) OrderedField[M, V] {
	return OrderedField[M, V]{EqualField: GeneratedEqualField[M, V](id)}
}

// GeneratedStampedOrderedField builds a OrderedField handle stamped with the
// schema generation digest. It is called by generated code; applications do not
// call it directly.
func GeneratedStampedOrderedField[M any, V OrderedValue](generation SchemaDigest, id FieldID) OrderedField[M, V] {
	return OrderedField[M, V]{EqualField: GeneratedStampedEqualField[M, V](generation, id)}
}

// LT returns a predicate matching rows whose field is less than value.
func (field OrderedField[M, V]) LT(value V) Predicate[M] {
	return predicateScalar[M](field.fieldIdentity(), frozenOperatorLT, scalarOperand(value))
}

// LTE returns a predicate matching rows whose field is at most value.
func (field OrderedField[M, V]) LTE(value V) Predicate[M] {
	return predicateScalar[M](field.fieldIdentity(), frozenOperatorLTE, scalarOperand(value))
}

// GT returns a predicate matching rows whose field is greater than value.
func (field OrderedField[M, V]) GT(value V) Predicate[M] {
	return predicateScalar[M](field.fieldIdentity(), frozenOperatorGT, scalarOperand(value))
}

// GTE returns a predicate matching rows whose field is at least value.
func (field OrderedField[M, V]) GTE(value V) Predicate[M] {
	return predicateScalar[M](field.fieldIdentity(), frozenOperatorGTE, scalarOperand(value))
}

// TextField is a text field handle of model M with ordering and substring
// predicates, all compared case-sensitively. Generated code emits ModeTextField,
// which embeds it.
type TextField[M any, V ~string] struct{ OrderedField[M, V] }

// GeneratedTextField builds an unstamped TextField handle for a text field from
// its field identity. It is the unstamped form of GeneratedStampedTextField,
// which generated code calls; applications do not call either directly.
func GeneratedTextField[M any, V ~string](id FieldID) TextField[M, V] {
	return TextField[M, V]{OrderedField: GeneratedOrderedField[M, V](id)}
}

// GeneratedStampedTextField builds a TextField handle stamped with the schema
// generation digest. It is called by generated code; applications do not call it
// directly.
func GeneratedStampedTextField[M any, V ~string](generation SchemaDigest, id FieldID) TextField[M, V] {
	return TextField[M, V]{OrderedField: GeneratedStampedOrderedField[M, V](generation, id)}
}

// Contains returns a predicate matching rows whose field contains value.
func (field TextField[M, V]) Contains(value V) Predicate[M] {
	return predicateScalar[M](field.fieldIdentity(), frozenOperatorContains, stringOperand(string(value)))
}

// StartsWith returns a predicate matching rows whose field starts with value.
func (field TextField[M, V]) StartsWith(value V) Predicate[M] {
	return predicateScalar[M](field.fieldIdentity(), frozenOperatorStartsWith, stringOperand(string(value)))
}

// EndsWith returns a predicate matching rows whose field ends with value.
func (field TextField[M, V]) EndsWith(value V) Predicate[M] {
	return predicateScalar[M](field.fieldIdentity(), frozenOperatorEndsWith, stringOperand(string(value)))
}

// ComparisonMode selects how a Compare predicate matches text: DefaultComparison
// or ASCIIInsensitive.
type ComparisonMode interface{ comparisonMode() FrozenComparisonMode }
type comparisonModeValue FrozenComparisonMode

func (mode comparisonModeValue) comparisonMode() FrozenComparisonMode {
	return FrozenComparisonMode(mode)
}

// DefaultComparison returns the case-sensitive mode, which every text predicate
// uses unless Compare selects another.
func DefaultComparison() ComparisonMode { return comparisonModeValue(FrozenComparisonSensitive) }

// ASCIIInsensitive returns the mode that compares text ignoring the case of
// ASCII letters.
func ASCIIInsensitive() ComparisonMode { return comparisonModeValue(FrozenComparisonASCIIInsensitive) }

// ModeTextField is the generated handle of a non-null String field of model M.
// It has every TextField predicate, compared case-sensitively, and Compare
// selects another ComparisonMode.
type ModeTextField[M any, V ~string] struct{ TextField[M, V] }

// NullableModeTextField is the generated handle of a nullable String field of
// model M: a NullableTextField with Compare.
type NullableModeTextField[M any, V ~string] struct{ NullableTextField[M, V] }

// TextComparison builds text predicates on one field under the ComparisonMode
// passed to Compare.
type TextComparison[M any, V ~string] struct {
	field FieldID
	mode  FrozenComparisonMode
}

// GeneratedModeTextField builds an unstamped ModeTextField handle for a String
// field from its field identity. It is the unstamped form of
// GeneratedStampedModeTextField, which generated code calls; applications do not
// call either directly.
func GeneratedModeTextField[M any, V ~string](id FieldID) ModeTextField[M, V] {
	return ModeTextField[M, V]{TextField: GeneratedTextField[M, V](id)}
}

// GeneratedStampedModeTextField builds a ModeTextField handle stamped with the
// schema generation digest. It is called by generated code; applications do not
// call it directly.
func GeneratedStampedModeTextField[M any, V ~string](generation SchemaDigest, id FieldID) ModeTextField[M, V] {
	return ModeTextField[M, V]{TextField: GeneratedStampedTextField[M, V](generation, id)}
}

// GeneratedNullableModeTextField builds an unstamped NullableModeTextField
// handle for a nullable String field from its field identity. It is the
// unstamped form of GeneratedStampedNullableModeTextField, which generated code
// calls; applications do not call either directly.
func GeneratedNullableModeTextField[M any, V ~string](id FieldID) NullableModeTextField[M, V] {
	return NullableModeTextField[M, V]{NullableTextField: GeneratedNullableTextField[M, V](id)}
}

// GeneratedStampedNullableModeTextField builds a NullableModeTextField handle
// stamped with the schema generation digest. It is called by generated code;
// applications do not call it directly.
func GeneratedStampedNullableModeTextField[M any, V ~string](generation SchemaDigest, id FieldID) NullableModeTextField[M, V] {
	return NullableModeTextField[M, V]{NullableTextField: GeneratedStampedNullableTextField[M, V](generation, id)}
}

// Compare returns the field's text predicates under mode. A nil mode is
// DefaultComparison.
func (field ModeTextField[M, V]) Compare(mode ComparisonMode) TextComparison[M, V] {
	return textComparison[M, V](field.fieldIdentity(), mode)
}

// Compare returns the field's text predicates under mode. A nil mode is
// DefaultComparison.
func (field NullableModeTextField[M, V]) Compare(mode ComparisonMode) TextComparison[M, V] {
	return textComparison[M, V](field.fieldIdentity(), mode)
}
func textComparison[M any, V ~string](field FieldID, mode ComparisonMode) TextComparison[M, V] {
	if mode == nil {
		return TextComparison[M, V]{field: field}
	}
	return TextComparison[M, V]{field: field, mode: mode.comparisonMode()}
}

// Eq returns a predicate matching rows whose field equals value under the
// comparison mode.
func (field TextComparison[M, V]) Eq(value V) Predicate[M] {
	return predicateScalarMode[M](field.field, frozenOperatorEq, field.mode, stringOperand(string(value)))
}

// Ne returns a predicate matching rows whose field does not equal value under
// the comparison mode.
func (field TextComparison[M, V]) Ne(value V) Predicate[M] {
	return predicateScalarMode[M](field.field, frozenOperatorNe, field.mode, stringOperand(string(value)))
}

// In returns a predicate matching rows whose field equals one of values under
// the comparison mode.
func (field TextComparison[M, V]) In(values ...V) Predicate[M] {
	return predicateScalarMode[M](field.field, frozenOperatorIn, field.mode, scalarOperands(values))
}

// NotIn returns a predicate matching rows whose field equals none of values
// under the comparison mode.
func (field TextComparison[M, V]) NotIn(values ...V) Predicate[M] {
	return predicateScalarMode[M](field.field, frozenOperatorNotIn, field.mode, scalarOperands(values))
}

// LT returns a predicate matching rows whose field sorts before value under the
// comparison mode.
func (field TextComparison[M, V]) LT(value V) Predicate[M] {
	return predicateScalarMode[M](field.field, frozenOperatorLT, field.mode, stringOperand(string(value)))
}

// LTE returns a predicate matching rows whose field sorts before or equal to
// value under the comparison mode.
func (field TextComparison[M, V]) LTE(value V) Predicate[M] {
	return predicateScalarMode[M](field.field, frozenOperatorLTE, field.mode, stringOperand(string(value)))
}

// GT returns a predicate matching rows whose field sorts after value under the
// comparison mode.
func (field TextComparison[M, V]) GT(value V) Predicate[M] {
	return predicateScalarMode[M](field.field, frozenOperatorGT, field.mode, stringOperand(string(value)))
}

// GTE returns a predicate matching rows whose field sorts after or equal to
// value under the comparison mode.
func (field TextComparison[M, V]) GTE(value V) Predicate[M] {
	return predicateScalarMode[M](field.field, frozenOperatorGTE, field.mode, stringOperand(string(value)))
}

// Contains returns a predicate matching rows whose field contains value under
// the comparison mode.
func (field TextComparison[M, V]) Contains(value V) Predicate[M] {
	return predicateScalarMode[M](field.field, frozenOperatorContains, field.mode, stringOperand(string(value)))
}

// StartsWith returns a predicate matching rows whose field starts with value
// under the comparison mode.
func (field TextComparison[M, V]) StartsWith(value V) Predicate[M] {
	return predicateScalarMode[M](field.field, frozenOperatorStartsWith, field.mode, stringOperand(string(value)))
}

// EndsWith returns a predicate matching rows whose field ends with value under
// the comparison mode.
func (field TextComparison[M, V]) EndsWith(value V) Predicate[M] {
	return predicateScalarMode[M](field.field, frozenOperatorEndsWith, field.mode, stringOperand(string(value)))
}

// ListField is the generated handle of a scalar list field of model M with
// element type E.
type ListField[M any, E ListElement] struct{ fieldCore[M, List[E]] }

// GeneratedListField builds an unstamped ListField handle for a scalar list
// field from its field identity. It is the unstamped form of
// GeneratedStampedListField, which generated code calls; applications do not
// call either directly.
func GeneratedListField[M any, E ListElement](id FieldID) ListField[M, E] {
	return ListField[M, E]{fieldCore: fieldCore[M, List[E]]{id: id}}
}

// GeneratedStampedListField builds a ListField handle stamped with the schema
// generation digest. It is called by generated code; applications do not call it
// directly.
func GeneratedStampedListField[M any, E ListElement](generation SchemaDigest, id FieldID) ListField[M, E] {
	return ListField[M, E]{fieldCore: fieldCore[M, List[E]]{id: id, generation: generation}}
}

// Has returns a predicate matching rows whose list contains value.
func (field ListField[M, E]) Has(value E) Predicate[M] {
	return predicateList[M](field.fieldIdentity(), frozenOperatorListHas, scalarOperand(value))
}

// HasEvery returns a predicate matching rows whose list contains every one of
// values.
func (field ListField[M, E]) HasEvery(values ...E) Predicate[M] {
	return predicateList[M](field.fieldIdentity(), frozenOperatorListHasEvery, scalarOperands(values))
}

// HasSome returns a predicate matching rows whose list contains at least one of
// values.
func (field ListField[M, E]) HasSome(values ...E) Predicate[M] {
	return predicateList[M](field.fieldIdentity(), frozenOperatorListHasSome, scalarOperands(values))
}

// IsEmpty returns a predicate matching rows whose list is empty when value is
// true, and rows whose list is not empty when value is false.
func (field ListField[M, E]) IsEmpty(value bool) Predicate[M] {
	return predicateList[M](field.fieldIdentity(), frozenOperatorListIsEmpty, flagOperand(value))
}

// Eq returns a predicate matching rows whose list equals values.
func (field ListField[M, E]) Eq(values List[E]) Predicate[M] {
	return predicateList[M](field.fieldIdentity(), frozenOperatorListEq, scalarOperands([]E(values)))
}

// BytesField is the generated handle of a bytes field of model M. Its predicates
// compare whole byte strings.
type BytesField[M any] struct{ fieldCore[M, []byte] }

// GeneratedBytesField builds an unstamped BytesField handle for a bytes field
// from its field identity. It is the unstamped form of
// GeneratedStampedBytesField, which generated code calls; applications do not
// call either directly.
func GeneratedBytesField[M any](id FieldID) BytesField[M] {
	return BytesField[M]{fieldCore: fieldCore[M, []byte]{id: id}}
}

// GeneratedStampedBytesField builds a BytesField handle stamped with the schema
// generation digest. It is called by generated code; applications do not call it
// directly.
func GeneratedStampedBytesField[M any](generation SchemaDigest, id FieldID) BytesField[M] {
	return BytesField[M]{fieldCore: fieldCore[M, []byte]{id: id, generation: generation}}
}

// Eq returns a predicate matching rows whose field equals value.
func (field BytesField[M]) Eq(value []byte) Predicate[M] {
	return predicateScalar[M](field.fieldIdentity(), frozenOperatorEq, bytesOperand(value))
}

// Ne returns a predicate matching rows whose field does not equal value.
func (field BytesField[M]) Ne(value []byte) Predicate[M] {
	return predicateScalar[M](field.fieldIdentity(), frozenOperatorNe, bytesOperand(value))
}

// In returns a predicate matching rows whose field equals one of values.
func (field BytesField[M]) In(values ...[]byte) Predicate[M] {
	return predicateScalar[M](field.fieldIdentity(), frozenOperatorIn, bytesOperands(values))
}

// NotIn returns a predicate matching rows whose field equals none of values.
func (field BytesField[M]) NotIn(values ...[]byte) Predicate[M] {
	return predicateScalar[M](field.fieldIdentity(), frozenOperatorNotIn, bytesOperands(values))
}

// OpaqueField is a field handle of model M with no value predicates. It can
// still name the field wherever a Field or Column is accepted.
type OpaqueField[M any, V any] struct{ fieldCore[M, V] }

// GeneratedOpaqueField builds an unstamped OpaqueField handle for an opaque
// field from its field identity. It is the unstamped form of
// GeneratedStampedOpaqueField, which generated code calls; applications do not
// call either directly.
func GeneratedOpaqueField[M any, V any](id FieldID) OpaqueField[M, V] {
	return OpaqueField[M, V]{fieldCore: fieldCore[M, V]{id: id}}
}

// GeneratedStampedOpaqueField builds a OpaqueField handle stamped with the
// schema generation digest. It is called by generated code; applications do not
// call it directly.
func GeneratedStampedOpaqueField[M any, V any](generation SchemaDigest, id FieldID) OpaqueField[M, V] {
	return OpaqueField[M, V]{fieldCore: fieldCore[M, V]{id: id, generation: generation}}
}

// JSONField is a JSON field handle of model M. Root and At address a value
// inside the document for comparison. Generated code emits ModeJSONField, which
// embeds it.
type JSONField[M any] struct{ fieldCore[M, JSON[any]] }

// NullableJSONField is a nullable JSON field handle of model M: a JSONField with
// IsNull and IsNotNull.
type NullableJSONField[M any] struct{ JSONField[M] }

// ModeJSONField is the generated handle of a non-null JSON field of model M. Its
// targets add Compare, which matches strings under a ComparisonMode.
type ModeJSONField[M any] struct{ JSONField[M] }

// NullableModeJSONField is the generated handle of a nullable JSON field of
// model M: a ModeJSONField with IsNull and IsNotNull.
type NullableModeJSONField[M any] struct{ ModeJSONField[M] }

// JSONTarget is one location in a JSON field's document, its root or a JSONPath,
// that predicates compare.
type JSONTarget[M any] struct {
	field FieldID
	path  JSONPath
}

// ModeJSONTarget is a JSONTarget whose string predicates can take a
// ComparisonMode through Compare.
type ModeJSONTarget[M any] struct{ JSONTarget[M] }

// JSONStringComparison builds string predicates on a JSON target under the
// ComparisonMode passed to ModeJSONTarget.Compare.
type JSONStringComparison[M any] struct {
	target JSONTarget[M]
	mode   FrozenComparisonMode
}

// GeneratedJSONField builds an unstamped JSONField handle for a JSON field from
// its field identity. It is the unstamped form of GeneratedStampedJSONField,
// which generated code calls; applications do not call either directly.
func GeneratedJSONField[M any](id FieldID) JSONField[M] {
	return JSONField[M]{fieldCore: fieldCore[M, JSON[any]]{id: id}}
}

// GeneratedStampedJSONField builds a JSONField handle stamped with the schema
// generation digest. It is called by generated code; applications do not call it
// directly.
func GeneratedStampedJSONField[M any](generation SchemaDigest, id FieldID) JSONField[M] {
	return JSONField[M]{fieldCore: fieldCore[M, JSON[any]]{id: id, generation: generation}}
}

// GeneratedNullableJSONField builds an unstamped NullableJSONField handle for a
// nullable JSON field from its field identity. It is the unstamped form of
// GeneratedStampedNullableJSONField, which generated code calls; applications do
// not call either directly.
func GeneratedNullableJSONField[M any](id FieldID) NullableJSONField[M] {
	return NullableJSONField[M]{JSONField: GeneratedJSONField[M](id)}
}

// GeneratedStampedNullableJSONField builds a NullableJSONField handle stamped
// with the schema generation digest. It is called by generated code;
// applications do not call it directly.
func GeneratedStampedNullableJSONField[M any](generation SchemaDigest, id FieldID) NullableJSONField[M] {
	return NullableJSONField[M]{JSONField: GeneratedStampedJSONField[M](generation, id)}
}

// GeneratedModeJSONField builds an unstamped ModeJSONField handle for a JSON
// field from its field identity. It is the unstamped form of
// GeneratedStampedModeJSONField, which generated code calls; applications do not
// call either directly.
func GeneratedModeJSONField[M any](id FieldID) ModeJSONField[M] {
	return ModeJSONField[M]{JSONField: GeneratedJSONField[M](id)}
}

// GeneratedStampedModeJSONField builds a ModeJSONField handle stamped with the
// schema generation digest. It is called by generated code; applications do not
// call it directly.
func GeneratedStampedModeJSONField[M any](generation SchemaDigest, id FieldID) ModeJSONField[M] {
	return ModeJSONField[M]{JSONField: GeneratedStampedJSONField[M](generation, id)}
}

// GeneratedNullableModeJSONField builds an unstamped NullableModeJSONField
// handle for a nullable JSON field from its field identity. It is the unstamped
// form of GeneratedStampedNullableModeJSONField, which generated code calls;
// applications do not call either directly.
func GeneratedNullableModeJSONField[M any](id FieldID) NullableModeJSONField[M] {
	return NullableModeJSONField[M]{ModeJSONField: GeneratedModeJSONField[M](id)}
}

// GeneratedStampedNullableModeJSONField builds a NullableModeJSONField handle
// stamped with the schema generation digest. It is called by generated code;
// applications do not call it directly.
func GeneratedStampedNullableModeJSONField[M any](generation SchemaDigest, id FieldID) NullableModeJSONField[M] {
	return NullableModeJSONField[M]{ModeJSONField: GeneratedStampedModeJSONField[M](generation, id)}
}

// Root returns a target addressing the whole document.
func (field JSONField[M]) Root() JSONTarget[M] {
	return JSONTarget[M]{field: field.fieldIdentity(), path: jsonRootPath()}
}

// At returns a target addressing the value at path.
func (field JSONField[M]) At(path JSONPath) JSONTarget[M] {
	return JSONTarget[M]{field: field.fieldIdentity(), path: path}
}

// Root returns a target addressing the whole document.
func (field ModeJSONField[M]) Root() ModeJSONTarget[M] {
	return ModeJSONTarget[M]{JSONTarget: field.JSONField.Root()}
}

// At returns a target addressing the value at path.
func (field ModeJSONField[M]) At(path JSONPath) ModeJSONTarget[M] {
	return ModeJSONTarget[M]{JSONTarget: field.JSONField.At(path)}
}

// IsNull returns a predicate matching rows whose field is null.
func (field NullableJSONField[M]) IsNull() Predicate[M] {
	return predicateJSONPresence[M](field.fieldIdentity(), frozenOperatorIsNull)
}

// IsNotNull returns a predicate matching rows whose field is not null.
func (field NullableJSONField[M]) IsNotNull() Predicate[M] {
	return predicateJSONPresence[M](field.fieldIdentity(), frozenOperatorIsNotNull)
}

// IsNull returns a predicate matching rows whose field is null.
func (field NullableModeJSONField[M]) IsNull() Predicate[M] {
	return predicateJSONPresence[M](field.fieldIdentity(), frozenOperatorIsNull)
}

// IsNotNull returns a predicate matching rows whose field is not null.
func (field NullableModeJSONField[M]) IsNotNull() Predicate[M] {
	return predicateJSONPresence[M](field.fieldIdentity(), frozenOperatorIsNotNull)
}

// Eq returns a predicate matching rows whose value at the target equals value.
func (target JSONTarget[M]) Eq(value JSONEqualityOperand) Predicate[M] {
	return predicateJSON[M](target.field, target.path, frozenOperatorJSONEq, FrozenComparisonSensitive, jsonEqualityOperand(value))
}

// Ne returns a predicate matching rows whose value at the target does not equal
// value.
func (target JSONTarget[M]) Ne(value JSONEqualityOperand) Predicate[M] {
	return predicateJSON[M](target.field, target.path, frozenOperatorJSONNe, FrozenComparisonSensitive, jsonEqualityOperand(value))
}

// LT returns a predicate matching rows whose value at the target is less than
// value.
func (target JSONTarget[M]) LT(value JSONOrderedValue) Predicate[M] {
	return predicateJSON[M](target.field, target.path, frozenOperatorJSONLT, FrozenComparisonSensitive, jsonValueOperand(value))
}

// LTE returns a predicate matching rows whose value at the target is at most
// value.
func (target JSONTarget[M]) LTE(value JSONOrderedValue) Predicate[M] {
	return predicateJSON[M](target.field, target.path, frozenOperatorJSONLTE, FrozenComparisonSensitive, jsonValueOperand(value))
}

// GT returns a predicate matching rows whose value at the target is greater than
// value.
func (target JSONTarget[M]) GT(value JSONOrderedValue) Predicate[M] {
	return predicateJSON[M](target.field, target.path, frozenOperatorJSONGT, FrozenComparisonSensitive, jsonValueOperand(value))
}

// GTE returns a predicate matching rows whose value at the target is at least
// value.
func (target JSONTarget[M]) GTE(value JSONOrderedValue) Predicate[M] {
	return predicateJSON[M](target.field, target.path, frozenOperatorJSONGTE, FrozenComparisonSensitive, jsonValueOperand(value))
}

// StringContains returns a predicate matching rows whose value at the target is
// a string containing value, compared case-sensitively.
func (target JSONTarget[M]) StringContains(value string) Predicate[M] {
	return predicateJSON[M](target.field, target.path, frozenOperatorJSONStringContains, FrozenComparisonSensitive, jsonValueOperand(JSONString(value)))
}

// StringStartsWith returns a predicate matching rows whose value at the target
// is a string starting with value, compared case-sensitively.
func (target JSONTarget[M]) StringStartsWith(value string) Predicate[M] {
	return predicateJSON[M](target.field, target.path, frozenOperatorJSONStringStartsWith, FrozenComparisonSensitive, jsonValueOperand(JSONString(value)))
}

// StringEndsWith returns a predicate matching rows whose value at the target is
// a string ending with value, compared case-sensitively.
func (target JSONTarget[M]) StringEndsWith(value string) Predicate[M] {
	return predicateJSON[M](target.field, target.path, frozenOperatorJSONStringEndsWith, FrozenComparisonSensitive, jsonValueOperand(JSONString(value)))
}

// ArrayContains returns a predicate matching rows whose value at the target is
// an array containing value.
func (target JSONTarget[M]) ArrayContains(value JSONValue) Predicate[M] {
	return predicateJSON[M](target.field, target.path, frozenOperatorJSONArrayContains, FrozenComparisonSensitive, jsonValueOperand(value))
}

// ArrayStartsWith returns a predicate matching rows whose value at the target is
// a non-empty array whose first element equals value.
func (target JSONTarget[M]) ArrayStartsWith(value JSONValue) Predicate[M] {
	return predicateJSON[M](target.field, target.path, frozenOperatorJSONArrayStartsWith, FrozenComparisonSensitive, jsonValueOperand(value))
}

// ArrayEndsWith returns a predicate matching rows whose value at the target is a
// non-empty array whose last element equals value.
func (target JSONTarget[M]) ArrayEndsWith(value JSONValue) Predicate[M] {
	return predicateJSON[M](target.field, target.path, frozenOperatorJSONArrayEndsWith, FrozenComparisonSensitive, jsonValueOperand(value))
}

// Compare returns the target's string predicates under mode. A nil mode is
// DefaultComparison.
func (target ModeJSONTarget[M]) Compare(mode ComparisonMode) JSONStringComparison[M] {
	if mode == nil {
		return JSONStringComparison[M]{target: target.JSONTarget}
	}
	return JSONStringComparison[M]{target: target.JSONTarget, mode: mode.comparisonMode()}
}

// Contains returns a predicate matching rows whose value at the target is a
// string containing value under the comparison mode.
func (target JSONStringComparison[M]) Contains(value string) Predicate[M] {
	return predicateJSON[M](target.target.field, target.target.path, frozenOperatorJSONStringContains, target.mode, jsonValueOperand(JSONString(value)))
}

// StartsWith returns a predicate matching rows whose value at the target is a
// string starting with value under the comparison mode.
func (target JSONStringComparison[M]) StartsWith(value string) Predicate[M] {
	return predicateJSON[M](target.target.field, target.target.path, frozenOperatorJSONStringStartsWith, target.mode, jsonValueOperand(JSONString(value)))
}

// EndsWith returns a predicate matching rows whose value at the target is a
// string ending with value under the comparison mode.
func (target JSONStringComparison[M]) EndsWith(value string) Predicate[M] {
	return predicateJSON[M](target.target.field, target.target.path, frozenOperatorJSONStringEndsWith, target.mode, jsonValueOperand(JSONString(value)))
}

// NullableEqualField is the generated handle of a nullable boolean, UUID or enum
// field of model M: an EqualField with IsNull and IsNotNull.
type NullableEqualField[M any, V EqualValue] struct{ EqualField[M, V] }

// GeneratedNullableEqualField builds an unstamped NullableEqualField handle for
// a nullable equality field from its field identity. It is the unstamped form of
// GeneratedStampedNullableEqualField, which generated code calls; applications
// do not call either directly.
func GeneratedNullableEqualField[M any, V EqualValue](id FieldID) NullableEqualField[M, V] {
	return NullableEqualField[M, V]{EqualField: GeneratedEqualField[M, V](id)}
}

// GeneratedStampedNullableEqualField builds a NullableEqualField handle stamped
// with the schema generation digest. It is called by generated code;
// applications do not call it directly.
func GeneratedStampedNullableEqualField[M any, V EqualValue](generation SchemaDigest, id FieldID) NullableEqualField[M, V] {
	return NullableEqualField[M, V]{EqualField: GeneratedStampedEqualField[M, V](generation, id)}
}

// IsNull returns a predicate matching rows whose field is null.
func (field NullableEqualField[M, V]) IsNull() Predicate[M] {
	return predicatePresence[M](field.fieldIdentity(), frozenOperatorIsNull)
}

// IsNotNull returns a predicate matching rows whose field is not null.
func (field NullableEqualField[M, V]) IsNotNull() Predicate[M] {
	return predicatePresence[M](field.fieldIdentity(), frozenOperatorIsNotNull)
}

// NullableOrderedField is the generated handle of a nullable numeric, decimal,
// date, time or datetime field of model M: an OrderedField with IsNull and
// IsNotNull.
type NullableOrderedField[M any, V OrderedValue] struct{ OrderedField[M, V] }

// GeneratedNullableOrderedField builds an unstamped NullableOrderedField handle
// for a nullable ordered field from its field identity. It is the unstamped form
// of GeneratedStampedNullableOrderedField, which generated code calls;
// applications do not call either directly.
func GeneratedNullableOrderedField[M any, V OrderedValue](id FieldID) NullableOrderedField[M, V] {
	return NullableOrderedField[M, V]{OrderedField: GeneratedOrderedField[M, V](id)}
}

// GeneratedStampedNullableOrderedField builds a NullableOrderedField handle
// stamped with the schema generation digest. It is called by generated code;
// applications do not call it directly.
func GeneratedStampedNullableOrderedField[M any, V OrderedValue](generation SchemaDigest, id FieldID) NullableOrderedField[M, V] {
	return NullableOrderedField[M, V]{OrderedField: GeneratedStampedOrderedField[M, V](generation, id)}
}

// IsNull returns a predicate matching rows whose field is null.
func (field NullableOrderedField[M, V]) IsNull() Predicate[M] {
	return predicatePresence[M](field.fieldIdentity(), frozenOperatorIsNull)
}

// IsNotNull returns a predicate matching rows whose field is not null.
func (field NullableOrderedField[M, V]) IsNotNull() Predicate[M] {
	return predicatePresence[M](field.fieldIdentity(), frozenOperatorIsNotNull)
}

// NullableTextField is a nullable text field handle of model M: a TextField with
// IsNull and IsNotNull.
type NullableTextField[M any, V ~string] struct{ TextField[M, V] }

// GeneratedNullableTextField builds an unstamped NullableTextField handle for a
// nullable text field from its field identity. It is the unstamped form of
// GeneratedStampedNullableTextField, which generated code calls; applications do
// not call either directly.
func GeneratedNullableTextField[M any, V ~string](id FieldID) NullableTextField[M, V] {
	return NullableTextField[M, V]{TextField: GeneratedTextField[M, V](id)}
}

// GeneratedStampedNullableTextField builds a NullableTextField handle stamped
// with the schema generation digest. It is called by generated code;
// applications do not call it directly.
func GeneratedStampedNullableTextField[M any, V ~string](generation SchemaDigest, id FieldID) NullableTextField[M, V] {
	return NullableTextField[M, V]{TextField: GeneratedStampedTextField[M, V](generation, id)}
}

// IsNull returns a predicate matching rows whose field is null.
func (field NullableTextField[M, V]) IsNull() Predicate[M] {
	return predicatePresence[M](field.fieldIdentity(), frozenOperatorIsNull)
}

// IsNotNull returns a predicate matching rows whose field is not null.
func (field NullableTextField[M, V]) IsNotNull() Predicate[M] {
	return predicatePresence[M](field.fieldIdentity(), frozenOperatorIsNotNull)
}

// NullableListField is the generated handle of a nullable scalar list field of
// model M: a ListField with IsNull and IsNotNull.
type NullableListField[M any, E ListElement] struct{ ListField[M, E] }

// GeneratedNullableListField builds an unstamped NullableListField handle for a
// nullable scalar list field from its field identity. It is the unstamped form
// of GeneratedStampedNullableListField, which generated code calls; applications
// do not call either directly.
func GeneratedNullableListField[M any, E ListElement](id FieldID) NullableListField[M, E] {
	return NullableListField[M, E]{ListField: GeneratedListField[M, E](id)}
}

// GeneratedStampedNullableListField builds a NullableListField handle stamped
// with the schema generation digest. It is called by generated code;
// applications do not call it directly.
func GeneratedStampedNullableListField[M any, E ListElement](generation SchemaDigest, id FieldID) NullableListField[M, E] {
	return NullableListField[M, E]{ListField: GeneratedStampedListField[M, E](generation, id)}
}

// IsNull returns a predicate matching rows whose field is null.
func (field NullableListField[M, E]) IsNull() Predicate[M] {
	return predicateList[M](field.fieldIdentity(), frozenOperatorIsNull, noOperand())
}

// IsNotNull returns a predicate matching rows whose field is not null.
func (field NullableListField[M, E]) IsNotNull() Predicate[M] {
	return predicateList[M](field.fieldIdentity(), frozenOperatorIsNotNull, noOperand())
}

// NullableBytesField is the generated handle of a nullable bytes field of model
// M: a BytesField with IsNull and IsNotNull.
type NullableBytesField[M any] struct{ BytesField[M] }

// GeneratedNullableBytesField builds an unstamped NullableBytesField handle for
// a nullable bytes field from its field identity. It is the unstamped form of
// GeneratedStampedNullableBytesField, which generated code calls; applications
// do not call either directly.
func GeneratedNullableBytesField[M any](id FieldID) NullableBytesField[M] {
	return NullableBytesField[M]{BytesField: GeneratedBytesField[M](id)}
}

// GeneratedStampedNullableBytesField builds a NullableBytesField handle stamped
// with the schema generation digest. It is called by generated code;
// applications do not call it directly.
func GeneratedStampedNullableBytesField[M any](generation SchemaDigest, id FieldID) NullableBytesField[M] {
	return NullableBytesField[M]{BytesField: GeneratedStampedBytesField[M](generation, id)}
}

// IsNull returns a predicate matching rows whose field is null.
func (field NullableBytesField[M]) IsNull() Predicate[M] {
	return predicatePresence[M](field.fieldIdentity(), frozenOperatorIsNull)
}

// IsNotNull returns a predicate matching rows whose field is not null.
func (field NullableBytesField[M]) IsNotNull() Predicate[M] {
	return predicatePresence[M](field.fieldIdentity(), frozenOperatorIsNotNull)
}

// NullableOpaqueField is a nullable OpaqueField with IsNull and IsNotNull.
type NullableOpaqueField[M any, V any] struct{ OpaqueField[M, V] }

// GeneratedNullableOpaqueField builds an unstamped NullableOpaqueField handle
// for a nullable opaque field from its field identity. It is the unstamped form
// of GeneratedStampedNullableOpaqueField, which generated code calls;
// applications do not call either directly.
func GeneratedNullableOpaqueField[M any, V any](id FieldID) NullableOpaqueField[M, V] {
	return NullableOpaqueField[M, V]{OpaqueField: GeneratedOpaqueField[M, V](id)}
}

// GeneratedStampedNullableOpaqueField builds a NullableOpaqueField handle
// stamped with the schema generation digest. It is called by generated code;
// applications do not call it directly.
func GeneratedStampedNullableOpaqueField[M any, V any](generation SchemaDigest, id FieldID) NullableOpaqueField[M, V] {
	return NullableOpaqueField[M, V]{OpaqueField: GeneratedStampedOpaqueField[M, V](generation, id)}
}

// IsNull returns a predicate matching rows whose field is null.
func (field NullableOpaqueField[M, V]) IsNull() Predicate[M] {
	return predicateJSONPresence[M](field.fieldIdentity(), frozenOperatorIsNull)
}

// IsNotNull returns a predicate matching rows whose field is not null.
func (field NullableOpaqueField[M, V]) IsNotNull() Predicate[M] {
	return predicateJSONPresence[M](field.fieldIdentity(), frozenOperatorIsNotNull)
}

// ToOne is the generated handle of a to-one relation from model M to model R.
// Its predicates test the related row, and only related rows the caller can read
// count: an unreadable row is treated exactly as a missing one.
type ToOne[M any, R any] struct {
	fieldID     FieldID
	relationID  RelationID
	targetModel ModelID
	generation  SchemaDigest
	_           func(M) R
}

// ToOneRelationOption is the sealed schema-time capability accepted by
// RelationOptions. Read-capable ToOne fields and generated mutation-only
// wrappers both carry it, without giving write-only relations any predicate,
// selection, or inclusion methods.
type ToOneRelationOption[M any, R any] interface {
	relationOption(M, R)
}

// ToOneRelation is the readable, sealed forward-to-one capability accepted by
// analytical relation paths. Mutation-only schema wrappers do not implement it.
type ToOneRelation[M any, R any] interface {
	relationOption(M, R)
	toOneRelation(M, R)
}

// ToOneSchemaField is embedded only in generated mutation-only to-one
// wrappers. It exists so schema declarations can still name the relation in
// RelationOptions while the runtime field surface remains non-readable.
type ToOneSchemaField[M any, R any] struct{ _ func(M) R }

// GeneratedToOneSchemaField builds the schema-only relation handle embedded in a
// generated mutation-only to-one wrapper. It is called by generated code;
// applications do not call it directly.
func GeneratedToOneSchemaField[M any, R any]() ToOneSchemaField[M, R] {
	return ToOneSchemaField[M, R]{}
}

func (ToOne[M, R]) relationOption(M, R)            {}
func (ToOne[M, R]) toOneRelation(M, R)             {}
func (ToOneSchemaField[M, R]) relationOption(M, R) {}

// ToMany is the generated handle of a to-many relation from model M to model R.
// Its predicates range only over related rows the caller can read.
type ToMany[M any, R any] struct {
	fieldID     FieldID
	relationID  RelationID
	targetModel ModelID
	generation  SchemaDigest
	_           func(M) R
}

// GeneratedToOne builds an unstamped ToOne handle from its field and relation
// identities and optional target model. It is the unstamped form of
// GeneratedStampedToOne, which generated code calls; applications do not call
// either directly.
func GeneratedToOne[M any, R any](fieldID FieldID, relationID RelationID, target ...ModelID) ToOne[M, R] {
	var targetModel ModelID
	if len(target) == 1 {
		targetModel = target[0]
	}
	return ToOne[M, R]{fieldID: fieldID, relationID: relationID, targetModel: targetModel}
}

// GeneratedToMany builds an unstamped ToMany handle from its field and relation
// identities and optional target model. It is the unstamped form of
// GeneratedStampedToMany, which generated code calls; applications do not call
// either directly.
func GeneratedToMany[M any, R any](fieldID FieldID, relationID RelationID, target ...ModelID) ToMany[M, R] {
	var targetModel ModelID
	if len(target) == 1 {
		targetModel = target[0]
	}
	return ToMany[M, R]{fieldID: fieldID, relationID: relationID, targetModel: targetModel}
}

// GeneratedStampedToOne builds a ToOne handle stamped with the schema generation
// digest. It is called by generated code; applications do not call it directly.
func GeneratedStampedToOne[M any, R any](generation SchemaDigest, fieldID FieldID, relationID RelationID, target ...ModelID) ToOne[M, R] {
	result := GeneratedToOne[M, R](fieldID, relationID, target...)
	result.generation = generation
	return result
}

// GeneratedStampedToMany builds a ToMany handle stamped with the schema
// generation digest. It is called by generated code; applications do not call it
// directly.
func GeneratedStampedToMany[M any, R any](generation SchemaDigest, fieldID FieldID, relationID RelationID, target ...ModelID) ToMany[M, R] {
	result := GeneratedToMany[M, R](fieldID, relationID, target...)
	result.generation = generation
	return result
}

func (ToOne[M, R]) fieldModel(M)                         {}
func (field ToOne[M, R]) fieldIdentity() FieldID         { return field.fieldID }
func (field ToOne[M, R]) fieldGeneration() SchemaDigest  { return field.generation }
func (ToMany[M, R]) fieldModel(M)                        {}
func (field ToMany[M, R]) fieldIdentity() FieldID        { return field.fieldID }
func (field ToMany[M, R]) fieldGeneration() SchemaDigest { return field.generation }

// Is returns a predicate matching rows whose related row is readable and matches
// value.
func (field ToOne[M, R]) Is(value Predicate[R]) Predicate[M] {
	return predicateRelation[M](field.fieldID, field.relationID, frozenOperatorRelationIs, value.node)
}

// Some returns a predicate matching rows with at least one readable related row
// that matches value.
func (field ToMany[M, R]) Some(value Predicate[R]) Predicate[M] {
	return predicateRelation[M](field.fieldID, field.relationID, frozenOperatorRelationSome, value.node)
}

// IsNot returns a predicate matching rows with no readable related row that
// matches value.
func (field ToOne[M, R]) IsNot(value Predicate[R]) Predicate[M] {
	return predicateRelation[M](field.fieldID, field.relationID, frozenOperatorRelationIsNot, value.node)
}

// IsNull returns a predicate matching rows with no readable related row,
// including rows that refer to a row the caller cannot read.
func (field ToOne[M, R]) IsNull() Predicate[M] {
	return predicateRelation[M](field.fieldID, field.relationID, frozenOperatorRelationIsNull, nil)
}

// IsNotNull returns a predicate matching rows with a readable related row.
func (field ToOne[M, R]) IsNotNull() Predicate[M] {
	return predicateRelation[M](field.fieldID, field.relationID, frozenOperatorRelationIsNotNull, nil)
}

// Every returns a predicate matching rows whose readable related rows all match
// value.
func (field ToMany[M, R]) Every(value Predicate[R]) Predicate[M] {
	return predicateRelation[M](field.fieldID, field.relationID, frozenOperatorRelationEvery, value.node)
}

// None returns a predicate matching rows with no readable related row that
// matches value.
func (field ToMany[M, R]) None(value Predicate[R]) Predicate[M] {
	return predicateRelation[M](field.fieldID, field.relationID, frozenOperatorRelationNone, value.node)
}

// IndexKey is one key of an Index, built by IndexColumn or IndexExpr.
type IndexKey[M any] struct{ _ func() M }

// IndexColumn keys an index by a field of model M, in ascending order.
func IndexColumn[M any, V any](_ ScalarColumn[M, V]) IndexKey[M] {
	return IndexKey[M]{}
}

// IndexExpr keys an index by a schema expression over model M's fields, in
// ascending order.
func IndexExpr[M any, V any](_ SchemaValue[M, V]) IndexKey[M] { return IndexKey[M]{} }

// Desc returns the key in descending order.
func (key IndexKey[M]) Desc() IndexKey[M] { return key }

// IndexSpec is an Index declaration of model M; pass it to DefineModel.
type IndexSpec[M any] struct{ _ func() M }

// Index declares a B-tree index on model M named by a string constant. Keys
// gives its keys, at least one, and Where optionally makes it partial. It may be
// inside ForProvider. The golem compiler reads the call from source; calling it
// has no run-time effect.
func Index[M any](_ string) IndexSpec[M] { return IndexSpec[M]{} }

// Keys sets the index keys, in order.
func (spec IndexSpec[M]) Keys(_ ...IndexKey[M]) IndexSpec[M] { return spec }

// Where makes the index partial, covering only rows that satisfy the condition.
func (spec IndexSpec[M]) Where(_ SchemaPredicate[M]) IndexSpec[M] { return spec }
func (IndexSpec[M]) modelOption(M)                                {}

// PrimaryKey declares model M's primary key: a constraint named by a string
// constant over at least one field of M, in order. It cannot be inside
// ForProvider. The golem compiler reads the call from source; calling it has no
// run-time effect.
func PrimaryKey[M any](_ string, _ ...Column[M]) ModelOption[M] { return modelOption[M]{} }

// Unique declares a unique constraint named by a string constant over at least
// one field of model M, in order. It cannot be inside ForProvider. The golem
// compiler reads the call from source; calling it has no run-time effect.
func Unique[M any](_ string, _ ...Column[M]) ModelOption[M] { return modelOption[M]{} }

// Check declares a database check constraint named by a string constant that
// every row of model M must satisfy. The condition may test only the row's own
// fields, built from field Expr methods and combined with And, Or and Not. The
// database enforces it, so a violating write fails whoever makes it. The golem
// compiler reads the call from source; calling it has no run-time effect.
func Check[M any](_ string, _ SchemaPredicate[M]) ModelOption[M] { return modelOption[M]{} }

// ForProvider scopes the given model options to one registered provider, so
// they apply only when the schema is lowered for that provider. The golem
// compiler reads and validates the call from source; calling it has no run-time
// effect.
func ForProvider[M any](_ Provider, _ ...ModelOption[M]) ModelOption[M] {
	return modelOption[M]{}
}

// RelationOptionSpec holds the referential actions of one to-one relation of
// model M; pass it to DefineModel.
type RelationOptionSpec[M any] struct{ _ func() M }

// RelationOptions starts the referential actions of a to-one relation handle of
// model M. Chain OnDelete and OnUpdate, each with a ReferentialAction constant.
// The golem compiler reads the call from source; calling it has no run-time
// effect.
func RelationOptions[M any, R any](_ ToOneRelationOption[M, R]) RelationOptionSpec[M] {
	return RelationOptionSpec[M]{}
}

// OnUpdate sets the action taken on dependents when the parent's referenced key
// is updated.
func (spec RelationOptionSpec[M]) OnUpdate(_ ReferentialAction) RelationOptionSpec[M] {
	return spec
}

// OnDelete sets the action taken on dependents when the parent row is deleted.
func (spec RelationOptionSpec[M]) OnDelete(_ ReferentialAction) RelationOptionSpec[M] {
	return spec
}
func (RelationOptionSpec[M]) modelOption(M) {}

// GeneratedSpec is not produced by any declaration; Generated returns a
// ModelOption.
type GeneratedSpec[M any] struct{ _ func() M }

// Generated declares a field of model M as a generated column whose value is the
// schema expression, stored as Stored or Virtual. The target must be a field
// handle of M. It may be inside ForProvider. The golem compiler reads the call
// from source; calling it has no run-time effect.
func Generated[M any, V any](_ ScalarColumn[M, V], _ SchemaExpr[M, V], _ GeneratedStorage) ModelOption[M] {
	return modelOption[M]{}
}

// Rules records policy declarations in exact source execution order. It is
// safe to snapshot through Freeze without exposing its mutable builder state.
//
// For each action, the last declared rule whose predicate matches a row
// decides it: a Can rule allows and a Cannot rule refuses. A row that no rule
// matches is refused; there is no implicit allow. A single field is decided
// the same way from the model-wide rules and the rules that name it, so a
// Cannot*Fields rule affects only the fields it names, while a Can*Fields rule
// also makes the matching rows available to the action. Relation checks in any
// rule see only related rows the caller can read. Recording rules is safe for
// concurrent use.
type Rules[M any] struct {
	state rulesState
	_     func() M
}

// NewRules returns an empty rule builder for model M. It is called by generated
// code; applications do not call it directly.
func NewRules[M any]() *Rules[M] { return &Rules[M]{} }

// CanRead allows reading the rows of M that match value.
func (rules *Rules[M]) CanRead(value Predicate[M]) {
	rules.appendModelRule(frozenActionRead, frozenEffectGrant, value)
}

// CannotRead refuses reading the rows of M that match value, overriding read
// rules declared before it.
func (rules *Rules[M]) CannotRead(value Predicate[M]) {
	rules.appendModelRule(frozenActionRead, frozenEffectDeny, value)
}

// CanCreate allows creating rows of M that match value.
func (rules *Rules[M]) CanCreate(value Predicate[M]) {
	rules.appendModelRule(frozenActionCreate, frozenEffectGrant, value)
}

// CannotCreate refuses creating rows of M that match value, overriding create
// rules declared before it.
func (rules *Rules[M]) CannotCreate(value Predicate[M]) {
	rules.appendModelRule(frozenActionCreate, frozenEffectDeny, value)
}

// CanUpdate allows updating the rows of M that match value. Updates also reach
// only rows the caller can read.
func (rules *Rules[M]) CanUpdate(value Predicate[M]) {
	rules.appendModelRule(frozenActionUpdate, frozenEffectGrant, value)
}

// CannotUpdate refuses updating the rows of M that match value, overriding
// update rules declared before it.
func (rules *Rules[M]) CannotUpdate(value Predicate[M]) {
	rules.appendModelRule(frozenActionUpdate, frozenEffectDeny, value)
}

// CanDelete allows deleting the rows of M that match value. Deletes also reach
// only rows the caller can read.
func (rules *Rules[M]) CanDelete(value Predicate[M]) {
	rules.appendModelRule(frozenActionDelete, frozenEffectGrant, value)
}

// CannotDelete refuses deleting the rows of M that match value, overriding
// delete rules declared before it.
func (rules *Rules[M]) CannotDelete(value Predicate[M]) {
	rules.appendModelRule(frozenActionDelete, frozenEffectDeny, value)
}

// CanReadFields allows reading the named fields on rows that match value, and
// makes those rows readable. Where no rule allows a field, it is masked: absent
// from the result exactly as an unselected field is.
func (rules *Rules[M]) CanReadFields(value Predicate[M], first Field[M], rest ...Field[M]) {
	rules.appendFieldRule(frozenActionRead, frozenEffectGrant, value, first, rest)
}

// CannotReadFields masks the named fields on rows that match value, overriding
// read rules declared before it for those fields only.
func (rules *Rules[M]) CannotReadFields(value Predicate[M], first Field[M], rest ...Field[M]) {
	rules.appendFieldRule(frozenActionRead, frozenEffectDeny, value, first, rest)
}

// CanCreateFields allows setting the named fields when creating rows that match
// value.
func (rules *Rules[M]) CanCreateFields(value Predicate[M], first Field[M], rest ...Field[M]) {
	rules.appendFieldRule(frozenActionCreate, frozenEffectGrant, value, first, rest)
}

// CannotCreateFields refuses setting the named fields when creating rows that
// match value, overriding create rules declared before it for those fields only.
func (rules *Rules[M]) CannotCreateFields(value Predicate[M], first Field[M], rest ...Field[M]) {
	rules.appendFieldRule(frozenActionCreate, frozenEffectDeny, value, first, rest)
}

// CanUpdateFields allows updating the named fields on rows that match value.
func (rules *Rules[M]) CanUpdateFields(value Predicate[M], first Field[M], rest ...Field[M]) {
	rules.appendFieldRule(frozenActionUpdate, frozenEffectGrant, value, first, rest)
}

// CannotUpdateFields refuses updating the named fields on rows that match value,
// overriding update rules declared before it for those fields only.
func (rules *Rules[M]) CannotUpdateFields(value Predicate[M], first Field[M], rest ...Field[M]) {
	rules.appendFieldRule(frozenActionUpdate, frozenEffectDeny, value, first, rest)
}
