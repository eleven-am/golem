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

func TestExplainGoFailureExplainsEveryFailureAndKeepsIt(t *testing.T) {
	command := &gotoolchain.CommandError{Arguments: []string{"list", "-deps"}, Err: errors.New("exit status 1"), Stderr: "go: cannot write cache"}
	if got := explainGoFailure(context.Background(), command); got != error(command) {
		t.Fatalf("working environment changed the error to %v", got)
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
