package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/migration"
	"github.com/eleven-am/golem/go/provider/postgresql/testenv"
)

type evolution struct {
	t         *testing.T
	module    string
	schema    evolutionSchema
	databases map[ir.Provider]string
}

type evolutionBaseline struct {
	once   sync.Once
	ready  bool
	module string
}

var evolutionBaselines = struct {
	sync.Mutex
	modules     map[string]*evolutionBaseline
	directories []string
}{modules: map[string]*evolutionBaseline{}}

func removeEvolutionBaselines() error {
	evolutionBaselines.Lock()
	defer evolutionBaselines.Unlock()
	var result error
	for _, directory := range evolutionBaselines.directories {
		result = errors.Join(result, os.RemoveAll(directory))
	}
	return result
}

func sharedEvolutionBaseline(t *testing.T, schema evolutionSchema) (string, bool) {
	t.Helper()
	source := schema.source()
	evolutionBaselines.Lock()
	baseline, exists := evolutionBaselines.modules[source]
	if !exists {
		baseline = &evolutionBaseline{}
		evolutionBaselines.modules[source] = baseline
	}
	evolutionBaselines.Unlock()
	created := false
	baseline.once.Do(func() {
		module, err := os.MkdirTemp("", "golem-evolution-baseline-")
		if err != nil {
			t.Fatal(err)
		}
		evolutionBaselines.Lock()
		evolutionBaselines.directories = append(evolutionBaselines.directories, module)
		evolutionBaselines.Unlock()
		value := &evolution{t: t, module: module}
		value.writeModule(schema)
		if code, stdout, stderr := value.newMigration("initial", value.requiredApprovals()); code != 0 {
			t.Fatalf("migration new initial code=%d stdout=%s stderr=%s", code, stdout, stderr)
		}
		baseline.module = module
		baseline.ready = true
		created = true
	})
	if !baseline.ready {
		t.Fatal("the shared initial evolution module could not be created")
	}
	return baseline.module, created
}

func newEvolution(t *testing.T, schema evolutionSchema) *evolution {
	t.Helper()
	baseline, created := sharedEvolutionBaseline(t, schema)
	module := t.TempDir()
	if err := os.CopyFS(module, os.DirFS(baseline)); err != nil {
		t.Fatal(err)
	}
	value := &evolution{t: t, module: module, schema: schema, databases: map[ir.Provider]string{}}
	value.createDatabases()
	for _, provider := range value.providers() {
		if code, stdout, stderr := value.apply(provider); code != 0 {
			t.Fatalf("migration apply initial on %s code=%d stdout=%s stderr=%s", provider, code, stdout, stderr)
		}
		if created {
			value.assertSchemaCurrent(provider)
		}
	}
	value.exec(`INSERT INTO ` + value.qualified(schema.authorsTable) + ` ("` + schema.authorIDColumn + `","handle") VALUES ('` + evolutionAuthorID + `','ann')`)
	value.exec(`INSERT INTO ` + value.qualified("notes") + ` ("id","author_id","title","body") VALUES ('` + evolutionNoteID + `','` + evolutionAuthorID + `','first','kept')`)
	return value
}

func (value *evolution) writeModule(schema evolutionSchema) {
	value.t.Helper()
	goMod := "module example.test/evolution\n\ngo 1.26.0\n\nrequire github.com/eleven-am/golem/go v0.0.0\nreplace github.com/eleven-am/golem/go => " + filepath.ToSlash(commandModuleRoot) + "\n"
	if err := os.WriteFile(filepath.Join(value.module, "go.mod"), []byte(goMod), 0o644); err != nil {
		value.t.Fatal(err)
	}
	value.write(schema)
}

func (value *evolution) createDatabases() {
	value.t.Helper()
	for _, provider := range value.providers() {
		switch provider {
		case ir.SQLite:
			value.databases[provider] = filepath.Join(value.t.TempDir(), "evolution.db")
		case ir.PostgreSQL:
			value.databases[provider] = testenv.DisposablePostgreSQL(value.t, testenv.PostgreSQLDSNVariable)
		}
	}
}

func (value *evolution) providers() []ir.Provider {
	var result []ir.Provider
	if strings.Contains(value.schema.providers, "SQLite") {
		result = append(result, ir.SQLite)
	}
	if strings.Contains(value.schema.providers, "PostgreSQL") {
		result = append(result, ir.PostgreSQL)
	}
	return result
}

func (value *evolution) write(schema evolutionSchema) {
	value.t.Helper()
	value.schema = schema
	if err := os.WriteFile(filepath.Join(value.module, "schema.go"), []byte(schema.source()), 0o644); err != nil {
		value.t.Fatal(err)
	}
}

func (value *evolution) run(arguments ...string) (int, string, string) {
	value.t.Helper()
	var stdout, stderr bytes.Buffer
	code := runGolem(value.t, value.module, arguments, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func (value *evolution) requiredApprovals() []string {
	value.t.Helper()
	code, stdout, stderr := value.run("migration", "plan", "--json")
	if code != 0 {
		value.t.Fatalf("migration plan code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	var plan migrationPlanJSON
	if err := json.Unmarshal([]byte(stdout), &plan); err != nil {
		value.t.Fatal(err)
	}
	seen := map[string]bool{}
	var approvals []string
	for _, provider := range plan.Providers {
		for _, phase := range provider.Phases {
			for _, operation := range phase.Operations {
				if operation.Approval.Required && !seen[operation.ID] {
					seen[operation.ID] = true
					approvals = append(approvals, operation.ID)
				}
			}
		}
	}
	sort.Strings(approvals)
	return approvals
}

func (value *evolution) newMigration(name string, approvals []string) (int, string, string) {
	value.t.Helper()
	arguments := []string{"migration", "new", "--name", name}
	for _, approval := range approvals {
		arguments = append(arguments, "--approve", approval)
	}
	return value.run(arguments...)
}

func (value *evolution) apply(provider ir.Provider) (int, string, string) {
	value.t.Helper()
	return value.run("migration", "apply", "--provider", string(provider), "--dsn", value.databases[provider])
}

func (value *evolution) mustMigrate(name string) {
	value.t.Helper()
	if code, stdout, stderr := value.newMigration(name, value.requiredApprovals()); code != 0 {
		value.t.Fatalf("migration new %s code=%d stdout=%s stderr=%s", name, code, stdout, stderr)
	}
	for _, provider := range value.providers() {
		if code, stdout, stderr := value.apply(provider); code != 0 {
			value.t.Fatalf("migration apply %s on %s code=%d stdout=%s stderr=%s", name, provider, code, stdout, stderr)
		}
		value.assertSchemaCurrent(provider)
	}
}

func (value *evolution) assertSchemaCurrent(provider ir.Provider) {
	value.t.Helper()
	_, stdout, stderr := value.run("doctor", "--provider", string(provider), "--dsn", value.databases[provider], "--json")
	var output doctorOutput
	if err := json.Unmarshal([]byte(stdout), &output); err != nil {
		value.t.Fatalf("doctor %s output=%s stderr=%s: %v", provider, stdout, stderr, err)
	}
	if output.History != "current" || output.Schema != "current" {
		value.t.Fatalf("doctor %s history=%s schema=%s diagnostics=%#v", provider, output.History, output.Schema, output.Diagnostics)
	}
}

func (value *evolution) qualified(table string) string {
	return `"` + table + `"`
}

func (value *evolution) exec(statement string) {
	value.t.Helper()
	for _, provider := range value.providers() {
		qualified := statement
		if provider == ir.PostgreSQL {
			qualified = strings.ReplaceAll(statement, "INSERT INTO \"", "INSERT INTO \"public\".\"")
		}
		database, err := openDoctorDatabasePublic(context.Background(), provider, value.dataSource(provider), sqliteProfileLocal)
		if err != nil {
			value.t.Fatal(err)
		}
		_, execErr := database.UnsafeSQLX().Exec(qualified)
		closeErr := database.Close()
		if execErr != nil {
			value.t.Fatalf("%s: %s: %v", provider, qualified, execErr)
		}
		if closeErr != nil {
			value.t.Fatal(closeErr)
		}
	}
}

func (value *evolution) query(provider ir.Provider, statement string) string {
	value.t.Helper()
	database, err := openDoctorDatabasePublic(context.Background(), provider, value.dataSource(provider), sqliteProfileLocal)
	if err != nil {
		value.t.Fatal(err)
	}
	defer database.Close()
	var result string
	if err := database.UnsafeSQLX().Get(&result, statement); err != nil {
		value.t.Fatalf("%s: %s: %v", provider, statement, err)
	}
	return result
}

func (value *evolution) dataSource(provider ir.Provider) string {
	if provider == ir.SQLite {
		return "file:" + value.databases[provider]
	}
	return value.databases[provider]
}

func (value *evolution) assertRowsKept(authorsTable, authorIDColumn string) {
	value.t.Helper()
	for _, provider := range value.providers() {
		prefix := ""
		if provider == ir.PostgreSQL {
			prefix = `"public".`
		}
		got := value.query(provider, `SELECT a."handle" || '/' || n."`+value.schema.titleColumn+`" || '/' || n."`+value.schema.bodyColumn+`" FROM `+prefix+`"notes" n JOIN `+prefix+`"`+authorsTable+`" a ON a."`+authorIDColumn+`" = n."author_id"`)
		if got != "ann/first/kept" {
			value.t.Fatalf("%s rows after migration = %q", provider, got)
		}
	}
}

func (value *evolution) plan() migrationPlanJSON {
	value.t.Helper()
	code, stdout, stderr := value.run("migration", "plan", "--json")
	if code != 0 {
		value.t.Fatalf("migration plan code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	var plan migrationPlanJSON
	if err := json.Unmarshal([]byte(stdout), &plan); err != nil {
		value.t.Fatal(err)
	}
	return plan
}

func (value *evolution) ledger(provider ir.Provider) []migration.LedgerEntry {
	value.t.Helper()
	database, err := openDoctorDatabasePublic(context.Background(), provider, value.dataSource(provider), sqliteProfileLocal)
	if err != nil {
		value.t.Fatal(err)
	}
	read := sqliteTooling().ReadLedger
	if provider == ir.PostgreSQL {
		read = postgresqlTooling().ReadLedger
	}
	entries, readErr := read(context.Background(), database.UnsafeSQLX())
	closeErr := database.Close()
	if readErr != nil || closeErr != nil {
		value.t.Fatalf("read migration ledger: %v; close: %v", readErr, closeErr)
	}
	return entries
}
