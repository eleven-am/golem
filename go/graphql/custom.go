package graphql

import (
	"bytes"
	"context"
	"fmt"
	"reflect"

	"github.com/eleven-am/golem/go/golem"
	compileerr "github.com/eleven-am/golem/go/internal/bindingerr"
	compilerir "github.com/eleven-am/golem/go/internal/compiler/ir"
	graphqlcustom "github.com/eleven-am/golem/go/internal/operationargs"
	policyschema "github.com/eleven-am/golem/go/internal/policy/schema"
)

// CustomOperation is the closed public custom-root vocabulary.
type CustomOperation string

const (
	CustomQuery    CustomOperation = "query"
	CustomMutation CustomOperation = "mutation"
)

// CustomBindingSpec is emitted from one statically interpreted AttachedMethod.
// The runtime registry matches every field against canonical ContractIR before
// any resolver becomes callable.
type CustomBindingSpec struct {
	ExtensionID     string
	ResolverPackage string
	ResolverName    string
}

// CustomArgument is one already-coerced exact value in declaration order.
// Generated glue converts it into the statically known application Args field.
type CustomArgument struct {
	name    string
	value   any
	present bool
}

func (argument CustomArgument) Name() string { return argument.name }
func (argument CustomArgument) Value() any   { return cloneCustomValue(argument.value) }

func CustomArgumentValue[T any](arguments []CustomArgument, name string) (T, bool) {
	var zero T
	for _, argument := range arguments {
		if argument.name != name {
			continue
		}
		value, ok := argument.Value().(T)
		return value, ok
	}
	return zero, false
}

type CustomArgumentDecoder[A any] func([]CustomArgument) (A, error)
type CustomResultEncoder[R any] func(R) (any, error)

type extensionInvocationOwner interface {
	GolemGraphQLResolveExtension(any) (any, error)
}

func customInvocation[F any](caller any, declaration F, required bool) (F, error) {
	owner, bound := caller.(extensionInvocationOwner)
	if !bound {
		if required {
			var zero F
			return zero, fmt.Errorf("GraphQL extension requires its application receiver")
		}
		return declaration, nil
	}
	value, err := owner.GolemGraphQLResolveExtension(declaration)
	if err != nil {
		var zero F
		return zero, err
	}
	invoke, valid := value.(F)
	if !valid {
		var zero F
		return zero, fmt.Errorf("GraphQL extension binding does not match its declaration")
	}
	return invoke, nil
}

// CustomBinding is opaque generated glue. Its invocation receives exactly the
// caller object supplied for this execution; no System/DB/Tx/raw-SQL channel is
// present in the registry API. Explicit transactions remain methods on Caller.
type CustomBinding struct {
	extensionID string
	operation   CustomOperation
	resolver    compilerir.AttachedMethodIR
	invoke      func(context.Context, any, []CustomArgument) (any, error)
	page        bool
}

func BindCustomQuery[C, A, R any](spec CustomBindingSpec, decode CustomArgumentDecoder[A], resolver func(context.Context, C, A) (R, error), encode CustomResultEncoder[R]) (CustomBinding, error) {
	return bindCustom(CustomQuery, spec, decode, resolver, encode, false)
}

func BindCustomMutation[C, A, R any](spec CustomBindingSpec, decode CustomArgumentDecoder[A], resolver func(context.Context, C, A) (R, error), encode CustomResultEncoder[R]) (CustomBinding, error) {
	return bindCustom(CustomMutation, spec, decode, resolver, encode, false)
}

func bindCustom[C, A, R any](operation CustomOperation, spec CustomBindingSpec, decode CustomArgumentDecoder[A], resolver func(context.Context, C, A) (R, error), encode CustomResultEncoder[R], instance bool) (CustomBinding, error) {
	if spec.ExtensionID == "" || spec.ResolverPackage == "" || spec.ResolverName == "" || decode == nil || resolver == nil || encode == nil {
		return CustomBinding{}, fmt.Errorf("GraphQL custom binding requires static identity, decoder, resolver, and result encoder")
	}
	kind := "custom" + string(operation)
	return CustomBinding{
		extensionID: spec.ExtensionID,
		operation:   operation,
		resolver:    compilerir.AttachedMethodIR{PackagePath: spec.ResolverPackage, Name: spec.ResolverName, Kind: kind},
		invoke: func(ctx context.Context, rawCaller any, arguments []CustomArgument) (any, error) {
			invoke, err := customInvocation(rawCaller, resolver, instance)
			if err != nil {
				return nil, err
			}
			if dispatcher, ok := rawCaller.(customMutationDispatcher); ok && operation == CustomMutation {
				typed, err := decode(cloneCustomArguments(arguments))
				if err != nil {
					return nil, fmt.Errorf("GraphQL custom arguments: %w", err)
				}
				dispatched, err := dispatcher.GolemGraphQLDispatchCustomMutation(ctx, resolver, func(ctx context.Context, scoped any) (any, error) {
					caller, ok := scoped.(C)
					if !ok {
						return nil, fmt.Errorf("GraphQL custom resolver caller type does not match generated binding")
					}
					return invoke(ctx, caller, typed)
				})
				if err != nil {
					return nil, err
				}
				value, ok := dispatched.(R)
				if !ok && dispatched != nil {
					return nil, &CustomResultError{cause: fmt.Errorf("GraphQL custom resolver result type does not match generated binding")}
				}
				return encodeCustomResult(encode, value)
			}
			if scoper, ok := rawCaller.(customContextScoper); ok {
				ctx = scoper.GolemGraphQLCustomContext(ctx)
			}
			if provider, ok := rawCaller.(interface{ GolemGraphQLCustomCallerValue() any }); ok {
				rawCaller = provider.GolemGraphQLCustomCallerValue()
			}
			caller, ok := rawCaller.(C)
			if !ok {
				return nil, fmt.Errorf("GraphQL custom resolver caller type does not match generated binding")
			}
			typed, err := decode(cloneCustomArguments(arguments))
			if err != nil {
				return nil, fmt.Errorf("GraphQL custom arguments: %w", err)
			}
			value, err := invoke(ctx, caller, typed)
			if err != nil {
				return nil, err
			}
			return encodeCustomResult(encode, value)
		},
	}, nil
}

func encodeCustomResult[R any](encode CustomResultEncoder[R], value R) (any, error) {
	encoded, err := encode(value)
	if err != nil {
		return nil, &CustomResultError{cause: err}
	}
	return encoded, nil
}

type CustomResultError struct{ cause error }

func (failure *CustomResultError) Error() string { return failure.cause.Error() }

func (failure *CustomResultError) Unwrap() error { return failure.cause }

type customContextScoper interface {
	GolemGraphQLCustomContext(context.Context) context.Context
}

type customMutationDispatcher interface {
	GolemGraphQLDispatchCustomMutation(context.Context, any, func(context.Context, any) (any, error)) (any, error)
}

// CustomRegistry is immutable process-wide binding metadata. ForCaller creates
// a request-scoped execution carrying only the generated caller value.
type CustomRegistry struct {
	contract *graphqlcustom.Registry
	bindings map[compilerir.ExtensionID]CustomBinding
}

// CustomCallerCapability is implemented by runtime Caller and by the generated
// application Caller wrapper. System, DB, and transaction handles do not
// implement it and therefore cannot be installed into custom execution.
type CustomCallerCapability interface {
	GolemGraphQLCallerCapability()
}

func NewCustomRegistry(bundle golem.SchemaBundle, supplied ...CustomBinding) (*CustomRegistry, error) {
	compilation, err := policyschema.DecodeActive(bundle)
	if err != nil {
		return nil, err
	}
	return newCustomRegistry(compilation, supplied...)
}

func newCustomRegistry(compilation compilerir.CompilationIR, supplied ...CustomBinding) (*CustomRegistry, error) {
	contract, err := graphqlcustom.New(compilation)
	if err != nil {
		return nil, err
	}
	bindings := make(map[compilerir.ExtensionID]CustomBinding, len(supplied))
	for _, binding := range supplied {
		id := compilerir.ExtensionID(binding.extensionID)
		if id == "" || binding.invoke == nil {
			return nil, fmt.Errorf("GraphQL custom binding is incomplete")
		}
		if _, duplicate := bindings[id]; duplicate {
			return nil, fmt.Errorf("GraphQL custom binding %s is duplicated", id)
		}
		operation, present := contract.Contract(id)
		if !present {
			return nil, fmt.Errorf("GraphQL custom binding %s is absent from ContractIR", id)
		}
		if compilerir.CustomOperationKind(binding.operation) != operation.Operation || binding.resolver != operation.Resolver {
			return nil, fmt.Errorf("GraphQL custom binding %s does not match its attached resolver", id)
		}
		if binding.page != (operation.Pagination != nil) {
			return nil, fmt.Errorf("GraphQL custom binding %s does not match its registered page dispatch", id)
		}
		bindings[id] = binding
	}
	for _, operation := range contract.Operations() {
		if _, present := bindings[operation.ExtensionID]; !present {
			return nil, fmt.Errorf("GraphQL custom operation %s has no generated binding", operation.Name)
		}
	}
	return &CustomRegistry{contract: contract, bindings: bindings}, nil
}

type CallerCustomExecution struct {
	registry *CustomRegistry
	caller   CustomCallerCapability
}

func (registry *CustomRegistry) ForCaller(caller CustomCallerCapability) (*CallerCustomExecution, error) {
	if registry == nil || registry.contract == nil || caller == nil {
		return nil, fmt.Errorf("GraphQL custom execution requires registry and caller")
	}
	value := reflect.ValueOf(caller)
	if value.Kind() == reflect.Pointer && value.IsNil() {
		return nil, fmt.Errorf("GraphQL custom execution caller is nil")
	}
	return &CallerCustomExecution{registry: registry, caller: caller}, nil
}

type CustomResult struct {
	value any
	page  *golem.RuntimePageResult
}

func (result CustomResult) Value() any { return cloneCustomValue(result.value) }

// Execute invokes the matched generated resolver exactly once. Mutation
// execution deliberately adds no implicit transaction and performs no replay.
func (execution *CallerCustomExecution) Execute(ctx context.Context, operation CustomOperation, name string, arguments map[string]any) (CustomResult, error) {
	if execution == nil || execution.registry == nil || execution.registry.contract == nil || execution.caller == nil {
		return CustomResult{}, fmt.Errorf("GraphQL custom caller execution is unavailable")
	}
	if ctx == nil {
		return CustomResult{}, fmt.Errorf("GraphQL custom execution context is required")
	}
	request, err := execution.registry.contract.Prepare(compilerir.CustomOperationKind(operation), name, arguments)
	if err != nil {
		return CustomResult{}, compileerr.Invariant(err)
	}
	binding := execution.registry.bindings[request.ExtensionID()]
	if binding.invoke == nil {
		return CustomResult{}, fmt.Errorf("GraphQL custom binding %s is unavailable", request.ExtensionID())
	}
	internalArguments := request.Arguments()
	publicArguments := make([]CustomArgument, len(internalArguments))
	for index, argument := range internalArguments {
		publicArguments[index] = CustomArgument{name: argument.Name(), value: argument.Value(), present: argument.Present()}
	}
	value, err := binding.invoke(ctx, execution.caller, publicArguments)
	if err != nil {
		return CustomResult{}, err
	}
	var page *golem.RuntimePageResult
	if wrapped, ok := value.(pageCustomValue); ok {
		if !binding.page {
			return CustomResult{}, &CustomResultError{cause: fmt.Errorf("ordinary custom result contains page state")}
		}
		value, page = wrapped.value, &wrapped.pending
	} else if binding.page {
		return CustomResult{}, &CustomResultError{cause: fmt.Errorf("page result has no registered runtime state")}
	}
	finished, err := execution.registry.contract.Finish(request, value)
	if err != nil {
		return CustomResult{}, &CustomResultError{cause: err}
	}
	return CustomResult{value: finished.Value(), page: page}, nil
}

func cloneCustomArguments(values []CustomArgument) []CustomArgument {
	result := make([]CustomArgument, len(values))
	for index, value := range values {
		result[index] = CustomArgument{name: value.name, value: cloneCustomValue(value.value), present: value.present}
	}
	return result
}

func cloneCustomValue(value any) any {
	switch typed := value.(type) {
	case []byte:
		return bytes.Clone(typed)
	case []any:
		result := make([]any, len(typed))
		for index, item := range typed {
			result[index] = cloneCustomValue(item)
		}
		return result
	case map[string]any:
		result := make(map[string]any, len(typed))
		for key, item := range typed {
			result[key] = cloneCustomValue(item)
		}
		return result
	default:
		return value
	}
}
