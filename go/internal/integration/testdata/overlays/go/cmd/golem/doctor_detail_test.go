package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/tooling/generate/pipeline"
)

type detailedDoctorDiagnostic struct {
	Code     string `json:"code"`
	Severity string `json:"severity"`
	Cause    string `json:"cause"`
	Message  string `json:"message"`
	File     string `json:"file"`
	Line     uint32 `json:"line"`
	Column   uint32 `json:"column"`
}

func TestDoctorExplainsAnUnusableGoEnvironment(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("a read-only build cache cannot be enforced for root")
	}
	t.Parallel()
	cache := filepath.Join(t.TempDir(), "read-only-cache")
	if err := os.Mkdir(cache, 0o555); err != nil {
		t.Fatal(err)
	}
	for _, testCase := range []struct {
		name      string
		set       []string
		unset     []string
		fragments []string
	}{
		{name: "unwritable GOCACHE", set: []string{"GOCACHE=" + cache}, fragments: []string{"GOCACHE is unusable", cache, "permission denied"}},
		{name: "unset HOME", unset: []string{"HOME", "GOCACHE", "XDG_CACHE_HOME", "GOPATH", "GOMODCACHE"}, fragments: []string{"GOMODCACHE is unusable"}},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			module := writeSingleProviderModule(t)
			stdout, stderr, code := runGolemWithEnvironment(t, module, testCase.set, testCase.unset, "doctor", "--provider", "sqlite", "--dsn", filepath.Join(t.TempDir(), "missing.db"), "--json")
			if code != 1 {
				t.Fatalf("doctor code=%d stdout=%s stderr=%s", code, stdout, stderr)
			}
			environment := doctorDetail(t, stdout, "GOLEM_DOCTOR_GO_ENVIRONMENT_UNUSABLE", testCase.fragments...)
			if environment.Severity != "error" || environment.Cause != "P1_GO_ENVIRONMENT" {
				t.Fatalf("environment diagnostic = %#v", environment)
			}
		})
	}
}

func TestDoctorLocatesASchemaSyntaxError(t *testing.T) {
	t.Parallel()
	module := writeSingleProviderModule(t)
	schema := filepath.Join(module, "schema.go")
	content, err := os.ReadFile(schema)
	if err != nil {
		t.Fatal(err)
	}
	line := uint32(bytes.Count(content, []byte("\n")) + 1)
	if err := os.WriteFile(schema, append(content, []byte("func broken( {\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	dsn := filepath.Join(t.TempDir(), "missing.db")
	stdout, stderr, code := runGolemWithEnvironment(t, module, nil, nil, "doctor", "--provider", "sqlite", "--dsn", dsn, "--json")
	if code != 1 {
		t.Fatalf("doctor code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	compile := doctorDetail(t, stdout, "GOLEM_DOCTOR_SCHEMA_COMPILE_FAILED")
	if compile.Cause != "P1_LOAD_PARSE" || compile.File != "schema.go" || compile.Line != line || compile.Column == 0 || compile.Message == "" {
		t.Fatalf("compile diagnostic = %#v, want P1_LOAD_PARSE at schema.go:%d", compile, line)
	}
	human, stderr, code := runGolemWithEnvironment(t, module, nil, nil, "doctor", "--provider", "sqlite", "--dsn", dsn)
	if code != 1 || !strings.Contains(human, "GOLEM_DOCTOR_SCHEMA_COMPILE_FAILED error cause=P1_LOAD_PARSE file=schema.go:") {
		t.Fatalf("human doctor code=%d stdout=%s stderr=%s", code, human, stderr)
	}
}

func TestDoctorNamesAnEditedGeneratedArtifact(t *testing.T) {
	t.Parallel()
	module := writeSingleProviderModule(t)
	createInitialReviewedMigration(t, module)
	runP8Command(t, module, "generate", "--app-out", "./app")
	registry := filepath.Join(module, "app", "zz_golem_registry.gen.go")
	content, err := os.ReadFile(registry)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(registry, append(content, []byte("\nvar edited = true\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := runGolemWithEnvironment(t, module, nil, nil, "doctor", "--provider", "sqlite", "--dsn", filepath.Join(t.TempDir(), "missing.db"), "--json")
	if code != 1 {
		t.Fatalf("doctor code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	generation := doctorDetail(t, stdout, "GOLEM_DOCTOR_GENERATION_INCOMPATIBLE")
	if generation.Cause != "artifact-edited" || generation.File != "app/zz_golem_registry.gen.go" || generation.Message == "" {
		t.Fatalf("generation diagnostic = %#v, want the edited registry", generation)
	}
}

func TestDoctorReportsAGoErrorWithModuleRelativePaths(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("an unreadable file cannot be enforced for root")
	}
	module := writeSingleProviderModule(t)
	createInitialReviewedMigration(t, module)
	runP8Command(t, module, "generate", "--app-out", "./app")
	lock := filepath.Join(module, ".golem", "generation.lock")
	if err := os.Chmod(lock, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(lock, 0o600) })
	stdout, stderr, code := runGolemWithEnvironment(t, module, nil, nil, "doctor", "--provider", "sqlite", "--dsn", filepath.Join(t.TempDir(), "missing.db"), "--json")
	if code != 1 {
		t.Fatalf("doctor code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	doctorDetail(t, stdout, "GOLEM_DOCTOR_MODULE_INVALID", ".golem/generation.lock", "permission denied")
	if strings.Contains(stdout, module) {
		t.Fatalf("doctor output names the absolute module path %s: %s", module, stdout)
	}
}

func TestDoctorReportsEachCompilerDiagnosticWithItsOwnSeverity(t *testing.T) {
	t.Parallel()
	output := newDoctorOutput("sqlite")
	output.addCompileFailure(&pipeline.DiagnosticsError{Diagnostics: []ir.Diagnostic{
		{Code: "P_TEST_WARNING", Severity: ir.SeverityWarning, Message: "advisory finding", Primary: ir.SourceSpan{RelativeFile: "schema.go", StartLine: 3, StartColumn: 1}},
		{Code: "P_TEST_ERROR", Severity: ir.SeverityError, Message: "blocking finding", Primary: ir.SourceSpan{RelativeFile: "schema.go", StartLine: 7, StartColumn: 2}},
	}})
	severities := map[string]string{}
	for _, diagnostic := range output.Diagnostics {
		severities[diagnostic.Cause] = diagnostic.Severity
	}
	if len(output.Diagnostics) != 2 || severities["P_TEST_WARNING"] != "warning" || severities["P_TEST_ERROR"] != "error" {
		t.Fatalf("doctor diagnostics = %#v, want the warning and the error each with its own severity", output.Diagnostics)
	}
}

func doctorDetail(t *testing.T, encoded, code string, fragments ...string) detailedDoctorDiagnostic {
	t.Helper()
	var output struct {
		Diagnostics []detailedDoctorDiagnostic `json:"diagnostics"`
	}
	if err := json.Unmarshal([]byte(encoded), &output); err != nil {
		t.Fatalf("doctor output %s: %v", encoded, err)
	}
	for _, diagnostic := range output.Diagnostics {
		if diagnostic.Code == code && containsAll(diagnostic.Message, fragments) {
			return diagnostic
		}
	}
	t.Fatalf("doctor output has no %s whose message contains %q: %s", code, fragments, encoded)
	return detailedDoctorDiagnostic{}
}

func containsAll(value string, fragments []string) bool {
	for _, fragment := range fragments {
		if !strings.Contains(value, fragment) {
			return false
		}
	}
	return true
}

func runGolemWithEnvironment(t *testing.T, directory string, set, unset []string, arguments ...string) (string, string, int) {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var environment []string
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		removed := false
		for _, candidate := range unset {
			removed = removed || name == candidate
		}
		if !removed {
			environment = append(environment, entry)
		}
	}
	command := exec.Command(executable, arguments...)
	command.Dir = directory
	command.Env = append(append(environment, set...), golemProcessVariable+"=1", golemProcessDirectoryVariable+"="+directory)
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	err = command.Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return stdout.String(), stderr.String(), 0
	case errors.As(err, &exit):
		return stdout.String(), stderr.String(), exit.ExitCode()
	default:
		t.Fatalf("golem %s process: %v", strings.Join(arguments, " "), err)
		return "", "", 0
	}
}
