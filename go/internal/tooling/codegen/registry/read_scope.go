package registry

import (
	"bytes"
	"fmt"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	fulltextcontract "github.com/eleven-am/golem/go/internal/fulltext/contract"
	semanticcontract "github.com/eleven-am/golem/go/internal/semantic/contract"
)

func emitReadScopeSurface(source *bytes.Buffer, actorType, contextAlias, golemAlias, runtimeAlias, embeddingAlias string, models []ir.ModelDeclIR, aliases map[string]string, contracts map[ir.ModelID]ir.ModelContractIR, semantic map[ir.ModelID][]semanticcontract.Index, fulltext map[ir.ModelID][]fulltextcontract.Index) {
	source.WriteString("\ntype ReadScope[P any] struct {\n")
	for _, model := range models {
		fmt.Fprintf(source, "\t%s ReadScope%sClient[P]\n", pluralName(model.LogicalName), model.Go.Name)
	}
	source.WriteString("}\n")
	fmt.Fprintf(source, "func golemGeneratedReadScope[P any](inner *%s.ReadScope[P, %s]) *ReadScope[P] {\n\tresult := &ReadScope[P]{}\n", runtimeAlias, actorType)
	for _, model := range models {
		fmt.Fprintf(source, "\tresult.%s = ReadScope%sClient[P]{runtime: inner}\n", pluralName(model.LogicalName), model.Go.Name)
	}
	source.WriteString("\treturn result\n}\n")
	for _, model := range models {
		modelType := model.Go.Name
		descriptor := "GolemGenerated" + model.Go.Name + "Descriptor"
		if alias := aliases[model.Go.PackagePath]; alias != "" {
			modelType = alias + "." + modelType
			descriptor = alias + "." + descriptor
		}
		fmt.Fprintf(source, "\ntype ReadScope%sClient[P any] struct { runtime *%s.ReadScope[P, %s] }\n", model.Go.Name, runtimeAlias, actorType)
		emitReadClientMethods(source, "ReadScope", model.Go.Name, modelType, contextAlias, golemAlias, runtimeAlias, descriptor)
		emitAnalyticsClientMethods(source, "ReadScope", model.Go.Name, modelType, contextAlias, golemAlias, runtimeAlias, descriptor, contractHasRelationDimensions(contracts[model.ID]))
		if contracts[model.ID].ScopedReads {
			emitScopedClientMethod(source, "ReadScope", model.Go.Name, modelType, contextAlias, golemAlias, runtimeAlias, descriptor)
		}
		emitSemanticClientMethods(source, "ReadScope", model.Go.Name, modelType, contextAlias, golemAlias, runtimeAlias, embeddingAlias, descriptor, semantic[model.ID])
		emitFullTextClientMethods(source, "ReadScope", model.Go.Name, modelType, contextAlias, golemAlias, runtimeAlias, descriptor, fulltext[model.ID])
	}
}

func emitReadClientMethods(source *bytes.Buffer, prefix, modelName, modelType, contextAlias, golemAlias, runtimeAlias, descriptor string) {
	fmt.Fprintf(source, "func (client %s%sClient[P]) FindMany(ctx %s.Context, options ...%s.ReadOption[%s]) ([]%s.Row[%s], error) { return %s.%sFindMany(ctx, client.runtime, %s, options...) }\n", prefix, modelName, contextAlias, golemAlias, modelType, golemAlias, modelType, runtimeAlias, prefix, descriptor)
	fmt.Fprintf(source, "func (client %s%sClient[P]) FindFirst(ctx %s.Context, options ...%s.ReadOption[%s]) (%s.Row[%s], bool, error) { return %s.%sFindFirst(ctx, client.runtime, %s, options...) }\n", prefix, modelName, contextAlias, golemAlias, modelType, golemAlias, modelType, runtimeAlias, prefix, descriptor)
	fmt.Fprintf(source, "func (client %s%sClient[P]) FindUnique(ctx %s.Context, selector %s.UniqueSelectorValue[%s], options ...%s.ReadOption[%s]) (%s.Row[%s], error) { return %s.%sFindUnique(ctx, client.runtime, %s, selector, options...) }\n", prefix, modelName, contextAlias, golemAlias, modelType, golemAlias, modelType, golemAlias, modelType, runtimeAlias, prefix, descriptor)
	fmt.Fprintf(source, "func (client %s%sClient[P]) Count(ctx %s.Context, options ...%s.ReadOption[%s]) (int64, error) { return %s.%sCount(ctx, client.runtime, %s, options...) }\n", prefix, modelName, contextAlias, golemAlias, modelType, runtimeAlias, prefix, descriptor)
}

func emitFullTextClientMethods(source *bytes.Buffer, prefix, modelName, modelType, contextAlias, golemAlias, runtimeAlias, descriptor string, indexes []fulltextcontract.Index) {
	for _, index := range indexes {
		method := fullTextSearchMethodName(index.Name)
		fmt.Fprintf(source, "func (client %s%sClient[P]) %s(ctx %s.Context, query string, take int, where ...%s.Predicate[%s]) ([]%s.FullTextResult[%s], error) { return %s.%sTextSearch(ctx, client.runtime, %s, %q, query, take, where...) }\n", prefix, modelName, method, contextAlias, golemAlias, modelType, golemAlias, modelType, runtimeAlias, prefix, descriptor, index.Name)
		fmt.Fprintf(source, "func (client %s%sClient[P]) %sSelect(ctx %s.Context, query string, take int, projection %s.Projection[%s], where ...%s.Predicate[%s]) ([]%s.FullTextResult[%s], error) { return %s.%sTextSearchSelect(ctx, client.runtime, %s, %q, query, take, projection, where...) }\n", prefix, modelName, method, contextAlias, golemAlias, modelType, golemAlias, modelType, golemAlias, modelType, runtimeAlias, prefix, descriptor, index.Name)
		fmt.Fprintf(source, "func (client %s%sClient[P]) %sWith(ctx %s.Context, query string, take int, options %s.TextSearchOptions[%s]) ([]%s.FullTextResult[%s], error) { return %s.%sTextSearchWith(ctx, client.runtime, %s, %q, query, take, options) }\n", prefix, modelName, method, contextAlias, golemAlias, modelType, golemAlias, modelType, runtimeAlias, prefix, descriptor, index.Name)
	}
}
