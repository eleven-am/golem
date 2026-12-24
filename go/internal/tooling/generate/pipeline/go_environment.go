package pipeline

import (
	"context"
	"errors"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/tooling/compiler/load"
	"github.com/eleven-am/golem/go/internal/tooling/gotoolchain"
)

// GoEnvironmentCode identifies a diagnostic naming a setting of the
// environment golem runs the go command in that makes the go command fail.
// Its message names the absolute path involved and its hint the remedy.
const GoEnvironmentCode = "P1_GO_ENVIRONMENT"

// explainGoFailure returns err unchanged when it is nil or when
// gotoolchain.Explain finds every setting usable. Otherwise it returns a
// DiagnosticsError with one GoEnvironmentCode error per unusable setting,
// followed by err's own diagnostics; a failed go command as a
// load.GoListFailedCode error; or any other failure as its Cause. Explain
// inspects the environment rather than err, so every failure is explained the
// same way, whichever stage or library produced it.
func explainGoFailure(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	problems := gotoolchain.Explain(ctx)
	if len(problems) == 0 {
		return err
	}
	diagnostics := make([]ir.Diagnostic, 0, len(problems))
	for _, problem := range problems {
		diagnostic := ir.NewError(GoEnvironmentCode, problem.Error(), ir.SourceSpan{})
		diagnostic.Hint = problem.Remedy
		diagnostics = append(diagnostics, diagnostic)
	}
	var compiled *DiagnosticsError
	if errors.As(err, &compiled) {
		return &DiagnosticsError{Diagnostics: append(diagnostics, compiled.Diagnostics...), Cause: compiled.Cause}
	}
	var command *gotoolchain.CommandError
	if errors.As(err, &command) {
		return &DiagnosticsError{Diagnostics: append(diagnostics, ir.NewError(load.GoListFailedCode, err.Error(), ir.SourceSpan{}))}
	}
	return &DiagnosticsError{Diagnostics: diagnostics, Cause: err}
}
