package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	compilerir "github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/integration/testproviders"
	"github.com/eleven-am/golem/go/internal/migration"
	"github.com/eleven-am/golem/go/internal/physical"
	semanticstorage "github.com/eleven-am/golem/go/internal/semantic/storage"
	modelcodegen "github.com/eleven-am/golem/go/internal/tooling/codegen/model"
	"github.com/eleven-am/golem/go/internal/tooling/compiler/compile"
	"github.com/eleven-am/golem/go/provider/postgresql/testenv"
)

func TestGeneratedPostgreSQLSemanticRejectsStalePassAfterSameNameReplacement(t *testing.T) {
	dsn := testenv.DisposablePGVector(t)
	ctx := context.Background()
	const namespace = "semantic_pg_replacement"
	const module = "github.com/eleven-am/golem/go/semanticreplacementprobe"
	root := t.TempDir()
	writePipelineAcceptanceFile(t, root, "go.mod", fmt.Sprintf(`module %s

go 1.26

require github.com/eleven-am/golem/go v0.0.0

replace github.com/eleven-am/golem/go => %s
`, module, moduleRoot(t)))
	writePipelineAcceptanceFile(t, root, "actor/actor.go", "package actor\ntype Actor struct{}\n")
	writeSchema := func(modelDir string) {
		t.Helper()
		source := strings.ReplaceAll(`package schema

import (
  "github.com/eleven-am/golem/go/golem"
  "github.com/eleven-am/golem/go/semanticreplacementprobe/actor"
  "github.com/eleven-am/golem/go/semanticreplacementprobe/{{MODEL_DIR}}"
)

func DefineSchema(schema *golem.Schema) {
  golem.SchemaName(schema, "semantic_pg_replacement")
  golem.Actor[actor.Actor](schema)
  golem.Model[{{MODEL_DIR}}.Post](schema)
  golem.Providers(schema, golem.PostgreSQL)
  golem.EmbeddingSpace(schema, "content", 3)
}
`, "{{MODEL_DIR}}", modelDir)
		writePipelineAcceptanceFile(t, root, "schema/schema.go", source)
	}
	writeModel := func(modelDir, field string) {
		t.Helper()
		var options string
		if field != "" {
			options = `golem.SemanticIndex("related", "content", Posts.` + field + `)`
		}
		source := strings.NewReplacer("§", "`", "{{OPTIONS}}", options, "{{MODEL_DIR}}", modelDir).Replace(`package {{MODEL_DIR}}

import (
  "github.com/eleven-am/golem/go/golem"
  "github.com/eleven-am/golem/go/semanticreplacementprobe/actor"
)

type Post struct {
  _ struct{} §golem:"model;id=semanticreplacement.Post;table=posts"§
  ID golem.UUID §db:"id" golem:"id=semanticreplacement.Post.ID;pk"§
  Title string §db:"title" golem:"id=semanticreplacement.Post.Title"§
  Body string §db:"body" golem:"id=semanticreplacement.Post.Body"§
}

func (Post) GolemModel() golem.ModelSpec[Post] {
  return golem.DefineModel[Post]({{OPTIONS}})
}

func (Post) DefinePolicy(rules *golem.Rules[Post], _ actor.Actor) {
  rules.CanRead(golem.All[Post]())
}
`)
		writePipelineAcceptanceFile(t, root, modelDir+"/models.go", source)
	}
	writeSchema("unindexedmodels")
	writeModel("unindexedmodels", "")
	tidy := exec.Command("go", "mod", "tidy")
	tidy.Dir = root
	tidy.Env = append(os.Environ(), "GOWORK=off")
	if output, err := tidy.CombinedOutput(); err != nil {
		t.Fatalf("prepare PostgreSQL replacement consumer: %v\n%s", err, output)
	}

	provider := testproviders.PostgreSQL()
	request := Request{
		Compile:      compile.Config{Dir: root, Pattern: "./schema", Root: "DefineSchema"},
		Lowerers:     []physical.Lowerer{provider},
		LowerOptions: []ProviderOptions{{Provider: compilerir.PostgreSQL, Options: physical.LowerOptions{Namespace: namespace}}},
		Env:          []string{"GOWORK=off"},
	}
	build := func(pkg string, history ...ReviewedMigration) Result {
		t.Helper()
		request.AppPackage = modelcodegen.PackageSpec{ImportPath: module + "/" + pkg, PackageName: pkg, Directory: filepath.Join(root, pkg)}
		request.ReviewedMigrations = history
		result, err := Build(ctx, request)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	writePipelineAcceptanceFile(t, root, "initialapp/doc.go", "package initialapp\n")
	writePipelineAcceptanceFile(t, root, "replacementapp/doc.go", "package replacementapp\n")
	writePipelineAcceptanceFile(t, root, "unindexedapp/doc.go", "package unindexedapp\n")
	unindexed := build("unindexedapp")
	withoutIndex := unindexed.Providers[0].Schema
	history := initialPostgreSQLSemanticHistory(t, unindexed.ModelFingerprint, withoutIndex)
	boundUnindexed := build("unindexedapp", history)
	writeP5ScalarGeneratedArtifacts(t, root, boundUnindexed.Prospective.Artifacts)

	writeSchema("initialmodels")
	writeModel("initialmodels", "Title")
	initial := build("initialapp")
	before := initial.Providers[0].Schema
	history = appendPostgreSQLSemanticMigration(t, history, "0002_enable_semantic_index", initial.ModelFingerprint, withoutIndex, before)
	bound := build("initialapp", history)
	writeP5ScalarGeneratedArtifacts(t, root, bound.Prospective.Artifacts)

	// Each generated app needs its own model bindings and generation digest.
	writeSchema("replacementmodels")
	writeModel("replacementmodels", "Body")
	replacement := build("replacementapp")
	after := replacement.Providers[0].Schema
	if len(before.Extensions) != 1 || len(after.Extensions) != 1 {
		t.Fatalf("semantic extensions before=%d after=%d, want one each", len(before.Extensions), len(after.Extensions))
	}
	oldIndex, err := semanticstorage.Decode(before.Extensions[0])
	if err != nil {
		t.Fatal(err)
	}
	newIndex, err := semanticstorage.Decode(after.Extensions[0])
	if err != nil {
		t.Fatal(err)
	}
	if oldIndex.ID != newIndex.ID || oldIndex.Name != newIndex.Name || oldIndex.Storage != newIndex.Storage ||
		len(oldIndex.Fields) != 1 || len(newIndex.Fields) != 1 || oldIndex.Fields[0] == newIndex.Fields[0] {
		t.Fatalf("fixture did not replace the field of the same semantic index: before=%+v after=%+v", oldIndex, newIndex)
	}

	history = appendPostgreSQLSemanticMigration(t, history, "0003_replace_semantic_index", replacement.ModelFingerprint, before, after)
	bound = build("replacementapp", history)
	writeP5ScalarGeneratedArtifacts(t, root, bound.Prospective.Artifacts)
	encoded, err := migration.EncodeManifest(history.Manifest, history.Files)
	if err != nil {
		t.Fatal(err)
	}
	writePipelineAcceptanceFile(t, root, "migrations/history.json", string(encoded))
	for path, content := range history.Files {
		writePipelineAcceptanceFile(t, root, path, string(content))
	}

	storage := string(newIndex.Storage)
	acceptance := strings.NewReplacer("{{VECTOR}}", storage+"_vec", "{{STATE}}", storage+"_state").Replace(postgreSQLSemanticReplacementConsumer)
	writePipelineAcceptanceFile(t, root, "acceptance/semantic_replacement_test.go", acceptance)
	testCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	command := exec.CommandContext(testCtx, "go", "test", "-mod=mod", "-count=1", "./acceptance")
	command.Dir = root
	command.Env = append(os.Environ(), "GOWORK=off", "GOLEM_SEMANTIC_REPLACEMENT_DSN="+dsn)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("generated PostgreSQL replacement consumer failed: %v\n%s", err, output)
	}
}

func appendPostgreSQLSemanticMigration(t *testing.T, history ReviewedMigration, id migration.MigrationID, model compilerir.Fingerprint, before, after physical.PhysicalSchema) ReviewedMigration {
	t.Helper()
	plan, err := migration.Diff(before, after)
	if err != nil {
		t.Fatal(err)
	}
	allowlist, err := physical.UnmanagedAllowlistFingerprint(after)
	if err != nil {
		t.Fatal(err)
	}
	parent := history.Manifest.Entries[len(history.Manifest.Entries)-1]
	entry := migration.ManifestEntry{
		ID: id, ParentID: parent.ID, ParentChainHash: parent.ChainHash,
		BeforeModel: parent.AfterModel, AfterModel: migration.Digest(model),
		BeforePhysical: plan.BeforeFingerprint, AfterPhysical: plan.AfterFingerprint,
		BeforeSnapshot: before, AfterSnapshot: after,
		UnmanagedAllowlistDigest: migration.Digest(allowlist.String()),
		Operations:               plan.Operations, Phases: plan.Phases,
	}
	for _, operation := range plan.Operations {
		entry.Risks = append(entry.Risks, migration.OperationRisk{OperationID: operation.ID, Risk: operation.Risk})
		if migration.PlanRequiresApproval(plan, operation) {
			entry.Approvals = append(entry.Approvals, migration.Approval{OperationID: operation.ID, Risk: operation.Risk, Before: operation.Before, After: operation.After})
		}
	}
	script, err := testproviders.PostgreSQL().RenderMigration(entry)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := func(schema physical.PhysicalSchema) []byte {
		t.Helper()
		encoded, err := json.Marshal(schema)
		if err != nil {
			t.Fatal(err)
		}
		return encoded
	}
	base := "migrations/postgresql/" + string(id)
	for _, file := range []struct {
		path    string
		content []byte
	}{
		{base + ".sql", []byte(script.SQL())},
		{base + ".before.snapshot.json", snapshot(before)},
		{base + ".after.snapshot.json", snapshot(after)},
	} {
		history.Files[file.path] = file.content
		entry.Files = append(entry.Files, migration.FileChecksum{Path: file.path, SHA256: migration.Checksum(file.content)})
	}
	entry.ChainHash = migration.ChainHash(entry)
	history.Manifest.Entries = append(history.Manifest.Entries, entry)
	return history
}

const postgreSQLSemanticReplacementConsumer = `package acceptance_test

import (
  "context"
  "errors"
  "os"
  "path/filepath"
  "strings"
  "testing"
  "time"

  "github.com/eleven-am/golem/go/embedding"
  "github.com/eleven-am/golem/go/golem"
  "github.com/eleven-am/golem/go/internal/integration/testproviders"
  "github.com/eleven-am/golem/go/internal/migration"
  semanticruntime "github.com/eleven-am/golem/go/internal/semantic/runtime"
  providerpostgresql "github.com/eleven-am/golem/go/provider/postgresql"
  "github.com/eleven-am/golem/go/queue"
  "github.com/eleven-am/golem/go/runtime"
  "github.com/eleven-am/golem/go/semanticreplacementprobe/actor"
  "github.com/eleven-am/golem/go/semanticreplacementprobe/initialapp"
  "github.com/eleven-am/golem/go/semanticreplacementprobe/replacementapp"
  "github.com/eleven-am/golem/go/semanticreplacementprobe/unindexedapp"
  "github.com/eleven-am/golem/go/semanticreplacementprobe/unindexedmodels"
)

type callbackEmbedder struct {
  specification embedding.Specification
  onEmbed func([]embedding.Input)
}

func (e callbackEmbedder) Specification() embedding.Specification { return e.specification }

func (e callbackEmbedder) Embed(_ context.Context, inputs []embedding.Input) ([]embedding.Vector, error) {
  e.onEmbed(inputs)
  vector, err := embedding.NewVector([]float32{1, 0, 0})
  if err != nil { return nil, err }
  result := make([]embedding.Vector, len(inputs))
  for i := range result { result[i] = vector }
  return result, nil
}

func TestReviewedReplacementFencesPausedRefresh(t *testing.T) {
  ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
  defer cancel()
  dsn := os.Getenv("GOLEM_SEMANTIC_REPLACEMENT_DSN")
  backend := testproviders.PostgreSQL()
  admin, err := backend.Open(ctx, dsn)
  if err != nil { t.Fatal(err) }
  defer admin.Close()
  var version int
  if err := admin.GetContext(ctx, &version, "SHOW server_version_num"); err != nil || version/10000 != 17 {
    t.Fatalf("PostgreSQL version=%d, want major version 17, error=%v", version, err)
  }
  read := func(path string) []byte {
    t.Helper()
    content, err := os.ReadFile(filepath.Join("..", filepath.FromSlash(path)))
    if err != nil { t.Fatal(err) }
    return content
  }
  history, err := migration.ParseManifest(read("migrations/history.json"))
  if err != nil { t.Fatal(err) }
  files := make(map[string][]byte)
  for _, entry := range history.Entries {
    for _, file := range entry.Files {
      files[file.Path] = read(file.Path)
    }
  }
  if err := backend.ApplyMigration(ctx, admin, history, files); err != nil {
    t.Fatalf("apply reviewed initial migration: %v", err)
  }
  if _, err := admin.ExecContext(ctx, "INSERT INTO semantic_pg_replacement.posts (id,title,body) VALUES ('10000000-0000-0000-0000-000000000001','retiring title','replacement body')"); err != nil {
    t.Fatal(err)
  }

  registry := func(onEmbed func([]embedding.Input)) embedding.Registry {
    t.Helper()
    spec, err := embedding.NewSpecification("test", "deterministic", "v1", 3, 8)
    if err != nil { t.Fatal(err) }
    embeddings, err := embedding.NewRegistry(map[string]embedding.Provider{"content": callbackEmbedder{spec, onEmbed}})
    if err != nil { t.Fatal(err) }
    return embeddings
  }
  assertInput := func(inputs []embedding.Input, want, other string) {
    t.Helper()
    if len(inputs) != 1 || !strings.Contains(inputs[0].Text(), want) || strings.Contains(inputs[0].Text(), other) {
      t.Fatalf("embedding did not receive exactly the expected source %q", want)
    }
  }
  resolve := func(_ context.Context, _ string) (actor.Actor, error) { return actor.Actor{}, nil }
  unindexedDatabase, err := providerpostgresql.Open(ctx, providerpostgresql.Config{DataSourceName: dsn})
  if err != nil { t.Fatal(err) }
  defer unindexedDatabase.Close()
  unindexedApp, err := unindexedapp.Open(ctx, unindexedapp.Config[string]{
    Database: unindexedDatabase,
    ResolvePrincipal: resolve,
  })
  if err != nil { t.Fatalf("start index-free app: %v", err) }
  if err := backend.ApplyMigration(ctx, admin, history, files); err != nil {
    t.Fatalf("apply reviewed semantic index enablement: %v", err)
  }
  if err := backend.Verify(ctx, admin, history.Entries[1].AfterSnapshot); err != nil {
    t.Fatalf("verify reviewed semantic index enablement: %v", err)
  }
  id, err := golem.ParseUUID("10000000-0000-0000-0000-000000000001")
  if err != nil { t.Fatal(err) }
  _, err = unindexedApp.System().Posts.Update(ctx, unindexedmodels.Posts.ByID.Value(id),
    unindexedmodels.Posts.Update(unindexedmodels.Posts.Title.Set("stale writer")))
  if err == nil || !strings.Contains(err.Error(), "P9_SEMANTIC_GENERATION") {
    t.Errorf("index-free app write after enablement returned %v, want P9_SEMANTIC_GENERATION", err)
  }
  var title string
  if err := admin.GetContext(ctx, &title, "SELECT title FROM semantic_pg_replacement.posts WHERE id=$1", id.String()); err != nil {
    t.Fatal(err)
  }
  if title != "retiring title" {
    t.Errorf("source after stale write: title=%q, want retiring title", title)
    // Keep the remaining assertions independent of the stale writer failure.
    if _, err := admin.ExecContext(ctx, "UPDATE semantic_pg_replacement.posts SET title='retiring title' WHERE id=$1", id.String()); err != nil {
      t.Fatal(err)
    }
  }

  oldDatabase, err := providerpostgresql.Open(ctx, providerpostgresql.Config{DataSourceName: dsn})
  if err != nil { t.Fatal(err) }
  defer oldDatabase.Close()
  replaced := false
  oldApp, err := initialapp.Open(ctx, initialapp.Config[string]{
    Database: oldDatabase,
    Embeddings: registry(func(inputs []embedding.Input) {
      if replaced { t.Fatal("old refresh embedded again after replacement") }
      assertInput(inputs, "retiring title", "replacement body")

      // The old pass has read the source, but cannot publish its vector
      // until this callback returns. Apply the real reviewed migration now.
      if err := backend.ApplyMigration(ctx, admin, history, files); err != nil {
        t.Fatalf("apply reviewed same-name semantic replacement: %v", err)
      }
      if err := backend.Verify(ctx, admin, history.Entries[2].AfterSnapshot); err != nil {
        t.Fatalf("verify reviewed semantic replacement: %v", err)
      }
      replaced = true
    }),
    Queue: &runtime.QueueConfig{Registry: queue.NewRegistry()},
    ResolvePrincipal: resolve,
  })
  if err != nil { t.Fatal(err) }
  oldErr := oldApp.RefreshSemanticIndexes(ctx)
  if !replaced { t.Fatalf("old refresh did not reach the embedding boundary: %v", oldErr) }
  if !errors.Is(oldErr, semanticruntime.ErrStaleGeneration) {
    t.Errorf("old refresh returned %v, want P9_SEMANTIC_GENERATION", oldErr)
  }
  checkCount := func(label, query string, want int) {
    t.Helper()
    var count int
    if err := admin.GetContext(ctx, &count, query); err != nil || count != want {
      t.Errorf("%s count=%d, want %d, error=%v", label, count, want, err)
    }
  }
  const vectors = "SELECT count(*) FROM semantic_pg_replacement.\"{{VECTOR}}\""
  const states = "SELECT count(*) FROM semantic_pg_replacement.\"{{STATE}}\""
  checkCount("preserved source", "SELECT count(*) FROM semantic_pg_replacement.posts WHERE id='10000000-0000-0000-0000-000000000001' AND title='retiring title' AND body='replacement body'", 1)
  checkCount("replacement vectors after stale refresh", vectors, 0)
  checkCount("replacement states after stale refresh", states, 0)

  currentDatabase, err := providerpostgresql.Open(ctx, providerpostgresql.Config{DataSourceName: dsn})
  if err != nil { t.Fatal(err) }
  defer currentDatabase.Close()
  embedded := 0
  currentApp, err := replacementapp.Open(ctx, replacementapp.Config[string]{
    Database: currentDatabase,
    Embeddings: registry(func(inputs []embedding.Input) {
      assertInput(inputs, "replacement body", "retiring title")
      embedded += len(inputs)
    }),
    Queue: &runtime.QueueConfig{Registry: queue.NewRegistry()},
    ResolvePrincipal: resolve,
  })
  if err != nil { t.Fatalf("start replacement app: %v", err) }
  if embedded != 0 { t.Fatalf("startup embedded %d sources before reconciliation", embedded) }
  if err := currentApp.RefreshSemanticIndexes(ctx); err != nil {
    t.Fatalf("backfill replacement app: %v", err)
  }
  if embedded != 1 { t.Fatalf("replacement embedded %d sources, want 1", embedded) }
  checkCount("replacement vectors after backfill", vectors, 1)
  checkCount("replacement ready states after backfill", states + " WHERE status='ready'", 1)
}
`
