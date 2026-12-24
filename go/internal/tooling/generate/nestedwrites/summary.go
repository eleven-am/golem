package nestedwrites

import (
	"fmt"
	"io"
	"strings"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/tooling/compiler/resolve"
)

// WriteSummary writes one human-readable line per change and warning in
// report to writer, plus one line when an edited baseline prevents the
// comparison. It writes nothing for an empty report and returns the first
// write error.
func WriteSummary(writer io.Writer, report Report) error {
	var lines []string
	if report.Baseline == BaselineEdited {
		lines = append(lines, "golem: nested writes: the published GraphQL schema was edited after generation, so removed relation inputs cannot be listed")
	}
	for _, change := range report.Changes {
		line := fmt.Sprintf("golem: nested writes: %s.%s (%s, nested=%s) removes", change.Model, change.Field, change.Target, change.Level)
		if len(change.RemovedActions) != 0 {
			line += " actions " + strings.Join(change.RemovedActions, ", ")
		}
		if len(change.RemovedInputTypes) != 0 {
			if len(change.RemovedActions) != 0 {
				line += ";"
			}
			line += " input types " + strings.Join(change.RemovedInputTypes, ", ")
		}
		if change.Restore != "" {
			line += fmt.Sprintf("; restore with %s", restoreDeclarations(change.Restore, change.RestoreAt))
		}
		lines = append(lines, line)
	}
	for _, warning := range report.Warnings {
		lines = append(lines, fmt.Sprintf("golem: warning: nested writes: %s.%s offers %s on %s, which has no GraphQL %s root", warning.Model, warning.Field, strings.Join(warning.Actions, ", "), warning.Target, strings.Join(warning.MissingRoots, ", ")))
	}
	for _, line := range lines {
		if _, err := fmt.Fprintln(writer, line); err != nil {
			return err
		}
	}
	return nil
}

func restoreDeclarations(level ir.NestedWriteLevel, sources []resolve.LevelSource) string {
	var declarations []string
	for _, source := range sources {
		switch source {
		case resolve.LevelFromTag:
			declarations = append(declarations, fmt.Sprintf("nested=%s on the field", level))
		case resolve.LevelFromModel:
			declarations = append(declarations, fmt.Sprintf("GraphQLNestedWrites(golem.%s) on the model", level.ConstantName()))
		case resolve.LevelFromSchema:
			declarations = append(declarations, fmt.Sprintf("a schema-wide NestedWrites(schema, golem.%s)", level.ConstantName()))
		}
	}
	switch len(declarations) {
	case 0:
		return fmt.Sprintf("nested=%s", level)
	case 1:
		return declarations[0]
	}
	return strings.Join(declarations[:len(declarations)-1], ", ") + " or " + declarations[len(declarations)-1]
}
