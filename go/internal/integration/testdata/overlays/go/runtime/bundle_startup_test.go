package runtime

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/eleven-am/golem/go/golem"
	publicsqlite "github.com/eleven-am/golem/go/provider/sqlite"
)

func TestPreparedBundleKeepsDatabaseAndAdmissionPerOpen(t *testing.T) {
	fixture := sqliteRestoreFixture(t)
	database, err := publicsqlite.Open(fixture.ctx, publicsqlite.Config{DataSourceName: "file:" + filepath.Join(t.TempDir(), "second.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	policyFactRuntimeApplyMigration(t, fixture.ctx, database, fixture.schema)
	config := fixture.applicationConfig
	config.Database = database
	fresh, err := Open(fixture.ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	if !fresh.DataIncarnation().Valid() || fresh.DataIncarnation() == fixture.app.DataIncarnation() {
		t.Fatal("same bundle reused another database's incarnation")
	}
	if _, err := fixture.app.ForPrincipal(fixture.ctx, fixture.principal); err != nil {
		t.Fatal(err)
	}
	rejected := errors.New("second application's principal rejected")
	config.ResolvePrincipal = func(_ context.Context, _ policyFactRuntimePrincipal) (policyFactRuntimeActor, error) {
		return policyFactRuntimeActor{}, rejected
	}
	fresh, err = Open(fixture.ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fresh.ForPrincipal(fixture.ctx, fixture.principal); !errors.Is(err, rejected) {
		t.Fatalf("same bundle reused another application's principal resolver: %v", err)
	}
	config = fixture.applicationConfig
	config.Bindings, err = golem.GeneratedApplicationBindings[policyFactRuntimeActor](config.Bundle.GenerationDigest())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Open(fixture.ctx, config); err == nil || err.Error() != "P3_RUNTIME_INVENTORY: every model requires exactly one policy" {
		t.Fatalf("warm bundle did not enforce application binding inventory: %v", err)
	}
}
