package main

import (
	"context"
	"errors"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/tooling/generate/pipeline"
)

// analyzeDoctorSchema compiles and analyses the schema the way generation
// does. When that fails it reports why and returns false.
func analyzeDoctorSchema(ctx context.Context, output *doctorOutput, directory string, options doctorOptions, generation doctorGeneration, head *ir.ModelIR) (*pipeline.Analysis, bool) {
	request := pipelineRequest(directory, commonOptions{schemaPattern: options.schemaPattern, root: options.root}, generation.app, generation.previous)
	request.Compile.PreviousModel = head
	analysis, err := pipeline.Analyze(ctx, request)
	if err != nil {
		output.addCompileFailure(err)
		return nil, false
	}
	return analysis, true
}

// addCompileFailure reports a failed schema compile as
// GOLEM_DOCTOR_SCHEMA_COMPILE_FAILED: one diagnostic per compiler diagnostic,
// with its severity, its code as the cause, its message with the compiler's
// remedy when it names one, and its module-relative location. An error that
// carries no compiler diagnostics is reported with its message.
func (output *doctorOutput) addCompileFailure(err error) {
	var compiled *pipeline.DiagnosticsError
	if !errors.As(err, &compiled) {
		output.addDetail(doctorDiagnostic{Code: "GOLEM_DOCTOR_SCHEMA_COMPILE_FAILED", Severity: "error", Message: err.Error()})
		return
	}
	for _, diagnostic := range compiled.Diagnostics {
		output.addDetail(doctorDiagnostic{
			Code: "GOLEM_DOCTOR_SCHEMA_COMPILE_FAILED", Severity: string(diagnostic.Severity), Cause: diagnostic.Code, Message: compilerMessage(diagnostic),
			File: diagnostic.Primary.RelativeFile, Line: diagnostic.Primary.StartLine, Column: diagnostic.Primary.StartColumn,
		})
	}
}

func compilerMessage(diagnostic ir.Diagnostic) string {
	if diagnostic.Hint == "" {
		return diagnostic.Message
	}
	return diagnostic.Message + "; " + diagnostic.Hint
}
