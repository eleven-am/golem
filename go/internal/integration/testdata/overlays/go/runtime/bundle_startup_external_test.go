package runtime_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime/pprof"
	"testing"
	"time"

	"github.com/eleven-am/golem/go/events"
	"github.com/eleven-am/golem/go/examples/social/social"
	"github.com/eleven-am/golem/go/golem"
	"github.com/eleven-am/golem/go/internal/integration/testproviders"
	"github.com/eleven-am/golem/go/internal/migration"
	sqlitedb "github.com/eleven-am/golem/go/provider/sqlite"
)

func TestGeneratedSchemaBundleRetainsOneInstance(t *testing.T) {
	if !golem.RuntimeSameSchemaBundle(social.GolemGeneratedSchemaBundle(), social.GolemGeneratedSchemaBundle()) {
		t.Fatal("generated registry constructs a new bundle for every call")
	}
}

func BenchmarkGeneratedAppOpenBundle(b *testing.B) {
	ctx := context.Background()
	dsn := "file:" + filepath.Join(b.TempDir(), "generated-open.sqlite")
	database, err := testproviders.SQLite().Open(ctx, dsn)
	if err != nil {
		b.Fatal(err)
	}
	payload, err := social.GolemGeneratedSchemaBundle().MigrationManifest(golem.SQLite)
	if err != nil {
		b.Fatal(err)
	}
	var manifest migration.Manifest
	if err := json.Unmarshal(payload, &manifest); err != nil {
		b.Fatal(err)
	}
	repository := os.Getenv("GOLEM_REPOSITORY_ROOT")
	if repository == "" {
		repository = filepath.Join("..", "..")
	}
	files := make(map[string][]byte)
	for _, entry := range manifest.Entries {
		for _, file := range entry.Files {
			content, err := os.ReadFile(filepath.Join(repository, "go", "examples", "social", file.Path))
			if err != nil {
				b.Fatal(err)
			}
			files[file.Path] = content
		}
	}
	for range manifest.Entries {
		if err := testproviders.SQLite().ApplyMigration(ctx, database, manifest, files); err != nil {
			b.Fatal(err)
		}
	}
	if err := database.Close(); err != nil {
		b.Fatal(err)
	}
	handle, err := sqlitedb.Open(ctx, sqlitedb.Config{DataSourceName: dsn})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = handle.Close() })
	transport, err := events.NewMemoryTransport(events.MemoryLimits{})
	if err != nil {
		b.Fatal(err)
	}
	config := social.Config[struct{}]{Database: handle, EventTransport: transport,
		ReportEventOperator: func(context.Context, events.OperatorAuditRecord) {},
		AfterCommitError:    func(context.Context, golem.AfterCommitFailure) {},
		ResolvePrincipal:    func(context.Context, struct{}) (social.Actor, error) { return social.Actor{}, nil },
		AuditPrincipal:      func(struct{}) string { return "bundle-benchmark" },
		ReportScopedQuery:   func(context.Context, golem.ScopedAuditRecord) {},
	}
	pprof.SetGoroutineLabels(pprof.WithLabels(ctx, pprof.Labels("bundle-phase", "cold")))
	coldStart := time.Now()
	if _, err := social.Open(ctx, config); err != nil {
		b.Fatal(err)
	}
	cold := time.Since(coldStart)
	pprof.SetGoroutineLabels(pprof.WithLabels(ctx, pprof.Labels("bundle-phase", "warm")))
	defer pprof.SetGoroutineLabels(ctx)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, err := social.Open(ctx, config); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(cold.Nanoseconds()), "cold-ns")
}
