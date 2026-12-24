package pipeline

import (
	"context"
	"errors"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/tooling/compiler/load"
	"github.com/eleven-am/golem/go/internal/tooling/gotoolchain"
)

const (
	// GoEnvironmentCode identifies a diagnostic naming a setting of the
	// environment golem runs the go command in that makes the go command fail.
	// Its message names the absolute path involved and its hint the remedy.
	GoEnvironmentCode = "P1_GO_ENVIRONMENT"
	// GoCommandCode identifies the diagnostic of a go command, other than the
	// schema load, that failed in an unusable environment.
	GoCommandCode = "P1_GO_COMMAND"
)

// explainGoFailure returns err unchanged unless a go command failed and
// gotoolchain.Explain finds unusable settings. Then it returns a
// DiagnosticsError with one GoEnvironmentCode error per setting, followed by
// err's own diagnostics, or by err as a GoCommandCode error when it carries
// none.
func explainGoFailure(ctx context.Context, err error) error {
	if !goCommandFailed(err) {
		return err
	}
	problems := gotoolchain.Explain(ctx)
	if len(problems) == 0 {
		return err
	}
	diagnostics := make([]ir.Diagnostic, 0, len(problems)+1)
	for _, problem := range problems {
		diagnostic := ir.NewError(GoEnvironmentCode, problem.Error(), ir.SourceSpan{})
		diagnostic.Hint = problem.Remedy
		diagnostics = append(diagnostics, diagnostic)
	}
	var compiled *DiagnosticsError
	if errors.As(err, &compiled) {
		return &DiagnosticsError{Diagnostics: append(diagnostics, compiled.Diagnostics...)}
	}
	return &DiagnosticsError{Diagnostics: append(diagnostics, ir.NewError(GoCommandCode, err.Error(), ir.SourceSpan{}))}
}

func goCommandFailed(err error) bool {
	var command *gotoolchain.CommandError
	if errors.As(err, &command) {
		return true
	}
	var compiled *DiagnosticsError
	if !errors.As(err, &compiled) {
		return false
	}
	for _, diagnostic := range compiled.Diagnostics {
		if diagnostic.Code == load.GoListFailedCode {
			return true
		}
	}
	return false
}
