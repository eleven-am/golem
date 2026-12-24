package runtime

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/embedding"
)

type slowBatchProvider struct {
	inner    *deterministicProvider
	slowText string
}

func (provider *slowBatchProvider) Specification() embedding.Specification {
	return provider.inner.specification
}

func (provider *slowBatchProvider) Embed(ctx context.Context, inputs []embedding.Input) ([]embedding.Vector, error) {
	for _, input := range inputs {
		if strings.Contains(input.Text(), provider.slowText) {
			return nil, embedding.NewError(embedding.CodeUnavailable, errors.New("batch timed out"))
		}
	}
	return provider.inner.Embed(ctx, inputs)
}

func TestSemanticDrainProgressesPastBatchesTheProviderKeepsReportingUnavailable(t *testing.T) {
	ctx := context.Background()
	fixture := newDrainFixture(t)
	ids := make([]string, 0, 80)
	for ordinal := range 80 {
		id := fmt.Sprintf("p%02d", ordinal)
		title := "gamma " + id
		if ordinal < 48 {
			title = "slow " + id
		}
		if _, err := fixture.db.Exec(`INSERT INTO "posts" (id,title) VALUES (?,?)`, id, title); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	fixture.markStale(t, ids...)
	fixture.manager.indexes[0].Provider = &slowBatchProvider{inner: fixture.embedder, slowText: "slow"}
	for pass := range 3 {
		if _, err := fixture.manager.Drain(ctx, "post", "related"); !ProviderDeferred(err) {
			t.Fatalf("pass %d error=%v, want the unavailable batches deferred", pass, err)
		}
	}
	for _, id := range ids[48:] {
		if status := fixture.status(t, id); status != "ready" {
			t.Fatalf("record %q behind the unavailable batches status=%q: they stalled the index", id, status)
		}
	}
	for _, id := range ids[:48] {
		if status, code, _ := fixture.failure(t, id); status != "pending" || code.Valid {
			t.Fatalf("unavailable record %q status=%q error_code=%#v, want it still pending", id, status, code)
		}
	}
}

type failingAfterProvider struct {
	inner     *deterministicProvider
	successes int
	calls     int
}

func (provider *failingAfterProvider) Specification() embedding.Specification {
	return provider.inner.specification
}

func (provider *failingAfterProvider) Embed(ctx context.Context, inputs []embedding.Input) ([]embedding.Vector, error) {
	provider.calls++
	if provider.calls > provider.successes {
		return nil, embedding.NewError(embedding.CodeUnavailable, errors.New("provider down"))
	}
	return provider.inner.Embed(ctx, inputs)
}

func TestSemanticPassStopsCallingAProviderThatGoesDownAfterASuccess(t *testing.T) {
	ctx := context.Background()
	fixture := newDrainFixture(t)
	ids := make([]string, 0, 80)
	for ordinal := range 80 {
		id := fmt.Sprintf("q%02d", ordinal)
		if _, err := fixture.db.Exec(`INSERT INTO "posts" (id,title) VALUES (?,?)`, id, "gamma "+id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	fixture.markStale(t, ids...)
	failing := &failingAfterProvider{inner: fixture.embedder, successes: 1}
	fixture.manager.indexes[0].Provider = failing
	if _, err := fixture.manager.Drain(ctx, "post", "related"); !ProviderDeferred(err) {
		t.Fatalf("error=%v, want the batches after the outage deferred", err)
	}
	if want := 1 + 2*semanticOutageBatches + semanticLivenessProbes; failing.calls > want {
		t.Fatalf("provider calls=%d exceeds the bound of %d: an earlier success disabled the outage cut-off", failing.calls, want)
	}
}
