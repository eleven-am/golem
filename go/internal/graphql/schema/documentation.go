package schema

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"unicode"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/parser"
)

type descriptionPath struct{ typ, field, arg string }

// Describe renders available documentation and locates omissions in the
// reachable GraphQL schema. The caller decides how to present diagnostics.
func Describe(document Document, descriptions []ir.Description) (Document, []ir.Diagnostic, error) {
	sdl := []rune(document.SDL)
	parsed, err := parser.ParseSchema(&ast.Source{Name: "generated.graphql", Input: document.SDL})
	if err != nil {
		return Document{}, nil, err
	}
	metadata := make(map[descriptionPath]ir.Description, len(descriptions))
	for _, doc := range descriptions {
		metadata[descriptionPath{doc.Type, doc.Field, doc.Argument}] = doc
	}
	type insertion struct {
		offset int
		text   string
	}
	var additions []insertion
	var diagnostics []ir.Diagnostic
	reported := map[ir.SourceSpan]bool{}
	add := func(path descriptionPath, offset int, generated string) {
		doc, exists := metadata[path]
		if exists && doc.GoName != "" && !meaningfulDescription(doc) {
			if !reported[doc.Span] {
				name := path.typ
				if path.field != "" {
					name += "." + path.field
				}
				if path.arg != "" {
					name += "(" + path.arg + ")"
				}
				diagnostics = append(diagnostics, ir.NewError("P5_SCHEMA_DESCRIPTION", fmt.Sprintf("%s needs a Go doc comment describing %s", name, doc.GoName), doc.Span))
				reported[doc.Span] = true
			}
			return
		}
		if exists {
			generated = doc.Text
		}
		if generated != "" {
			quoted, _ := json.Marshal(generated)
			additions = append(additions, insertion{offset, string(quoted) + " "})
		}
	}
	for _, def := range parsed.Definitions {
		offset := def.Position.Start
		for offset > 0 && sdl[offset-1] != '\n' {
			offset--
		}
		add(descriptionPath{typ: def.Name}, offset, generatedTypeDescriptions[def.Name])
		for _, member := range def.EnumValues {
			add(descriptionPath{typ: def.Name, field: member.Name}, member.Position.Start, "")
		}
		for _, field := range def.Fields {
			add(descriptionPath{typ: def.Name, field: field.Name}, field.Position.Start, "")
			for _, arg := range field.Arguments {
				add(descriptionPath{def.Name, field.Name, arg.Name}, arg.Position.Start, generatedArgumentDescriptions[arg.Name])
			}
		}
	}
	sort.SliceStable(additions, func(i, j int) bool { return additions[i].offset < additions[j].offset })
	var rendered strings.Builder
	start := 0
	for _, entry := range additions {
		rendered.WriteString(string(sdl[start:entry.offset]))
		rendered.WriteString(entry.text)
		start = entry.offset
	}
	rendered.WriteString(string(sdl[start:]))
	document.SDL = rendered.String()
	ir.SortDiagnostics(diagnostics)
	return document, diagnostics, nil
}

func meaningfulDescription(doc ir.Description) bool {
	text := strings.TrimSpace(doc.Text)
	if strings.IndexFunc(text, unicode.IsLetter) < 0 || strings.EqualFold(strings.TrimRight(text, ".:!?"), doc.GoName) {
		return false
	}
	first := strings.Fields(text)[0]
	if strings.EqualFold(strings.TrimRight(first, ":."), doc.GoName) {
		text = strings.TrimSpace(strings.TrimLeft(text[len(first):], " -:"))
		if text == "" {
			return false
		}
		first = strings.Fields(text)[0]
	}
	switch strings.ToUpper(strings.TrimRight(first, ".:!?")) {
	case "TODO", "TBD", "FIXME":
		return false
	}
	return true
}

var generatedTypeDescriptions = map[string]string{
	"UUID":         "A universally unique identifier.",
	"Decimal":      "An exact decimal value represented as a string.",
	"BigInt":       "A signed integer represented as a string in results.",
	"DateTime":     "A timestamp with a date, time and time zone.",
	"BatchPayload": "The number of records affected by a batch mutation.",
}

var generatedArgumentDescriptions = map[string]string{
	"where":           "Restricts the records considered by the operation.",
	"orderBy":         "Specifies the ordering of matching records.",
	"take":            "Limits the number of items returned.",
	"skip":            "Skips this many matching records before returning results.",
	"after":           "Continues from the cursor returned by a previous page.",
	"cursor":          "Starts from the supplied unique record selector.",
	"distinct":        "Returns at most one row for each combination of these fields.",
	"expectedVersion": "Requires the record to have this version before updating it.",
}
