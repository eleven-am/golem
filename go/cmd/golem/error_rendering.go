package main

import (
	"io"
	"regexp"
	"strings"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
)

const secretKeys = `[a-z0-9_.-]*(?:password|passwd|pwd|secret|token|api[_-]?key|access[_-]?key)[a-z0-9_.-]*`

var (
	urlPattern        = regexp.MustCompile(`(?i)[a-z][a-z0-9+.-]+:/+[^[:space:]"'<>]+`)
	secretPattern     = regexp.MustCompile(`(?i)((?:\b` + secretKeys + `\s*=|"` + secretKeys + `"\s*:)\s*)(?:'[^']*'?|"[^"]*"?|[^[:space:]&;,"'<>=][^[:space:]&;,"'<>]*)`)
	userinfoPattern   = regexp.MustCompile(`[^[:space:]/\\:@"'<>]+:[^[:space:]/\\@"'<>]+@[^[:space:]/\\"'<>]+`)
	absolutePath      = regexp.MustCompile(`(^|[^A-Za-z0-9._~/\\-])(?:[A-Za-z]:[\\/]|\.\.[\\/]|~[\\/]|/)[^[:space:]"'<>]+`)
	pathSeparatorOnly = regexp.MustCompile(`[/\\]`)
)

// renderError returns message as golem prints it. Secrets are redacted
// first, because a data source name can carry credentials: every URL,
// including the single-slash "scheme:/" form path cleaning leaves for a
// scheme of two or more characters (so a Windows drive path such as C:/ is
// kept), the value of every secret setting, written key=value, key = 'quoted'
// or "key":"json", whose key names a secret anywhere in it (DB_PASSWORD) and
// whose quoted value runs to the end of the message when its quote is never
// closed, and every user:pass@host without a scheme become
// <redacted>. Then every path in the module becomes
// module-relative: a path that starts with moduleDir and a separator loses
// that prefix, and moduleDir as a whole token becomes ".". Paths outside the
// module, including a sibling that only shares its prefix, stay absolute. An
// empty moduleDir only redacts secrets.
func renderError(moduleDir, message string) string {
	message = urlPattern.ReplaceAllString(message, "<redacted>")
	message = secretPattern.ReplaceAllString(message, "${1}<redacted>")
	message = userinfoPattern.ReplaceAllString(message, "<redacted>")
	return relativizeModulePaths(moduleDir, message)
}

// hideOutsidePaths replaces every absolute path left in a rendered message,
// which renderError leaves only for paths outside the module, with <path>.
// Output that is shared beyond the machine that produced it applies it.
func hideOutsidePaths(message string) string {
	return absolutePath.ReplaceAllString(message, "${1}<path>")
}

func relativizeModulePaths(moduleDir, message string) string {
	if moduleDir == "" {
		return message
	}
	root := strings.TrimRight(moduleDir, `/\`)
	pattern := pathSeparatorOnly
	if root != "" {
		pattern = regexp.MustCompile(regexp.QuoteMeta(root) + `([/\\]|$|[^A-Za-z0-9._~/\\-])`)
	}
	var rendered strings.Builder
	last := 0
	for _, match := range pattern.FindAllStringIndex(message, -1) {
		start, end := match[0], match[1]
		if start > 0 && isPathByte(message[start-1]) {
			continue
		}
		rendered.WriteString(message[last:start])
		if following := strings.TrimPrefix(message[start:end], root); following != "/" && following != `\` {
			rendered.WriteString("." + following)
		}
		last = end
	}
	rendered.WriteString(message[last:])
	return rendered.String()
}

func isPathByte(value byte) bool {
	return value >= 'a' && value <= 'z' || value >= 'A' && value <= 'Z' || value >= '0' && value <= '9' || strings.IndexByte("._~-/\\", value) >= 0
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

// errorStream is the standard error of a golem command. It carries the
// command's error reports, its usage text and generate's nested-writes
// summary, and every write passes through renderError for the module that
// contains the command's directory.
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
