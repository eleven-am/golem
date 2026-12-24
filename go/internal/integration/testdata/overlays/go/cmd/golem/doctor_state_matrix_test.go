package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/tooling/codegen/manifest"
	"github.com/eleven-am/golem/go/provider/postgresql/testenv"
)

func TestDoctorStateMatrixBothProviders(t *testing.T) {
	t.Parallel()
	module := writeSingleProviderModule(t)
	canary := "doctor-secret-host-user-password"
	database := filepath.Join(t.TempDir(), canary+".db")
	if err := os.WriteFile(database, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	doctorArgs := []string{"doctor", "--provider", "sqlite", "--dsn", database, "--json"}
	var stdout, stderr bytes.Buffer
	if code := runGolem(t, module, doctorArgs, &stdout, &stderr); code != 1 {
		t.Fatalf("incomplete doctor code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	var incomplete doctorOutput
	if err := json.Unmarshal(stdout.Bytes(), &incomplete); err != nil || incomplete.Capabilities != "pass" || incomplete.History != "incomplete" || incomplete.Schema != "drift" || incomplete.Generation != "incompatible" {
		t.Fatalf("incomplete doctor=%#v err=%v", incomplete, err)
	}
	missing := filepath.Join(t.TempDir(), "missing.db")
	stdout.Reset()
	stderr.Reset()
	if code := runGolem(t, module, []string{"doctor", "--provider", "sqlite", "--dsn", missing, "--json"}, &stdout, &stderr); code != 1 {
		t.Fatalf("unreachable doctor code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	var unreachable doctorOutput
	if err := json.Unmarshal(stdout.Bytes(), &unreachable); err != nil || unreachable.Capabilities != "fail" || unreachable.Schema != "unreachable" {
		t.Fatalf("unreachable doctor=%#v err=%v", unreachable, err)
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatalf("unreachable doctor created target: %v", err)
	}

	stdout.Reset()
	stderr.Reset()
	if code := runGolem(t, module, []string{"migration", "new", "--name", "initial"}, &stdout, &stderr); code != 0 {
		t.Fatalf("migration new code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	databaseBeforeDoctor, err := os.ReadFile(database)
	if err != nil {
		t.Fatal(err)
	}
	moduleBeforeDoctor := treeSnapshot(t, module)
	stdout.Reset()
	stderr.Reset()
	if code := runGolem(t, module, doctorArgs, &stdout, &stderr); code != 1 {
		t.Fatalf("pending doctor code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	var pending doctorOutput
	if err := json.Unmarshal(stdout.Bytes(), &pending); err != nil {
		t.Fatal(err)
	}
	if pending.Capabilities != "pass" || pending.History != "pending" || pending.Schema != "drift" || pending.Generation != "incompatible" {
		t.Fatalf("pending doctor = %#v", pending)
	}
	if strings.Contains(stdout.String(), canary) || strings.Contains(stderr.String(), canary) {
		t.Fatalf("doctor disclosed DSN canary: stdout=%s stderr=%s", stdout.String(), stderr.String())
	}
	if moduleAfterDoctor := treeSnapshot(t, module); !reflect.DeepEqual(moduleBeforeDoctor, moduleAfterDoctor) {
		t.Fatal("doctor modified the application module")
	}
	databaseAfterDoctor, err := os.ReadFile(database)
	if err != nil || !bytes.Equal(databaseBeforeDoctor, databaseAfterDoctor) {
		t.Fatalf("doctor modified the existing SQLite database: err=%v", err)
	}

	stdout.Reset()
	stderr.Reset()
	if code := runGolem(t, module, []string{"generate", "--app-out", "./app"}, &stdout, &stderr); code != 0 {
		t.Fatalf("generate code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := runGolem(t, module, doctorArgs, &stdout, &stderr); code != 1 {
		t.Fatalf("generated pending doctor code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if err := json.Unmarshal(stdout.Bytes(), &pending); err != nil || pending.Generation != "current" || pending.History != "pending" || pending.Schema != "drift" {
		t.Fatalf("generated pending doctor=%#v err=%v", pending, err)
	}

	stdout.Reset()
	stderr.Reset()
	if code := runGolem(t, module, []string{"migration", "apply", "--provider", "sqlite", "--dsn", database}, &stdout, &stderr); code != 0 {
		t.Fatalf("migration apply after doctor code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	var applied migrationApplyOutput
	if err := json.Unmarshal(stdout.Bytes(), &applied); err != nil || len(applied.Applied) != 1 || applied.Applied[0] != "0001_initial" {
		t.Fatalf("doctor changed the live ledger before explicit apply: output=%#v err=%v", applied, err)
	}

	var first, second, firstErr, secondErr bytes.Buffer
	if code := runGolem(t, module, doctorArgs, &first, &firstErr); code != 0 {
		t.Fatalf("current doctor code=%d stdout=%s stderr=%s", code, first.String(), firstErr.String())
	}
	if code := runGolem(t, module, doctorArgs, &second, &secondErr); code != 0 {
		t.Fatalf("repeat doctor code=%d stdout=%s stderr=%s", code, second.String(), secondErr.String())
	}
	if !bytes.Equal(first.Bytes(), second.Bytes()) {
		t.Fatal("doctor output changed across identical runs")
	}
	var current doctorOutput
	if err := json.Unmarshal(first.Bytes(), &current); err != nil {
		t.Fatal(err)
	}
	if current.Capabilities != "pass" || current.History != "current" || current.Schema != "current" || current.Generation != "current" {
		t.Fatalf("current doctor = %#v", current)
	}
	if !reflect.DeepEqual(current.Diagnostics, secondDoctorDiagnostics(t, second.Bytes())) {
		t.Fatal("doctor diagnostic sequence is not deterministic")
	}
	if strings.Contains(first.String(), canary) || strings.Contains(firstErr.String(), canary) {
		t.Fatalf("doctor disclosed DSN canary: stdout=%s stderr=%s", first.String(), firstErr.String())
	}

	manifestBytes, err := os.ReadFile(filepath.Join(module, filepath.FromSlash(manifest.DefaultPath)))
	if err != nil {
		t.Fatal(err)
	}
	generated, err := manifest.Parse(manifestBytes)
	if err != nil || len(generated.Artifacts) == 0 {
		t.Fatalf("parse generated manifest: %v", err)
	}
	target := filepath.Join(module, filepath.FromSlash(generated.Artifacts[0].Path))
	content, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, append(content, []byte("\n// tampered\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	var tamperedOut, tamperedErr bytes.Buffer
	if code := runGolem(t, module, doctorArgs, &tamperedOut, &tamperedErr); code != 1 {
		t.Fatalf("tampered doctor code=%d stdout=%s stderr=%s", code, tamperedOut.String(), tamperedErr.String())
	}
	var tampered doctorOutput
	if err := json.Unmarshal(tamperedOut.Bytes(), &tampered); err != nil || tampered.Generation != "incompatible" {
		t.Fatalf("tampered generation doctor=%#v err=%v", tampered, err)
	}

	// Corrupt only the provider history after every other SQLite state has been
	// observed. Doctor must classify immutable-history corruption as invalid; it
	// must not attempt to repair or reinterpret it.
	providerManifest := filepath.Join(module, "migrations", "sqlite", "manifest.json")
	if err := os.WriteFile(providerManifest, []byte("{not-a-valid-history"), 0o644); err != nil {
		t.Fatal(err)
	}
	var invalidOut, invalidErr bytes.Buffer
	if code := runGolem(t, module, doctorArgs, &invalidOut, &invalidErr); code != 1 {
		t.Fatalf("invalid-history doctor code=%d stdout=%s stderr=%s", code, invalidOut.String(), invalidErr.String())
	}
	var invalid doctorOutput
	if err := json.Unmarshal(invalidOut.Bytes(), &invalid); err != nil || invalid.History != "invalid" {
		t.Fatalf("invalid-history doctor=%#v err=%v", invalid, err)
	}

	// The named evidence gate includes every configured PostgreSQL profile. Each
	// configured profile receives a collision-resistant disposable database so
	// its public and _golem schemas can exercise the same exact state machine
	// without touching a shared application database.
	for _, profile := range []struct {
		name string
		env  string
	}{
		{name: "postgresql-c", env: "GOLEM_TEST_POSTGRES_DSN"},
	} {
		t.Run(profile.name, func(t *testing.T) {
			dsn := strings.TrimSpace(os.Getenv(profile.env))
			if dsn == "" {
				testenv.SkipMissingPostgreSQLf(t, "%s is not configured", profile.env)
			}
			exerciseP8DoctorPostgreSQLMatrix(t, dsn)
		})
	}
}

type doctorState struct {
	capabilities string
	history      string
	schema       string
	generation   string
}

func assertDoctorState(t *testing.T, module, provider, dsn string, want doctorState) doctorOutput {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := runGolem(t, module, []string{"doctor", "--provider", provider, "--dsn", dsn, "--json"}, &stdout, &stderr)
	if want.capabilities == "pass" && want.history == "current" && want.schema == "current" && want.generation == "current" {
		if code != 0 {
			t.Fatalf("doctor code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
		}
	} else if code != 1 {
		t.Fatalf("doctor code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	var output doctorOutput
	if err := json.Unmarshal(stdout.Bytes(), &output); err != nil {
		t.Fatal(err)
	}
	if output.Provider != provider || output.Capabilities != want.capabilities || output.History != want.history || output.Schema != want.schema || output.Generation != want.generation {
		t.Fatalf("doctor state=%#v want=%#v", output, want)
	}
	if strings.Contains(stdout.String(), dsn) || strings.Contains(stderr.String(), dsn) {
		t.Fatal("doctor disclosed its DSN")
	}
	return output
}

func runP8Command(t *testing.T, module string, arguments ...string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if code := runGolem(t, module, arguments, &stdout, &stderr); code != 0 {
		t.Fatalf("golem %s code=%d stdout=%s stderr=%s", strings.Join(arguments, " "), code, stdout.String(), stderr.String())
	}
}
