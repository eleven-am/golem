package main

import (
	"io"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
)

var urlPattern = regexp.MustCompile(`(?i)[a-z][a-z0-9+.-]+:/+[^[:space:]"'<>]+`)

// renderError returns message as golem prints it. Every occurrence of
// moduleDir becomes module-relative: a path below the module loses the module
// prefix and the module directory itself becomes ".". Every URL becomes
// <redacted>, because a data source name can carry credentials; that includes
// the single-slash "scheme:/" form path cleaning leaves, for a scheme of two
// or more characters, so a Windows drive path such as C:/ is kept. Paths outside
// the module stay absolute. An empty moduleDir only redacts URLs.
func renderError(moduleDir, message string) string {
	if moduleDir != "" {
		message = strings.ReplaceAll(message, strings.TrimRight(moduleDir, `/\`)+string(filepath.Separator), "")
		message = strings.ReplaceAll(message, moduleDir, ".")
	}
	return urlPattern.ReplaceAllString(message, "<redacted>")
}

// renderDiagnostics returns a copy of diagnostics whose messages and hints
// are rendered by renderError.
func renderDiagnostics(moduleDir string, diagnostics []ir.Diagnostic) []ir.Diagnostic {
	rendered := make([]ir.Diagnostic, len(diagnostics))
	for index, diagnostic := range diagnostics {
		diagnostic.Message = renderError(moduleDir, diagnostic.Message)
		diagnostic.Hint = renderError(moduleDir, diagnostic.Hint)
		diagnostic.Related = append([]ir.DiagnosticLabel(nil), diagnostic.Related...)
		for labelIndex := range diagnostic.Related {
			diagnostic.Related[labelIndex].Message = renderError(moduleDir, diagnostic.Related[labelIndex].Message)
		}
		rendered[index] = diagnostic
	}
	return rendered
}

// errorStream is the standard error of a golem command. Everything a command
// writes there is an error report, so every write passes through renderError
// for the module that contains the command's directory.
type errorStream struct {
	writer    io.Writer
	moduleDir string
}

// newErrorStream returns the standard error for a command run in directory.
// Outside any module it only redacts URLs.
func newErrorStream(writer io.Writer, directory string) errorStream {
	module, err := resolveModule(directory)
	if err != nil {
		return errorStream{writer: writer}
	}
	return errorStream{writer: writer, moduleDir: module.directory}
}

// Write renders p and writes the result, reporting p as fully written.
func (stream errorStream) Write(p []byte) (int, error) {
	if _, err := io.WriteString(stream.writer, renderError(stream.moduleDir, string(p))); err != nil {
		return 0, err
	}
	return len(p), nil
}
