package clientmanifest

import (
	"bytes"
	"strings"

	"github.com/vektah/gqlparser/v2/ast"
)

// annotateTypeScript preserves the JSON encoder's layout and key ordering.
// It adds comments only at the two map-entry positions in that layout.
func annotateTypeScript(encoded []byte, schema *ast.Schema) []byte {
	descriptions := map[string]map[string]string{
		`  "models": {`: {},
		`  "roots": {`:  {},
	}
	for name, definition := range schema.Types {
		if definition.Description != "" {
			descriptions[`  "models": {`][name] = definition.Description
		}
	}
	for _, field := range rootFields(schema) {
		roots := descriptions[`  "roots": {`]
		if _, exists := roots[field.Name]; !exists {
			roots[field.Name] = field.Description
		}
	}

	var out bytes.Buffer
	var section map[string]string
	for _, line := range bytes.SplitAfter(encoded, []byte("\n")) {
		switch {
		case bytes.HasPrefix(line, []byte(`    "`)):
			// These keys come from GraphQL names, which have no JSON escapes.
			name, _, _ := strings.Cut(string(line[len(`    "`):]), `"`)
			appendJSDoc(&out, section[name])
		case len(line) > 2 && line[0] == ' ' && line[1] == ' ' && line[2] != ' ':
			section = descriptions[strings.TrimSuffix(string(line), "\n")]
		}
		out.Write(line)
	}
	return out.Bytes()
}

func appendJSDoc(out *bytes.Buffer, text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	text = strings.NewReplacer("\r\n", "\n", "\r", "\n", "*/", "*\\/").Replace(text)
	out.WriteString("    /**\n")
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimRight(line, " \t")
		out.WriteString("     *")
		if line != "" {
			out.WriteByte(' ')
			out.WriteString(line)
		}
		out.WriteByte('\n')
	}
	out.WriteString("     */\n")
}
