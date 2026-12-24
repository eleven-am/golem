package pipeline

import (
	"context"
	"errors"
	"os"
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

func TestExplainGoFailureKeepsAFailedGoCommandBesideItsCause(t *testing.T) {
	failure := &gotoolchain.CommandError{Arguments: []string{"list", "-deps"}, Err: errors.New("exit status 1"), Stderr: "go: cannot write cache"}
	if got := explainGoFailure(context.Background(), failure); got != error(failure) {
		t.Fatalf("working environment changed the error to %v", got)
	}
	other := errors.New("schema root is missing")
	cache := unwritableDirectory(t)
	t.Setenv("GOCACHE", cache)
	if got := explainGoFailure(context.Background(), other); got != other {
		t.Fatalf("a failure without a go command became %v", got)
	}
	var compiled *DiagnosticsError
	if !errors.As(explainGoFailure(context.Background(), failure), &compiled) || len(compiled.Diagnostics) != 2 ||
		compiled.Diagnostics[0].Code != GoEnvironmentCode || compiled.Diagnostics[1].Code != GoCommandCode || !strings.Contains(compiled.Diagnostics[1].Message, "go list -deps") {
		t.Fatalf("explained go command failure = %#v", compiled)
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
