package pipeline

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/tooling/compiler/load"
	"github.com/eleven-am/golem/go/internal/tooling/gotoolchain"
)

func TestBuildExplainsAGoListFailureByTheSettingThatCausedIt(t *testing.T) {
	cache := unwritableDirectory(t)
	t.Setenv("GOCACHE", cache)
	_, err := Build(context.Background(), multipackageRequest(t))
	var compiled *DiagnosticsError
	if !errors.As(err, &compiled) || len(compiled.Diagnostics) < 2 {
		t.Fatalf("Build error = %v, want the environment diagnostic and the go list failure", err)
	}
	environment := compiled.Diagnostics[0]
	if environment.Code != GoEnvironmentCode || !strings.Contains(environment.Message, "GOCACHE") || !strings.Contains(environment.Message, cache) || environment.Hint == "" {
		t.Fatalf("first diagnostic = %#v, want GOCACHE named with its path and remedy", environment)
	}
	if !hasDiagnostic(compiled, load.GoListFailedCode) {
		t.Fatalf("diagnostics = %#v, want the go list failure kept", compiled.Diagnostics)
	}
}

func TestExplainGoFailureExplainsEveryFailureAndKeepsIt(t *testing.T) {
	command := &gotoolchain.CommandError{Arguments: []string{"list", "-deps"}, Err: errors.New("exit status 1"), Stderr: "go: cannot write cache"}
	var healthy *DiagnosticsError
	if !errors.As(explainGoFailure(context.Background(), command), &healthy) || len(healthy.Diagnostics) != 1 || healthy.Cause != nil || healthy.Diagnostics[0].Code != load.GoListFailedCode {
		t.Fatalf("go command failure in a working environment = %#v, want it as P1_LOAD_GO_LIST alone", healthy)
	}
	cache := unwritableDirectory(t)
	t.Setenv("GOCACHE", cache)
	var compiled *DiagnosticsError
	if !errors.As(explainGoFailure(context.Background(), command), &compiled) || len(compiled.Diagnostics) != 2 || compiled.Cause != nil ||
		compiled.Diagnostics[0].Code != GoEnvironmentCode || compiled.Diagnostics[1].Code != load.GoListFailedCode || !strings.Contains(compiled.Diagnostics[1].Message, "go list -deps") {
		t.Errorf("explained go command failure = %#v, want the GOCACHE diagnostic and the failed command as P1_LOAD_GO_LIST", compiled)
	}
	failure := errors.New("prospective package load: go list failed")
	explained := explainGoFailure(context.Background(), failure)
	compiled = nil
	if !errors.As(explained, &compiled) || len(compiled.Diagnostics) != 1 || compiled.Diagnostics[0].Code != GoEnvironmentCode ||
		!strings.Contains(compiled.Diagnostics[0].Message, cache) || !errors.Is(explained, failure) {
		t.Errorf("explained %v = %#v, want the GOCACHE diagnostic and the failure kept as its cause", failure, explained)
	}
}

const pinFailureChild = "GOLEM_PIPELINE_PIN_FAILURE_CHILD"

func TestBuildReportsABrokenGoPinOnce(t *testing.T) {
	if os.Getenv(pinFailureChild) == t.Name() {
		_, err := Build(context.Background(), multipackageRequest(t))
		if err == nil {
			t.Fatal("Build succeeded without a go command")
		}
		os.Stdout.WriteString("BUILD ERROR: " + err.Error() + "\n")
		return
	}
	child := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$", "-test.count=1", "-test.v")
	child.Env = append(os.Environ(), pinFailureChild+"="+t.Name(), "PATH="+t.TempDir())
	output, err := child.CombinedOutput()
	if err != nil {
		t.Fatalf("Build in a child process without a go command: %v\n%s", err, output)
	}
	report := string(output)
	if strings.Count(report, "cannot find installed") != 1 || !strings.Contains(report, GoEnvironmentCode) || strings.Contains(report, load.GoListFailedCode) {
		t.Fatalf("child output:\n%s\nwant the pin failure once, as %s", report, GoEnvironmentCode)
	}
}

func unwritableDirectory(t *testing.T) string {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("an unwritable directory cannot be enforced for root")
	}
	directory := filepath.Join(t.TempDir(), "unwritable")
	if err := os.Mkdir(directory, 0o555); err != nil {
		t.Fatal(err)
	}
	return directory
}

func hasDiagnostic(compiled *DiagnosticsError, code string) bool {
	for _, diagnostic := range compiled.Diagnostics {
		if diagnostic.Code == code {
			return true
		}
	}
	return false
}
