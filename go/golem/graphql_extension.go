package golem

import (
	"fmt"
	"time"
)

// GraphQLModel is the compile-time destination for GraphQL declarations owned
// by one model. DefineGraphQL methods are statically interpreted; values of
// this type are never used to build a schema at runtime.
type GraphQLModel[M any] struct{ _ func() M }

// GraphQLSchema is the compile-time destination for application-owned query
// and mutation roots. Its closed declaration functions deliberately provide no
// database, transaction, System, or raw-SQL capability.
type GraphQLSchema struct{ _ graphqlSchemaMarker }

// ExtensionReceiver registers R, a concrete pointer type, as an
// application-owned handler whose methods may be named as resolvers, as in
// (*Handlers)(nil).Greeting. After regeneration the instance is supplied through
// the generated configuration's Extensions field, and startup fails when a
// required instance is missing. It is declared in the schema's DefineGraphQL
// function. The golem compiler reads the call from source; calling it has no
// run-time effect.
func ExtensionReceiver[R any](_ *GraphQLSchema) {}

type graphqlSchemaMarker struct{}

// Output explicitly publishes a named Go struct as a GraphQL output type.
// Registrations are interpreted statically before resolver signatures.
// Registration in DefineOperations makes the type available only to MCP.
// Scalar members are resolver-owned disclosures. Embedded Row members are
// reloaded under caller authorization; ObjectRowGate can also gate their siblings.
func Output[T any, Destination customOperationDestination](_ Destination, _ string, _ ...GraphQLObjectOption) {
}

// Input registers a named Go struct as a GraphQL input type. In
// DefineOperations the registration is private to MCP.
func Input[T any, Destination customOperationDestination](_ Destination, _ string, _ ...GraphQLInputOption) {
}

// GraphQLInputOption is sealed to static input-object declarations.
type GraphQLInputOption interface{ graphqlInputOption() }
type graphqlInputOption struct{}

func (graphqlInputOption) graphqlInputOption() {}

// InputOneOf requires exactly one supplied, non-null member. Every member of
// the registered input must be nullable, matching GraphQL's @oneOf contract.
func InputOneOf() GraphQLInputOption { return graphqlInputOption{} }

// GraphQLObjectOption is sealed to static output-field and row-gate declarations.
type GraphQLObjectOption interface{ graphqlObjectOption() }
type graphqlObjectOption struct{}

func (graphqlObjectOption) graphqlObjectOption() {}

// ObjectFieldMaxItems bounds an output list field by its Go field name.
// Nested lists require one positive maximum per level, from outermost inward.
func ObjectFieldMaxItems(_ string, _ uint32, _ ...uint32) GraphQLObjectOption {
	return graphqlObjectOption{}
}

// ObjectRowGate omits an output object when the named Go Row field is absent
// or unreadable by the caller, even if the client did not select that field.
func ObjectRowGate(_ string) GraphQLObjectOption { return graphqlObjectOption{} }

// GraphQLResultType is sealed to the constructors in this package. A schema
// declaration therefore cannot smuggle an arbitrary named GraphQL type into
// the compiler.
type GraphQLResultType interface{ graphqlResultType() }

// GraphQLType retains its Go result witness while keeping the transport
// representation private. The compiler derives its ContractIR type tree from
// the constructor call and its type arguments, never from runtime reflection.
type GraphQLType[T any] struct {
	nonNull bool
	_       func() T
}

func (GraphQLType[T]) graphqlResultType() {}

// NonNull returns the same closed GraphQL type with explicit non-null output
// semantics. For a direct built-in scalar, NonNull requires the constructor's
// exact Go value type. Other result types are nullable unless marked NonNull.
func (value GraphQLType[T]) NonNull() GraphQLType[T] {
	value.nonNull = true
	return value
}

// GraphQLBoolean is the GraphQL Boolean type, for a bool or *bool result.
func GraphQLBoolean() GraphQLType[bool] { return GraphQLType[bool]{} }

// GraphQLInt is the GraphQL Int type, for an int32 result.
func GraphQLInt() GraphQLType[int32] { return GraphQLType[int32]{} }

// GraphQLFloat is the GraphQL Float type, for a float64 result.
func GraphQLFloat() GraphQLType[float64] { return GraphQLType[float64]{} }

// GraphQLString is the GraphQL String type, for a string result.
func GraphQLString() GraphQLType[string] { return GraphQLType[string]{} }

// GraphQLBigInt is Golem's BigInt scalar, for an int64 result.
func GraphQLBigInt() GraphQLType[int64] { return GraphQLType[int64]{} }

// GraphQLDecimal is Golem's Decimal scalar, for a Decimal result.
func GraphQLDecimal() GraphQLType[Decimal] { return GraphQLType[Decimal]{} }

// GraphQLUUID is Golem's UUID scalar, for a UUID result.
func GraphQLUUID() GraphQLType[UUID] { return GraphQLType[UUID]{} }

// GraphQLDate is Golem's Date scalar, for a Date result.
func GraphQLDate() GraphQLType[Date] { return GraphQLType[Date]{} }

// GraphQLTime is Golem's Time scalar, for a Time result.
func GraphQLTime() GraphQLType[Time] { return GraphQLType[Time]{} }

// GraphQLDateTime is Golem's DateTime scalar, for a time.Time result.
func GraphQLDateTime() GraphQLType[time.Time] { return GraphQLType[time.Time]{} }

// GraphQLBytes is Golem's Bytes scalar, for a []byte result.
func GraphQLBytes() GraphQLType[[]byte] { return GraphQLType[[]byte]{} }

// GraphQLJSON is Golem's JSON scalar, for a JSON[any] result.
func GraphQLJSON() GraphQLType[JSON[any]] { return GraphQLType[JSON[any]]{} }

// GraphQLObject, GraphQLOutput, GraphQLEnum, and GraphQLList form the closed composite output
// vocabulary. Registration and enum declarations are validated by the static
// compiler before these become ContractIR.
func GraphQLObject[M any]() GraphQLType[Row[M]] { return GraphQLType[Row[M]]{} }

// GraphQLOutput references a Go struct explicitly registered with Output.
// It uses the same DTO contract for computed fields and custom operations.
// T may be a pointer to that struct; NonNull then rejects nil results.
func GraphQLOutput[T any]() GraphQLType[T] { return GraphQLType[T]{} }

// GraphQLEnum is the GraphQL type of enum E, a string type declared with
// DefineEnum.
func GraphQLEnum[E ~string]() GraphQLType[E] { return GraphQLType[E]{} }

// GraphQLList is a GraphQL list of element holding at most the given number of
// items, a constant of at least 1. A resolver that returns more fails with
// LIMIT_EXCEEDED; the list is never shortened.
func GraphQLList[T any](_ GraphQLType[T], _ uint32) GraphQLType[[]T] {
	return GraphQLType[[]T]{}
}

// ComputedOption is sealed to dependency declarations. Batch configuration is
// expressed by BatchedComputedField so a scalar key and typed loader are always
// present together.
type ComputedOption[M any] interface{ computedOption(M) }
type computedOption[M any] struct{ _ func() M }

func (computedOption[M]) computedOption(M) {}

// Requires declares the exact scalar or relation handles that must be added to
// the authorized projection when (and only when) this computed field is
// selected.
func Requires[M any](_ Field[M], _ ...Field[M]) ComputedOption[M] {
	return computedOption[M]{}
}

// ComputedField declares a model-attached field. The compiler validates the
// resolver's context, public Row[M], typed argument struct, result, and error
// signature; the shell intentionally performs no runtime registration. In the
// generated SDL it is a field of the model's type whose arguments are the
// argument struct's fields and whose type is the declared GraphQLResultType, as
// in publishedAt: DateTime. A direct built-in scalar uses its
// constructor's Go type for non-null output or a pointer to that type for
// nullable output. A nil pointer resolves to GraphQL null. NonNull requires
// the value type. This rule also applies to the values in a batch loader map.
func ComputedField[M, Resolver any](_ *GraphQLModel[M], _ string, _ GraphQLResultType, _ Resolver, _ ...ComputedOption[M]) {
}

// BatchedComputedField declares an executor-dispatched computed field. Key is
// constrained to a generated scalar column and Loader remains statically typed;
// the compiler validates its []K input and exact key-to-result output contract.
// It renders in the generated SDL like ComputedField; for example the social
// example's batched displayCode field renders as displayCode(prefix: String!): String!.
func BatchedComputedField[M any, K comparable, Loader any](_ *GraphQLModel[M], _ string, _ GraphQLResultType, _ ScalarColumn[M, K], _ Loader, _ uint32, _ ...ComputedOption[M]) {
}

// BatchedComputedFieldWithCacheKey is the explicit-codec form used when K's
// Go equality is not the desired canonical cache identity. The codec is typed
// to K and statically required to return a stable string or an error.
func BatchedComputedFieldWithCacheKey[M any, K comparable, Loader any](_ *GraphQLModel[M], _ string, _ GraphQLResultType, _ ScalarColumn[M, K], _ Loader, _ func(K) (string, error), _ uint32, _ ...ComputedOption[M]) {
}

type customOperationDestination interface {
	*GraphQLSchema | *Operations
}

// Query and Mutation are the only custom-root constructors. Their resolver
// signatures are statically required to receive context.Context followed by
// the generated *Caller[Principal] and a typed argument struct. In particular,
// no declaration API exists for System, DB, Tx, or raw SQL capabilities. In the
// generated SDL a public Query is a field of type Query whose arguments are the argument
// struct's fields, as in searchPosts(take: Int!, where: PostWhereInput!): [Post!]!.
// In DefineOperations, pass ExposeGraphQL(), MCP(), or both to select transports.
func Query[Resolver any, Destination customOperationDestination](_ Destination, _ string, _ Resolver, _ ...CustomOption) {
}

// Mutation declares a custom mutation named name. resolver is a
// package function or a method of a type registered with ExtensionReceiver, with
// signature func(context.Context, *Caller[P], Args) (R, error). It is declared
// in DefineGraphQL or in DefineOperations with explicit transports. The resolver may be named in
// golem.Within to grant it writes. In the generated SDL it is a field of type
// Mutation whose arguments are Args' fields and whose type is R's, as in
// publishPost(fail: Boolean!, postID: UUID!): BigInt!; an Args struct with no
// fields renders as name: Type with no parentheses. Under WithoutGraphQL it is
// not a root, but Mutate still runs it. The golem compiler reads the call from
// source; calling it has no run-time effect.
func Mutation[Resolver any, Destination customOperationDestination](_ Destination, _ string, _ Resolver, _ ...CustomOption) {
}

// CustomOption configures Query or Mutation. MaxItems bounds list results.
// ExposeGraphQL and MCP select transports in DefineOperations. A public Query
// can use InvalidateRows and InvalidateFacts.
type CustomOption interface{ customOption() }
type customOption struct{}

func (customOption) customOption() {}

// MaxItems declares the most items each list level of a custom root's result may
// hold, one constant of at least 1 per level, outermost first. A resolver that
// returns more fails with LIMIT_EXCEEDED, and for a mutation, whose writes are
// already committed, with COMMITTED_RESULT_UNAVAILABLE. Generation fails when
// the count of values differs from the result's list depth or the result is not
// a list.
func MaxItems(_ uint32, _ ...uint32) CustomOption { return customOption{} }

type maskedDependencyError struct {
	field      string
	dependency string
}

func (value maskedDependencyError) Error() string {
	return fmt.Sprintf("computed field %s cannot read masked dependency %s", value.field, value.dependency)
}

func (maskedDependencyError) GolemMaskedDependency() {}

// MaskedDependency is the stable resolver error for a dependency which the
// caller's field policy withheld. It does not grant access to the private row.
func MaskedDependency(field, dependency string) error {
	return maskedDependencyError{field: field, dependency: dependency}
}
