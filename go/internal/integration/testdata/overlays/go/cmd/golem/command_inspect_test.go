package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/physical"
	"github.com/eleven-am/golem/go/internal/tooling/codegen/manifest"
)

func TestInspectSocialGoldenAndDeterminism(t *testing.T) {
	t.Parallel()
	root := commandModuleRoot
	args := []string{"inspect", "--schema", "./cmd/golem/testdata/social"}
	var first, second, firstErr, secondErr bytes.Buffer
	if code := runGolem(t, root, args, &first, &firstErr); code != 0 {
		t.Fatalf("first inspect code=%d stderr=%s", code, firstErr.String())
	}
	if code := runGolem(t, root, args, &second, &secondErr); code != 0 {
		t.Fatalf("second inspect code=%d stderr=%s", code, secondErr.String())
	}
	if !bytes.Equal(first.Bytes(), second.Bytes()) {
		t.Fatal("inspect output changed across identical runs")
	}
	// A compact golden pins the complete normalized JSON byte stream while the
	// structural assertions below explain the contract it represents.
	sum := sha256.Sum256(first.Bytes())
	if got, want := hex.EncodeToString(sum[:]), "71033cd14008de6f6f5c72c3ed1cb884013e71c8cc5dd126f483361f163c0beb"; got != want {
		t.Fatalf("inspect golden digest = %s; want %s", got, want)
	}
	var output inspectOutput
	if err := json.Unmarshal(first.Bytes(), &output); err != nil {
		t.Fatal(err)
	}
	if output.FormatVersion != 2 || output.Contract.FormatVersion != ir.ContractFormatVersion || output.Contract.GraphQLABIVersion != 6 || len(output.Model.Models) != 6 || len(output.Model.Relations) != 8 || len(output.Contract.Models) != 6 || len(output.Contract.Methods) != 6 || len(output.Providers) != 2 || len(output.Policies) != 6 || len(output.PolicyOperators) != 41 {
		t.Fatalf("inspect output is incomplete: %#v", output)
	}
	for _, entry := range output.PolicyOperators {
		if entry.ID == 0 || entry.Name == "" || len(entry.DeclaredProviders) != 2 || len(entry.AgreementProviders) != 2 || !entry.TwoValued {
			t.Fatalf("inspect operator inventory is incomplete: %#v", entry)
		}
	}
	if output.ModelFingerprint == "" || output.ContractFingerprint == "" || output.GenerationDigest == "" {
		t.Fatal("inspect omitted fingerprints")
	}
	names := make([]string, 0, len(output.Model.Models))
	models := make(map[string]ir.ModelDeclIR, len(output.Model.Models))
	for _, model := range output.Model.Models {
		names = append(names, model.Go.Name)
		models[model.Go.Name] = model
		if model.ID == "" || model.PrimaryKey == nil || len(model.Fields) == 0 {
			t.Fatalf("model lacks stable identity/key/fields: %#v", model)
		}
		for _, field := range model.Fields {
			if field.ID == "" || field.Kind == "" || field.Scalar != nil && field.Scalar.Type.Kind == "" {
				t.Fatalf("field lacks exact normalized metadata: %#v", field)
			}
		}
	}
	sort.Strings(names)
	if expected := []string{"Comment", "Friendship", "Post", "PostTag", "Tag", "User"}; !reflect.DeepEqual(names, expected) {
		t.Fatalf("social model inventory = %v; want %v", names, expected)
	}
	if len(models["Friendship"].PrimaryKey.Fields) != 2 || len(models["PostTag"].PrimaryKey.Fields) != 2 {
		t.Fatal("social composite primary keys were not preserved")
	}
	friendshipIndex := models["Friendship"].Indexes
	if len(friendshipIndex) != 1 || len(friendshipIndex[0].Keys) != 2 || friendshipIndex[0].Keys[0].Column == nil || friendshipIndex[0].Keys[1].Column == nil || *friendshipIndex[0].Keys[0].Column == *friendshipIndex[0].Keys[1].Column {
		t.Fatalf("ordered friendship index was not preserved: %#v", friendshipIndex)
	}
	recursive := false
	for _, relation := range output.Model.Relations {
		recursive = recursive || relation.Name == "ReplyTree" && relation.SourceModel == relation.TargetModel
	}
	if !recursive {
		t.Fatal("recursive Comment relation is absent")
	}
	for _, contract := range output.Contract.Models {
		if !contract.Exposed || contract.GraphQLName == "" || len(contract.Fields) == 0 || contract.Roots.RelationGroupBy == "" {
			t.Fatalf("incomplete exposure contract: %#v", contract)
		}
		if contract.Aggregation != nil || contract.ScopedReads {
			t.Fatalf("plain social fixture unexpectedly enabled P6 analytics or scoped reads: %#v", contract)
		}
	}
	foundDefault, foundNullable, foundIndex := false, false, false
	for _, model := range output.Model.Models {
		foundIndex = foundIndex || len(model.Indexes) != 0
		for _, field := range model.Fields {
			if field.Scalar != nil {
				foundDefault = foundDefault || field.Scalar.Default != nil
				foundNullable = foundNullable || field.Scalar.Nullable
			}
		}
	}
	if !foundDefault || !foundNullable || !foundIndex {
		t.Fatalf("inspect omitted defaults/nullability/indexes: default=%v nullable=%v index=%v", foundDefault, foundNullable, foundIndex)
	}
	if output.Providers[0].Provider.Provider != ir.PostgreSQL || output.Providers[1].Provider.Provider != ir.SQLite {
		t.Fatalf("providers are not canonical: %#v", output.Providers)
	}
	for _, provider := range output.Providers {
		if provider.Fingerprint == "" || provider.SystemFingerprint == "" {
			t.Fatalf("inspect provider output omitted application or system fingerprint: %#v", provider)
		}
		if len(provider.Schema.System.Objects) != 5 {
			t.Fatalf("inspect provider output omitted a system object: %#v", provider.Schema.System)
		}
		foundOutbox, foundDelivery, foundUpsertGuard := false, false, false
		for _, object := range provider.Schema.System.Objects {
			foundOutbox = foundOutbox || object.Kind == physical.SystemOutbox && physical.IsOutboxSystemObjectV1(object)
			foundDelivery = foundDelivery || object.Kind == physical.SystemOutboxDelivery && physical.IsOutboxDeliverySystemObjectV1(object)
			foundUpsertGuard = foundUpsertGuard || object.Kind == physical.SystemUpsertGuard && physical.IsUpsertGuardSystemObjectV1(object)
		}
		if !foundOutbox || !foundDelivery || !foundUpsertGuard {
			t.Fatalf("inspect provider output omitted current system objects: %#v", provider.Schema.System)
		}
	}
	if _, err := os.Stat(filepath.Join(root, manifest.DefaultPath)); !os.IsNotExist(err) {
		t.Fatalf("inspect wrote a generated manifest: %v", err)
	}
}

func TestSingleProviderAndDefaultSchemaPattern(t *testing.T) {
	t.Parallel()
	module := writeSingleProviderModule(t)
	var stdout, stderr bytes.Buffer
	if code := runGolem(t, module, []string{"inspect"}, &stdout, &stderr); code != 0 {
		t.Fatalf("inspect code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	var inspected inspectOutput
	if err := json.Unmarshal(stdout.Bytes(), &inspected); err != nil {
		t.Fatal(err)
	}
	if len(inspected.Providers) != 1 || inspected.Providers[0].Provider.Provider != ir.SQLite {
		t.Fatalf("single-provider inspect lowered %#v", inspected.Providers)
	}
	createInitialReviewedMigration(t, module)
	stdout.Reset()
	stderr.Reset()
	if code := runGolem(t, module, []string{"generate", "--app-out", "./app"}, &stdout, &stderr); code != 0 {
		t.Fatalf("generate code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
}

func TestInspectIgnoresPriorRegistryLocation(t *testing.T) {
	t.Parallel()
	module := writeSocialModule(t, false)
	var before, after, stderr bytes.Buffer
	if code := runGolem(t, module, []string{"inspect"}, &before, &stderr); code != 0 {
		t.Fatalf("inspect before generation code=%d stderr=%s", code, stderr.String())
	}
	createInitialReviewedMigration(t, module)
	stderr.Reset()
	if code := runGolem(t, module, []string{"generate", "--app-out", "./application"}, &bytes.Buffer{}, &stderr); code != 0 {
		t.Fatalf("generate code=%d stderr=%s", code, stderr.String())
	}
	stderr.Reset()
	if code := runGolem(t, module, []string{"inspect"}, &after, &stderr); code != 0 {
		t.Fatalf("inspect after generation code=%d stderr=%s", code, stderr.String())
	}
	if !bytes.Equal(before.Bytes(), after.Bytes()) {
		t.Fatal("prior application registry location changed normalized inspect output")
	}
}

func TestInspectDoesNotBypassProviderExtensionFailure(t *testing.T) {
	root := commandModuleRoot
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), root, []string{"inspect", "--schema", "./cmd/golem/testdata/extension"}, &stdout, &stderr)
	if code != 1 || !strings.Contains(stderr.String(), "is PostgreSQL-scoped") {
		t.Fatalf("code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if _, err := os.Stat(filepath.Join(root, manifest.DefaultPath)); !os.IsNotExist(err) {
		t.Fatalf("failed provider lowering wrote a manifest: %v", err)
	}
}
