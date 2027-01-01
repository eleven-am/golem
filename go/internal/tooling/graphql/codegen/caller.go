package codegen

import (
	"bytes"
	"fmt"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/graphql/adaptersurface"
)

func writeGraphQLCaller(body *bytes.Buffer, compilation *ir.CompilationIR, actorType string, markCaller bool) {
	body.WriteString("type golemGeneratedGraphQLCaller[P any] struct {\n")
	body.WriteString("\tpublic *Caller[P]\n")
	fmt.Fprintf(body, "\texecution *golemruntime.CallerMutationExecution[P, %s]\n", actorType)
	body.WriteString("}\n\n")
	if markCaller {
		body.WriteString(adaptersurface.CallerCapabilityDeclaration)
	}
	body.WriteString("func (caller *golemGeneratedGraphQLCaller[P]) GolemGraphQLCallerCapability() {}\n\n")
	body.WriteString("func (caller *golemGeneratedGraphQLCaller[P]) GolemGraphQLCustomCallerValue() any {\n")
	body.WriteString("\tif caller == nil { return nil }; return caller.public\n")
	body.WriteString("}\n\n")
	body.WriteString("func (caller *golemGeneratedGraphQLCaller[P]) GolemGraphQLResolveExtension(resolver any) (any, error) {\n")
	body.WriteString("\tif caller == nil || caller.public == nil { return nil, fmt.Errorf(\"GraphQL caller is unavailable\") }\n")
	body.WriteString("\treturn caller.public.GolemGraphQLResolveExtension(resolver)\n}\n\n")
	body.WriteString("func (caller *golemGeneratedGraphQLCaller[P]) GolemGraphQLBeginReadScope(ctx context.Context) (any, func(), error) {\n")
	body.WriteString("\tif caller == nil || caller.public == nil { return nil, nil, fmt.Errorf(\"GraphQL caller is unavailable\") }\n")
	body.WriteString("\tinner, err := golemruntime.NewReadScope(ctx, caller.public.runtime)\n\tif err != nil { return nil, nil, err }\n")
	body.WriteString("\treturn golemGeneratedReadScope(inner), inner.Close, nil\n}\n\n")
	body.WriteString("func (caller *golemGeneratedGraphQLCaller[P]) GolemGraphQLComputedContext(ctx context.Context) context.Context {\n")
	body.WriteString("\tif caller == nil || caller.public == nil { return ctx }\n\treturn golemruntime.CallerOperationContext(ctx, caller.public.runtime)\n}\n\n")
	if hasCustomOperation(compilation, ir.CustomOperationQuery) {
		body.WriteString("func (caller *golemGeneratedGraphQLCaller[P]) GolemGraphQLCustomContext(ctx context.Context) context.Context {\n")
		body.WriteString("\tif caller == nil || caller.public == nil { return ctx }\n")
		body.WriteString("\treturn golemruntime.CallerOperationContext(ctx, caller.public.runtime)\n")
		body.WriteString("}\n\n")
	}
	if hasCustomOperation(compilation, ir.CustomOperationMutation) {
		body.WriteString("func (caller *golemGeneratedGraphQLCaller[P]) GolemGraphQLDispatchCustomMutation(ctx context.Context, resolver any, run func(context.Context, any) (any, error)) (any, error) {\n")
		body.WriteString("\tif caller == nil || caller.public == nil { return nil, fmt.Errorf(\"GraphQL caller is unavailable\") }\n")
		body.WriteString("\treturn caller.public.GolemGraphQLDispatchCustomMutation(ctx, resolver, run)\n}\n\n")
	}
	if hasPageOperation(compilation) {
		body.WriteString("func (caller *golemGeneratedGraphQLCaller[P]) GolemGraphQLDispatchPage(ctx context.Context, extensionID string, resolver any, arguments map[string]any, input golem.PageInput, run func(context.Context, golem.RuntimePageState, map[string]any) (golem.PageBatch[any], error)) (golem.RuntimePageResult, error) {\n")
		body.WriteString("\tif caller == nil || caller.public == nil { return golem.RuntimePageResult{}, fmt.Errorf(\"GraphQL caller is unavailable\") }\n")
		body.WriteString("\treturn caller.public.GolemGraphQLDispatchPage(ctx, extensionID, resolver, arguments, input, run)\n}\n\n")
	}
	if compilation != nil && len(compilation.Contract.RequiredClientCapabilities()) != 0 {
		body.WriteString("func (caller *golemGeneratedGraphQLCaller[P]) GolemGraphQLSubscribeInvalidation(ctx context.Context, operationID string, arguments map[string]any) (golem.InvalidationStream, error) {\n")
		body.WriteString("\tif caller == nil || caller.public == nil { return nil, fmt.Errorf(\"GraphQL caller is unavailable\") }\n")
		body.WriteString("\treturn golemruntime.CallerInvalidations(ctx, caller.public.runtime, operationID, arguments)\n}\n\n")
	}
	if compilation != nil && compilation.Contract.GraphQLABIVersion >= ir.KeysetGraphQLABIVersion {
		body.WriteString("func (caller *golemGeneratedGraphQLCaller[P]) ExecuteGeneratedListPage(ctx context.Context, request golem.FrozenReadRequest) ([]golem.RuntimeModelRow, error) {\n")
		body.WriteString("\tif caller == nil || caller.public == nil { return nil, fmt.Errorf(\"GraphQL caller is unavailable\") }\n")
		body.WriteString("\treturn caller.public.runtime.ExecuteGeneratedListPage(ctx, request)\n}\n\n")
	}
	body.WriteString("func (caller *golemGeneratedGraphQLCaller[P]) ExecuteFrozenRead(ctx context.Context, request golem.FrozenReadRequest) ([]golem.RuntimeModelRow, error) {\n")
	body.WriteString("\treturn caller.execution.ExecuteFrozenRead(ctx, request)\n")
	body.WriteString("}\n\n")
	body.WriteString("func (caller *golemGeneratedGraphQLCaller[P]) ExecuteFrozenAnalytics(ctx context.Context, request golem.FrozenAnalyticsRequest) ([][]golem.RuntimeAnalyticsCell, error) {\n")
	body.WriteString("\tif caller == nil { return nil, fmt.Errorf(\"GraphQL caller is unavailable\") }\n")
	body.WriteString("\treturn golemruntime.CallerExecuteFrozenAnalytics(ctx, caller.public.runtime, request)\n")
	body.WriteString("}\n\n")
	body.WriteString("func (caller *golemGeneratedGraphQLCaller[P]) ExecuteFrozenMutation(ctx context.Context, request golem.RuntimeMutationRequest) (golem.RuntimeMutationResult, error) {\n")
	body.WriteString("\treturn caller.execution.ExecuteFrozenMutation(ctx, request)\n")
	body.WriteString("}\n\n")
}

func writeGraphQLCallerFactory(body *bytes.Buffer, actorType string, descriptors []string) {
	body.WriteString("func (app *App[P]) golemGeneratedGraphQLAuthenticatePrincipal(ctx context.Context, principal P) error {\n")
	body.WriteString("\tif app == nil || app.runtime == nil { return fmt.Errorf(\"GraphQL application is unavailable\") }\n")
	body.WriteString("\treturn app.runtime.AuthenticatePrincipal(ctx, principal)\n")
	body.WriteString("}\n\n")
	body.WriteString("func (app *App[P]) golemGeneratedGraphQLBeginCaller(ctx context.Context, principal P) (golemgraphql.CallerExecution, error) {\n")
	body.WriteString("\tif app == nil || app.runtime == nil { return nil, fmt.Errorf(\"GraphQL application is unavailable\") }\n")
	body.WriteString("\tcaller, err := app.ForPrincipal(ctx, principal)\n")
	body.WriteString("\tif err != nil { return nil, err }\n")
	body.WriteString("\treturn golemGeneratedGraphQLExecution(caller)\n}\n\n")
	body.WriteString("func golemGeneratedGraphQLExecution[P any](caller *Caller[P]) (golemgraphql.CallerExecution, error) {\n")
	body.WriteString("\tif caller == nil { return nil, fmt.Errorf(\"GraphQL caller is unavailable\") }\n")
	body.WriteString("\texecution, err := golemruntime.NewCallerMutationExecution(caller.runtime")
	for _, descriptor := range descriptors {
		fmt.Fprintf(body, ",\n\t\tgolemruntime.CallerMutationModel[P, %s](%s)", actorType, descriptor)
	}
	body.WriteString(",\n\t)\n")
	body.WriteString("\tif err != nil { return nil, err }\n")
	body.WriteString("\treturn &golemGeneratedGraphQLCaller[P]{public: caller, execution: execution}, nil\n")
	body.WriteString("}\n\n")
}

func writeGraphQLBindingSetup(body *bytes.Buffer, computedBindings []computedBindingSource, customBindings []string) {
	for index, binding := range computedBindings {
		for _, setup := range binding.setup {
			fmt.Fprintf(body, "\t%s\n", setup)
		}
		fmt.Fprintf(body, "\tgolemGeneratedComputedBinding%d, err := %s\n", index, binding.expression)
		body.WriteString("\tif err != nil { return nil, err }\n")
	}
	for index, binding := range customBindings {
		fmt.Fprintf(body, "\tgolemGeneratedCustomBinding%d, err := %s\n", index, binding)
		body.WriteString("\tif err != nil { return nil, err }\n")
	}
}

func writeGraphQLExecutorConfig(body *bytes.Buffer, compilation *ir.CompilationIR, computedBindings []computedBindingSource, customBindings []string) {
	body.WriteString("\t\tBundle: bundle, Limits: config.Limits, BeginCaller: app.golemGeneratedGraphQLBeginCaller, AuthenticatePrincipal: app.golemGeneratedGraphQLAuthenticatePrincipal, ReportInternalError: config.ReportInternalError,\n")
	if compilation != nil && compilation.Contract.DataIncarnation != nil {
		body.WriteString("\t\tDataIncarnationSource: app.runtime,\n")
	}
	if len(computedBindings) != 0 {
		body.WriteString("\t\tComputedBindings: []golemgraphql.ComputedBinding{\n")
		for index := range computedBindings {
			fmt.Fprintf(body, "\t\t\tgolemGeneratedComputedBinding%d,\n", index)
		}
		body.WriteString("\t\t},\n")
	}
	if compilation != nil && len(compilation.Contract.CustomOperations) != 0 {
		body.WriteString("\t\tCustomBindings: []golemgraphql.CustomBinding{\n")
		for index := range customBindings {
			fmt.Fprintf(body, "\t\t\tgolemGeneratedCustomBinding%d,\n", index)
		}
		body.WriteString("\t\t},\n")
	}
}
