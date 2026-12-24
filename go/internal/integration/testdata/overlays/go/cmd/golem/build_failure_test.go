package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/tooling/generate/pipeline"
)

func explainedFailure() *pipeline.DiagnosticsError {
	environment := ir.NewError(pipeline.GoEnvironmentCode, "GOCACHE is unusable: /cache is not writable", ir.SourceSpan{})
	return &pipeline.DiagnosticsError{Diagnostics: []ir.Diagnostic{environment}, Cause: errors.New("prospective package load: cause canary")}
}

func TestEveryBuildFailureReportPrintsTheCauseItExplains(t *testing.T) {
	t.Parallel()
	var stdout, stderr bytes.Buffer
	writeBuildFailure(&stdout, &stderr, "", explainedFailure())
	if !strings.Contains(stdout.String(), pipeline.GoEnvironmentCode) || !strings.Contains(stderr.String(), "cause canary") {
		t.Errorf("build failure stdout=%s stderr=%s, want the diagnostic and its cause", stdout.String(), stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	writeMigrationPlanBuildFailure(&stdout, &stderr, "", migrationPlanOptions{}, explainedFailure())
	if !strings.Contains(stdout.String(), pipeline.GoEnvironmentCode) || !strings.Contains(stderr.String(), "cause canary") {
		t.Errorf("migration plan failure stdout=%s stderr=%s, want the diagnostic and its cause", stdout.String(), stderr.String())
	}
	output := newDoctorOutput("sqlite")
	output.addCompileFailure(explainedFailure())
	if len(output.Diagnostics) != 2 || output.Diagnostics[0].Code != "GOLEM_DOCTOR_GO_ENVIRONMENT_UNUSABLE" || output.Diagnostics[1].Code != "GOLEM_DOCTOR_SCHEMA_COMPILE_FAILED" || !strings.Contains(output.Diagnostics[1].Message, "cause canary") {
		t.Errorf("doctor diagnostics = %#v, want the environment and the cause", output.Diagnostics)
	}
}
