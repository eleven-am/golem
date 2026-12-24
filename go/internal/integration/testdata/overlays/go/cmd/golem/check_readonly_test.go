package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/tooling/codegen/manifest"
	"github.com/eleven-am/golem/go/internal/tooling/generate/publication"
)

func TestReadOnlyCommandsRefuseInterruptedPublication(t *testing.T) {
	module := t.TempDir()
	if err := os.WriteFile(filepath.Join(module, "go.mod"), []byte("module example.test/recovery\n\ngo 1.26.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	build := func(body string) manifest.Result {
		t.Helper()
		result, err := manifest.Build(manifest.Request{
			ModelFingerprint: ir.Fingerprint("model"), ContractFingerprint: ir.Fingerprint("contract"),
			Artifacts: []manifest.Artifact{{
				Path: "generated/value.gen.go", Kind: manifest.ArtifactModelGo,
				Content: []byte(manifest.GeneratedHeader + "\npackage generated\n" + body), GeneratedHeader: manifest.GeneratedHeader,
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	if _, err := publication.Apply(context.Background(), publication.Request{ModuleDir: module, Prospective: build("const Value = 1\n")}); err != nil {
		t.Fatal(err)
	}
	interruptPublication(t, module, "", build("const Value = 2\n"))
	before := treeSnapshot(t, module)

	for _, command := range []struct {
		arguments []string
		doctor    bool
	}{
		{arguments: []string{"check", "--schema", ".", "--app-out", "./app"}},
		{arguments: []string{"inspect", "--schema", "."}},
		{arguments: []string{"migration", "plan"}},
		{arguments: []string{"doctor", "--provider", "sqlite", "--dsn", filepath.Join(t.TempDir(), "missing.db"), "--json"}, doctor: true},
	} {
		var stdout, stderr bytes.Buffer
		code := run(context.Background(), module, command.arguments, &stdout, &stderr)
		report := stderr.String()
		if command.doctor {
			report = doctorDetail(t, stdout.String(), "GOLEM_DOCTOR_PUBLICATION_INTERRUPTED").Message
		}
		if code != 1 || !strings.Contains(report, "interrupted generation is pending") || !strings.Contains(report, "run golem generate") {
			t.Fatalf("%v code=%d stdout=%s stderr=%s", command.arguments, code, stdout.String(), stderr.String())
		}
		if after := treeSnapshot(t, module); !reflect.DeepEqual(before, after) {
			t.Fatalf("%v changed the module while a publication was pending", command.arguments)
		}
	}
}

func TestGenerateRecoversThePublicationCheckRefused(t *testing.T) {
	t.Parallel()
	module := writeSingleProviderModule(t)
	createInitialReviewedMigration(t, module)
	var stdout, stderr bytes.Buffer
	if code := runGolem(t, module, []string{"generate", "--app-out", "./app"}, &stdout, &stderr); code != 0 {
		t.Fatalf("generate code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	other, err := manifest.Build(manifest.Request{
		ModelFingerprint:    ir.Fingerprint(strings.Repeat("a", 64)),
		ContractFingerprint: ir.Fingerprint(strings.Repeat("b", 64)),
		Artifacts: []manifest.Artifact{{
			Path: "other/value.gen.go", Kind: manifest.ArtifactModelGo,
			Content: []byte(manifest.GeneratedHeader + "\npackage other\n"), GeneratedHeader: manifest.GeneratedHeader,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	interruptPublication(t, module, "other/manifest.json", other)
	journal := filepath.Join(module, ".golem", "generation-journal.json")

	stdout.Reset()
	stderr.Reset()
	if code := runGolem(t, module, []string{"check", "--app-out", "./app"}, &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "run golem generate") {
		t.Fatalf("check code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if _, err := os.Stat(journal); err != nil {
		t.Fatalf("check removed the pending journal: %v", err)
	}

	stdout.Reset()
	stderr.Reset()
	if code := runGolem(t, module, []string{"generate", "--app-out", "./app"}, &stdout, &stderr); code != 0 {
		t.Fatalf("recovering generate code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if _, err := os.Stat(journal); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("generate left the journal: %v", err)
	}
	if _, err := os.Stat(filepath.Join(module, "other", "manifest.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rolled-back unrelated inventory remains: %v", err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := runGolem(t, module, []string{"check", "--app-out", "./app"}, &stdout, &stderr); code != 0 {
		t.Fatalf("check after recovery code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
}

func interruptPublication(t *testing.T, module, manifestPath string, prospective manifest.Result) {
	t.Helper()
	interrupted := false
	_, err := publication.Apply(context.Background(), publication.Request{
		ModuleDir: module, ManifestPath: manifestPath, Prospective: prospective,
		Inject: func(step publication.Step, _ string) error {
			if !interrupted && step == publication.StepJournaled {
				interrupted = true
				return errors.New("simulated crash")
			}
			return nil
		},
	})
	if err == nil || !interrupted {
		t.Fatalf("publication was not interrupted after its journal: %v", err)
	}
}
