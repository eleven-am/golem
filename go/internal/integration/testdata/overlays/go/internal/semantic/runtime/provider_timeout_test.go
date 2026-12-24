package runtime

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/embedding"
	"github.com/eleven-am/golem/go/internal/compiler/ir"
	semanticstorage "github.com/eleven-am/golem/go/internal/semantic/storage"
	"github.com/eleven-am/golem/go/observe"
)

type timingOutProvider struct{ specification embedding.Specification }

func (provider timingOutProvider) Specification() embedding.Specification {
	return provider.specification
}

func (provider timingOutProvider) Embed(context.Context, []embedding.Input) ([]embedding.Vector, error) {
	return nil, fmt.Errorf("request credential=semantic-timeout-canary: %w", context.DeadlineExceeded)
}

func TestSemanticProviderTimeoutIsObservedAsATimeoutWithoutItsCause(t *testing.T) {
	specification, _ := embedding.NewSpecification("test", "private-model", "v1", 3, 8)
	collector := &semanticObservationCollector{}
	manager := &Manager{
		provider: ir.SQLite,
		observer: collector,
		indexes: []Index{{
			Descriptor:    semanticstorage.Descriptor{ModelID: "post", Name: "related", Identity: textIdentity()},
			Provider:      timingOutProvider{specification: specification},
			Specification: specification,
		}},
	}
	_, err := manager.Query(context.Background(), "post", "related", "query", textCandidates(`SELECT "id" AS "id" FROM "posts"`), 1)
	if err == nil || strings.Contains(err.Error(), "canary") || strings.Contains(fmt.Sprint(errors.Unwrap(err)), "canary") {
		t.Fatalf("timed-out provider failure was not closed: error=%v cause=%v", err, errors.Unwrap(err))
	}
	if errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a provider's own timeout reads as the caller's deadline: %v", err)
	}
	for _, observation := range collector.take() {
		if observation.operation == observe.OperationSemanticProvider {
			if observation.reason != observe.ReasonTimeout {
				t.Fatalf("provider timeout observed with reason %q, want %q", observation.reason, observe.ReasonTimeout)
			}
			return
		}
	}
	t.Fatal("no provider observation was recorded")
}
