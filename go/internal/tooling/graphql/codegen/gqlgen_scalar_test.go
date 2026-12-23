package codegen

import (
	"bytes"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
)

func TestCustomScalarExecutableGeneration(t *testing.T) {
	module, err := filepath.Abs("../../../..")
	if err != nil {
		t.Fatal(err)
	}
	request := Request{
		PackageName: "scalarfixture", AppImportPath: "example.test/scalarfixture", ModuleDir: module,
		SDL:                 "scalar JSON\ninput Payload { value: JSON, values: [JSON!] }\ntype Query { echo(input: Payload!): JSON! }\n",
		ContractFingerprint: "scalar-contract", Actor: ir.GoNamedTypeIR{PackagePath: "example.test/scalarfixture", Name: "Actor"},
		GenerationDigest: "scalar-generation", GeneratorVersion: "scalar-generator", TemplateABIVersion: "scalar-template",
	}
	first, err := Emit(request)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Emit(request)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(fileNames(first.Files), " "), strings.Join(unownedExecutableFiles, " "); got != want || len(second.Files) != len(first.Files) {
		t.Fatalf("generated gqlgen files = %s (second run %d files), want %s", got, len(second.Files), want)
	}
	for index, file := range first.Files {
		if _, err := parser.ParseFile(token.NewFileSet(), file.Filename, file.Source, parser.AllErrors); err != nil {
			t.Fatalf("parse %s: %v", file.Filename, err)
		}
		if file.Filename != second.Files[index].Filename || !bytes.Equal(file.Source, second.Files[index].Source) {
			t.Fatalf("custom scalar artifact %s is not deterministic", file.Filename)
		}
	}
}
