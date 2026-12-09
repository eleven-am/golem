package runtime

import (
	"context"
	"fmt"

	"github.com/eleven-am/golem/go/embedding"
	"github.com/eleven-am/golem/go/golem"
)

type ReadScope[P, A any] struct {
	caller *Caller[P, A]
	ctx    context.Context
	cancel context.CancelFunc
	usage  *usageGate
}

func NewReadScope[P, A any](ctx context.Context, caller *Caller[P, A]) (*ReadScope[P, A], error) {
	if ctx == nil || caller == nil || caller.app == nil || caller.policies == nil || caller.executor == nil || caller.execution == 0 {
		return nil, fmt.Errorf("computed read scope requires an authorized caller and execution context")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return newReadScope(ctx, caller), nil
}

func newReadScope[P, A any](ctx context.Context, caller *Caller[P, A]) *ReadScope[P, A] {
	owned, cancel := context.WithCancel(ctx)
	return &ReadScope[P, A]{caller: caller, ctx: owned, cancel: cancel, usage: (&usageGate{}).init()}
}

func (scope *ReadScope[P, A]) Close() {
	if scope == nil {
		return
	}
	if scope.cancel != nil {
		scope.cancel()
	}
	if scope.usage != nil {
		scope.usage.close()
	}
}

func (scope *ReadScope[P, A]) acquire(ctx context.Context) (context.Context, func(), error) {
	if scope == nil || ctx == nil || scope.caller == nil || scope.ctx == nil || scope.usage == nil {
		return nil, nil, fmt.Errorf("computed read scope is unavailable")
	}
	if !scope.usage.enter() {
		return nil, nil, fmt.Errorf("computed read scope is closed")
	}
	if err := scope.ctx.Err(); err != nil {
		scope.usage.leave()
		return nil, nil, err
	}
	if err := ctx.Err(); err != nil {
		scope.usage.leave()
		return nil, nil, err
	}
	owned, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(scope.ctx, cancel)
	return owned, func() { stop(); cancel(); scope.usage.leave() }, nil
}

func ReadScopeFindMany[P, A, M any](ctx context.Context, scope *ReadScope[P, A], descriptor golem.ModelDescriptor[M], options ...golem.ReadOption[M]) ([]golem.Row[M], error) {
	ctx, release, err := scope.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	return CallerFindMany(ctx, scope.caller, descriptor, options...)
}

func ReadScopeFindFirst[P, A, M any](ctx context.Context, scope *ReadScope[P, A], descriptor golem.ModelDescriptor[M], options ...golem.ReadOption[M]) (golem.Row[M], bool, error) {
	ctx, release, err := scope.acquire(ctx)
	if err != nil {
		return golem.Row[M]{}, false, err
	}
	defer release()
	return CallerFindFirst(ctx, scope.caller, descriptor, options...)
}

func ReadScopeFindUnique[P, A, M any](ctx context.Context, scope *ReadScope[P, A], descriptor golem.ModelDescriptor[M], selector golem.UniqueSelectorValue[M], options ...golem.ReadOption[M]) (golem.Row[M], error) {
	ctx, release, err := scope.acquire(ctx)
	if err != nil {
		return golem.Row[M]{}, err
	}
	defer release()
	return CallerFindUnique(ctx, scope.caller, descriptor, selector, options...)
}

func ReadScopeCount[P, A, M any](ctx context.Context, scope *ReadScope[P, A], descriptor golem.ModelDescriptor[M], options ...golem.ReadOption[M]) (int64, error) {
	ctx, release, err := scope.acquire(ctx)
	if err != nil {
		return 0, err
	}
	defer release()
	return CallerCount(ctx, scope.caller, descriptor, options...)
}

func ReadScopeAggregate[P, A, M any](ctx context.Context, scope *ReadScope[P, A], descriptor golem.ModelDescriptor[M], request golem.AggregateRequest[M]) (golem.AggregateResult[M], error) {
	ctx, release, err := scope.acquire(ctx)
	if err != nil {
		return golem.AggregateResult[M]{}, err
	}
	defer release()
	return CallerAggregate(ctx, scope.caller, descriptor, request)
}

func ReadScopeGroupBy[P, A, M any](ctx context.Context, scope *ReadScope[P, A], descriptor golem.ModelDescriptor[M], request golem.GroupRequest[M]) ([]golem.GroupRow[M], error) {
	ctx, release, err := scope.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	return CallerGroupBy(ctx, scope.caller, descriptor, request)
}

func ReadScopeRelationGroupBy[P, A, M any](ctx context.Context, scope *ReadScope[P, A], descriptor golem.ModelDescriptor[M], request golem.RelationGroupRequest[M]) ([]golem.RelationGroupRow[M], error) {
	ctx, release, err := scope.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	return CallerRelationGroupBy(ctx, scope.caller, descriptor, request)
}

func ReadScopeScoped[P, A, M any](ctx context.Context, scope *ReadScope[P, A], descriptor golem.ModelDescriptor[M], request golem.ScopedQuery[M]) ([]golem.ScopedRow, error) {
	ctx, release, err := scope.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	return CallerScoped(ctx, scope.caller, descriptor, request)
}

func ReadScopeSearch[P, A, M any](ctx context.Context, scope *ReadScope[P, A], descriptor golem.ModelDescriptor[M], indexName, query string, take int, predicates ...golem.Predicate[M]) ([]golem.SemanticResult[M], error) {
	ctx, release, err := scope.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	return CallerSearch(ctx, scope.caller, descriptor, indexName, query, take, predicates...)
}

func ReadScopeSimilar[P, A, M any](ctx context.Context, scope *ReadScope[P, A], descriptor golem.ModelDescriptor[M], indexName string, source golem.UniqueSelectorValue[M], take int, predicates ...golem.Predicate[M]) ([]golem.SemanticResult[M], error) {
	ctx, release, err := scope.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	return CallerSimilar(ctx, scope.caller, descriptor, indexName, source, take, predicates...)
}

func ReadScopeSearchByVector[P, A, M any](ctx context.Context, scope *ReadScope[P, A], descriptor golem.ModelDescriptor[M], indexName string, query embedding.QueryVector, take int, predicates ...golem.Predicate[M]) ([]golem.SemanticResult[M], error) {
	ctx, release, err := scope.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	return CallerSearchByVector(ctx, scope.caller, descriptor, indexName, query, take, predicates...)
}

func ReadScopeVectors[P, A, M any](ctx context.Context, scope *ReadScope[P, A], descriptor golem.ModelDescriptor[M], indexName string, sources ...golem.UniqueSelectorValue[M]) ([]golem.ReadValue[embedding.QueryVector], error) {
	ctx, release, err := scope.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	return CallerVectors(ctx, scope.caller, descriptor, indexName, sources...)
}

func ReadScopeTextSearch[P, A, M any](ctx context.Context, scope *ReadScope[P, A], descriptor golem.ModelDescriptor[M], indexName, query string, take int, predicates ...golem.Predicate[M]) ([]golem.FullTextResult[M], error) {
	ctx, release, err := scope.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	return CallerTextSearch(ctx, scope.caller, descriptor, indexName, query, take, predicates...)
}

func ReadScopeTextSearchSelect[P, A, M any](ctx context.Context, scope *ReadScope[P, A], descriptor golem.ModelDescriptor[M], indexName, query string, take int, projection golem.Projection[M], predicates ...golem.Predicate[M]) ([]golem.FullTextResult[M], error) {
	ctx, release, err := scope.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	return CallerTextSearchSelect(ctx, scope.caller, descriptor, indexName, query, take, projection, predicates...)
}

func ReadScopeTextSearchWith[P, A, M any](ctx context.Context, scope *ReadScope[P, A], descriptor golem.ModelDescriptor[M], indexName, query string, take int, options golem.TextSearchOptions[M]) ([]golem.FullTextResult[M], error) {
	ctx, release, err := scope.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	return CallerTextSearchWith(ctx, scope.caller, descriptor, indexName, query, take, options)
}
