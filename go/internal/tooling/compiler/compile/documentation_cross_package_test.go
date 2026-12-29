package compile

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
)

func TestGraphQLDescriptionsFromCrossPackageMethodAndGroupedDeclarations(t *testing.T) {
	dir := writeSurfaceRetryFixture(t, "")
	root := filepath.Join(dir, "schema.go")
	source, err := os.ReadFile(root)
	if err != nil {
		t.Fatal(err)
	}
	withRecords := strings.Replace(string(source), "\"context\"", "\"context\"\n\n\"example.com/surfaceretry/records\"", 1)
	withRecords = strings.Replace(withRecords, "golem.Model[Note](schema)",
		"golem.Model[Note](schema)\n\tgolem.Model[records.Record](schema)\n\tgolem.Model[records.Spare](schema)", 1)
	if err := os.WriteFile(root, []byte(withRecords), 0o600); err != nil {
		t.Fatal(err)
	}
	for path, content := range map[string]string{
		"arguments/args.go": `package arguments

// This describes the declaration group, not either argument.
type (
	Display struct {
		// Prefix and Suffix frame the display text.
		Prefix, Suffix string
	}
)
`,
		"records/schema.go": `package records

import (
	"context"

	"example.com/surfaceretry/arguments"
	"github.com/eleven-am/golem/go/golem"
)

// Record declarations for this package.
type (
	// Record is shown in the public directory.
	//
	// A second paragraph contains "quotes" and café.
	Record struct {
		_  struct{} ` + "`golem:\"model;table=directory_records\"`" + `
		ID int64    ` + "`db:\"id\" golem:\"pk\"`" + `
	}

	Spare struct {
		_  struct{} ` + "`golem:\"model;table=spares\"`" + `
		ID int64    ` + "`db:\"id\" golem:\"pk\"`" + `
	}
)

func (Record) DefineGraphQL(schema *golem.GraphQLModel[Record]) {
	golem.ComputedField(schema, "display", golem.GraphQLString().NonNull(), Record{}.Display, golem.Requires(Records.ID))
}

// Display formats the record for the directory.
//go:noinline
func (Record) Display(context.Context, golem.Row[Record], arguments.Display) (string, error) {
	return "", nil
}
`,
	} {
		file := filepath.Join(dir, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	compiled := Compile(context.Background(), Config{Dir: dir, Pattern: "."})
	if compiled.Compilation == nil || len(compiled.Diagnostics) != 0 {
		t.Fatalf("compile diagnostics: %#v", compiled.Diagnostics)
	}
	found := make(map[[3]string]ir.Description)
	for _, description := range GraphQLDescriptions(compiled, *compiled.Compilation) {
		found[[3]string{description.Type, description.Field, description.Argument}] = description
	}
	for path, want := range map[[3]string]struct{ name, prose, file string }{
		{"Record", "", ""}: {
			"Record", "Record is shown in the public directory.\n\nA second paragraph contains \"quotes\" and café.", "records/schema.go",
		},
		{"Spare", "", ""}: {
			"Spare", "", "records/schema.go",
		},
		{"Record", "display", ""}: {
			"Display", "Display formats the record for the directory.", "records/schema.go",
		},
		{"Record", "display", "prefix"}: {
			"Prefix", "Prefix and Suffix frame the display text.", "arguments/args.go",
		},
		{"Record", "display", "suffix"}: {
			"Suffix", "Prefix and Suffix frame the display text.", "arguments/args.go",
		},
	} {
		got, ok := found[path]
		if !ok || got.GoName != want.name || got.Text != want.prose ||
			got.Span.ModulePath != "example.com/surfaceretry" || got.Span.RelativeFile != want.file || got.Span.StartLine == 0 {
			t.Errorf("description %q = %+v (present %t), want name %q, prose %q and span in %q", path, got, ok, want.name, want.prose, want.file)
		}
	}
}
