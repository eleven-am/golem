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

// addCompileFailure reports a failed schema compile: one diagnostic per
// compiler diagnostic, coded by doctorCompileCode, with its severity, its code
// as the cause, its message with the compiler's remedy when it names one, and
// its module-relative location. An error that carries no compiler
// diagnostics, and the Cause of one that does, is reported as
// GOLEM_DOCTOR_SCHEMA_COMPILE_FAILED with its message.
func (output *doctorOutput) addCompileFailure(err error) {
	var compiled *pipeline.DiagnosticsError
	if !errors.As(err, &compiled) {
		output.addDetail(doctorDiagnostic{Code: "GOLEM_DOCTOR_SCHEMA_COMPILE_FAILED", Severity: "error", Message: err.Error()})
		return
	}
	for _, diagnostic := range compiled.Diagnostics {
		output.addDetail(doctorDiagnostic{
			Code: doctorCompileCode(diagnostic), Severity: string(diagnostic.Severity), Cause: diagnostic.Code, Message: compilerMessage(diagnostic),
			File: diagnostic.Primary.RelativeFile, Line: diagnostic.Primary.StartLine, Column: diagnostic.Primary.StartColumn,
		})
	}
	if compiled.Cause != nil {
		output.addDetail(doctorDiagnostic{Code: "GOLEM_DOCTOR_SCHEMA_COMPILE_FAILED", Severity: "error", Message: compiled.Cause.Error()})
	}
}

func compilerMessage(diagnostic ir.Diagnostic) string {
	if diagnostic.Hint == "" {
		return diagnostic.Message
	}
	return diagnostic.Message + "; " + diagnostic.Hint
}

// doctorCompileCode returns GOLEM_DOCTOR_GO_ENVIRONMENT_UNUSABLE for a
// diagnostic naming an unusable go environment setting, and
// GOLEM_DOCTOR_SCHEMA_COMPILE_FAILED for every other compiler diagnostic.
func doctorCompileCode(diagnostic ir.Diagnostic) string {
	if diagnostic.Code == pipeline.GoEnvironmentCode {
		return "GOLEM_DOCTOR_GO_ENVIRONMENT_UNUSABLE"
	}
	return "GOLEM_DOCTOR_SCHEMA_COMPILE_FAILED"
}
