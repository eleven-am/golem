package main

import (
	"errors"
	"fmt"
	"io"
	"strings"

	providerdrift "github.com/eleven-am/golem/go/internal/provider/drift"
)

// doctorDiagnostic is one finding of golem doctor. Cause, Message, File, Line
// and Column are optional detail: the machine-readable cause, its explanation,
// and the module-relative location it concerns. Only environment diagnostics
// name absolute paths, inside Message.
type doctorDiagnostic struct {
	Code       string `json:"code"`
	Severity   string `json:"severity"`
	ObjectType string `json:"objectType,omitempty"`
	ObjectName string `json:"objectName,omitempty"`
	Table      string `json:"table,omitempty"`
	Cause      string `json:"cause,omitempty"`
	Message    string `json:"message,omitempty"`
	File       string `json:"file,omitempty"`
	Line       uint32 `json:"line,omitempty"`
	Column     uint32 `json:"column,omitempty"`
}

type doctorOutput struct {
	FormatVersion uint16             `json:"formatVersion"`
	Release       string             `json:"release"`
	Provider      string             `json:"provider"`
	Capabilities  string             `json:"capabilities"`
	History       string             `json:"history"`
	Schema        string             `json:"schema"`
	Generation    string             `json:"generation"`
	Diagnostics   []doctorDiagnostic `json:"diagnostics"`
	moduleDir     string
}

func newDoctorOutput(provider string) doctorOutput {
	return doctorOutput{
		FormatVersion: diagnosticsFormatVersion,
		Release:       currentVersion().Version,
		Provider:      provider,
		Capabilities:  "fail",
		History:       "incomplete",
		Schema:        "unreachable",
		Generation:    "incompatible",
		Diagnostics:   []doctorDiagnostic{},
	}
}

func (output *doctorOutput) add(code, severity string) {
	output.addDetail(doctorDiagnostic{Code: code, Severity: severity})
}

func (output *doctorOutput) addObject(code, severity string, object providerdrift.Object) {
	output.addDetail(doctorDiagnostic{Code: code, Severity: severity, ObjectType: object.Type, ObjectName: object.Name, Table: object.Table})
}

// addDetail records diagnostic with its message rendered by renderError for
// the module, once the module is known, and by hideOutsidePaths unless it
// names an unusable go environment setting, whose absolute path is the fix
// the reader needs.
func (output *doctorOutput) addDetail(diagnostic doctorDiagnostic) {
	diagnostic.Message = renderError(output.moduleDir, diagnostic.Message)
	if diagnostic.Code != "GOLEM_DOCTOR_GO_ENVIRONMENT_UNUSABLE" {
		diagnostic.Message = hideOutsidePaths(diagnostic.Message)
	}
	output.Diagnostics = append(output.Diagnostics, diagnostic)
}

// invalidHistory marks the history invalid and reports it once, however many
// stages find it invalid.
func (output *doctorOutput) invalidHistory() {
	if output.History == "invalid" {
		return
	}
	output.History = "invalid"
	output.add("GOLEM_DOCTOR_HISTORY_INVALID", "error")
}

func (output *doctorOutput) incompleteHistory() {
	output.History = "incomplete"
	output.add("GOLEM_DOCTOR_HISTORY_INCOMPLETE", "warning")
}

func (output doctorOutput) healthy() bool {
	return output.Capabilities == "pass" && output.History == "current" && output.Schema == "current" && output.Generation == "current"
}

// emitDoctorOutput writes the report and returns the doctor exit code: 0 when
// every area is current, and 1 when one is not or the report cannot be written.
func emitDoctorOutput(stdout, stderr io.Writer, output doctorOutput, jsonOutput bool) int {
	if err := writeDoctorOutput(stdout, output, jsonOutput); err != nil {
		writeError(stderr, errors.New("diagnostic output failed"))
		return 1
	}
	if output.healthy() {
		return 0
	}
	return 1
}

func writeDoctorOutput(writer io.Writer, output doctorOutput, jsonOutput bool) error {
	if jsonOutput {
		return encodeJSON(writer, output)
	}
	if _, err := fmt.Fprintf(writer, "release: %s\nprovider: %s\ncapabilities: %s\nhistory: %s\nschema: %s\ngeneration: %s\ndiagnostics:\n", output.Release, output.Provider, output.Capabilities, output.History, output.Schema, output.Generation); err != nil {
		return err
	}
	for _, diagnostic := range output.Diagnostics {
		if _, err := fmt.Fprintf(writer, "  %s %s%s\n", diagnostic.Code, diagnostic.Severity, diagnostic.humanDetail()); err != nil {
			return err
		}
	}
	return nil
}

func (diagnostic doctorDiagnostic) humanDetail() string {
	var detail strings.Builder
	if diagnostic.ObjectName != "" {
		fmt.Fprintf(&detail, " object=%s name=%q", diagnostic.ObjectType, diagnostic.ObjectName)
		if diagnostic.Table != "" {
			fmt.Fprintf(&detail, " table=%q", diagnostic.Table)
		}
	}
	if diagnostic.Cause != "" {
		fmt.Fprintf(&detail, " cause=%s", diagnostic.Cause)
	}
	if diagnostic.File != "" {
		fmt.Fprintf(&detail, " file=%s", diagnostic.location())
	}
	if diagnostic.Message != "" {
		fmt.Fprintf(&detail, " message=%q", diagnostic.Message)
	}
	return detail.String()
}

func (diagnostic doctorDiagnostic) location() string {
	switch {
	case diagnostic.Line == 0:
		return diagnostic.File
	case diagnostic.Column == 0:
		return fmt.Sprintf("%s:%d", diagnostic.File, diagnostic.Line)
	default:
		return fmt.Sprintf("%s:%d:%d", diagnostic.File, diagnostic.Line, diagnostic.Column)
	}
}
