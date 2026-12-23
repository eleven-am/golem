package codegen

import (
	"bytes"
	"strings"
	"testing"
)

func TestEmitFilesEachTypesExecutableCodeUnderItsOwner(t *testing.T) {
	request := socialEmitRequest(t)
	result, err := Emit(request)
	if err != nil {
		t.Fatal(err)
	}
	sources := map[string][]byte{}
	for _, file := range result.Files {
		sources[file.Filename] = file.Source
	}

	for _, want := range []string{ExecutableFilename, "zz_golem_graphql_exec_post.gen.go", "zz_golem_graphql_exec_operations.gen.go", "zz_golem_graphql_exec_shared.gen.go", "zz_golem_graphql_exec_builtin.gen.go", ModelsFilename, ResolversFilename} {
		if sources[want] == nil {
			t.Fatalf("generated files %v lack %s", fileNames(result.Files), want)
		}
	}
	located := map[string]string{
		"func (ec *executionContext) _Post(":                      "zz_golem_graphql_exec_post.gen.go",
		"func (ec *executionContext) _Query(":                     "zz_golem_graphql_exec_operations.gen.go",
		"func (ec *executionContext) ___Schema(":                  "zz_golem_graphql_exec_builtin.gen.go",
		"func (ec *executionContext) unmarshalInputStringFilter(": "zz_golem_graphql_exec_shared.gen.go",
		"func NewExecutableSchema(":                               ExecutableFilename,
	}
	for declaration, filename := range located {
		for name, source := range sources {
			if bytes.Contains(source, []byte(declaration)) != (name == filename) {
				t.Fatalf("%q in %s: want it only in %s", declaration, name, filename)
			}
		}
	}
}

func TestEmitKeepsTheEmbeddedSchemaWhole(t *testing.T) {
	request := socialEmitRequest(t)
	result, err := Emit(request)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range result.Files {
		embedded := strings.Count(string(file.Source), "var sources = []*ast.Source{")
		if (embedded == 1) != (file.Filename == ExecutableFilename) {
			t.Fatalf("%s embeds %d schema source lists; only %s may embed the one schema", file.Filename, embedded, ExecutableFilename)
		}
	}
}

func TestOwnerFileStemIsLowerSnakeCase(t *testing.T) {
	for owner, want := range map[string]string{"Post": "post", "PostTag": "post_tag", "VersionedNote": "versioned_note", "HTTPServer": "http_server", "Note2Tag": "note2_tag", "operations": "operations"} {
		if got := ownerFileStem(owner); got != want {
			t.Fatalf("ownerFileStem(%q) = %q, want %q", owner, got, want)
		}
	}
}

var unownedExecutableFiles = []string{ExecutableFilename, "zz_golem_graphql_exec_builtin.gen.go", "zz_golem_graphql_exec_shared.gen.go", ModelsFilename, ResolversFilename}

func fileNames(files []GeneratedFile) []string {
	names := make([]string, 0, len(files))
	for _, file := range files {
		names = append(names, file.Filename)
	}
	return names
}
