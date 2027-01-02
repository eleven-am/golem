package operation

import (
	compileerr "github.com/eleven-am/golem/go/internal/bindingerr"
	compilerir "github.com/eleven-am/golem/go/internal/compiler/ir"
	graphqlbind "github.com/eleven-am/golem/go/internal/graphql/bind"
	selectset "github.com/eleven-am/golem/go/internal/graphql/select"
	readir "github.com/eleven-am/golem/go/internal/read/ir"
	"github.com/vektah/gqlparser/v2/ast"
)

func (c *Compiler) compileQuery(document *ast.QueryDocument, definition *ast.OperationDefinition, variables map[string]any) (Result, error) {
	fields, err := expandRoots(definition.SelectionSet, document.Fragments, variables, map[string]bool{})
	if err != nil {
		return Result{}, err
	}
	if len(fields) == 0 {
		return Result{}, compileerr.New(compileerr.KindEmpty, compileerr.EmptySelection)
	}
	result := Result{Reads: make([]ReadRoot, 0, len(fields))}
	for _, root := range fields {
		if queryMetaRoot(root.field.Name) {
			continue
		}
		binding, ok := c.queries[root.field.Name]
		if !ok {
			analyticsRoot, analyticsOK, analyticsErr := c.analytics.Compile(root.field, document.Fragments, variables)
			if analyticsErr != nil {
				return Result{}, compileerr.Root(analyticsErr, root.responseName)
			}
			if analyticsOK {
				analyticsRoot.ResponseName = root.responseName
				result.Analytics = append(result.Analytics, analyticsRoot)
				result.Order = append(result.Order, RootRef{Kind: RootAnalytics, Index: len(result.Analytics) - 1})
				continue
			}
			custom, customErr := c.compileCustom(root, compilerir.CustomOperationQuery, document.Fragments, variables)
			if customErr != nil {
				return Result{}, compileerr.Root(customErr, root.responseName)
			}
			result.Custom = append(result.Custom, custom)
			result.Order = append(result.Order, RootRef{Kind: RootCustomQuery, Index: len(result.Custom) - 1})
			continue
		}
		selectionRequest := selectset.Request{
			Compilation:  c.compilation,
			Model:        binding.model,
			Selections:   root.selections,
			Fragments:    document.Fragments,
			Variables:    variables,
			MaxDepth:     c.limits.Depth,
			MaxFields:    c.limits.Fields,
			MaxAliases:   c.limits.Aliases,
			MaxListItems: c.limits.ListItems,
			Child: func(target compilerir.ModelID, field *ast.Field, selections []readir.Selection) (readir.Request, error) {
				return c.binder.Child(target, field, selections, variables)
			},
			Count: func(target compilerir.ModelID, field *ast.Field) (readir.Request, error) {
				return c.binder.Count(target, field, variables)
			},
		}
		if binding.operation == readir.FindMany {
			page, err := c.compileGeneratedPage(root, selectionRequest, variables)
			if err != nil {
				return Result{}, compileerr.Root(err, root.responseName)
			}
			result.Reads = append(result.Reads, page)
			result.Order = append(result.Order, RootRef{Kind: RootRead, Index: len(result.Reads) - 1})
			continue
		}
		selected, selectErr := selectset.Compile(selectionRequest)
		if selectErr != nil {
			return Result{}, compileerr.Root(selectErr, root.responseName)
		}
		arguments, argumentErr := values(root.field, variables)
		if argumentErr != nil {
			return Result{}, compileerr.Root(argumentErr, root.responseName)
		}
		request, bindErr := c.binder.Query(graphqlbind.QueryInput{Operation: binding.operation, Model: binding.model, Arguments: arguments, Selections: selected.Selections})
		if bindErr != nil {
			return Result{}, compileerr.Root(bindErr, root.responseName)
		}
		frozen, freezeErr := c.freezeRequest(request)
		if freezeErr != nil {
			return Result{}, compileerr.Root(freezeErr, root.responseName)
		}
		result.Reads = append(result.Reads, ReadRoot{ResponseName: root.responseName, Model: binding.model, Operation: binding.operation, Request: request, Frozen: frozen, Slots: selectset.StableSlots(selected.Slots)})
		result.Order = append(result.Order, RootRef{Kind: RootRead, Index: len(result.Reads) - 1})
	}
	return result, nil
}

func queryMetaRoot(name string) bool {
	return name == "__schema" || name == "__type" || name == "__typename"
}
