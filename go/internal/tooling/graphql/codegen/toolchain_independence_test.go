package codegen

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
)

const customScalarListSDL = "scalar JSON\ninput Filter { values: [JSON!], nested: [[JSON!]!] }\ntype Item { tags: [JSON!]! one: JSON }\ntype Query { echo(values: [JSON!], one: JSON, filter: Filter): [JSON!]! items: [Item!]! }\n"

func customScalarListRequest(moduleDir string) Request {
	return Request{
		PackageName: "scalarlist", AppImportPath: "example.test/scalarlist", ModuleDir: moduleDir, SDL: customScalarListSDL,
		ContractFingerprint: "scalar-list-contract", Actor: ir.GoNamedTypeIR{PackagePath: "example.test/scalarlist", Name: "Actor"},
		GenerationDigest: "scalar-list-generation", GeneratorVersion: "scalar-list-generator", TemplateABIVersion: "scalar-list-template",
	}
}

func frameworkModule(t *testing.T) string {
	t.Helper()
	framework, err := filepath.Abs("../../../..")
	if err != nil {
		t.Fatal(err)
	}
	return framework
}

func TestCustomScalarListExecutableBytesAreTheSameUnderEverySupportedGoRelease(t *testing.T) {
	want := map[string]string{
		"zz_golem_graphql_exec.gen.go":         "fd0cb7b3dfe632e8616ef87f3d3e866436b8aaaf6ae43eae93654a978eb03fc5",
		"zz_golem_graphql_exec_builtin.gen.go": "d6e731592df6af13216596c873b8aa87cae96bbeba2bbd6643dd2ddc49130e1c",
		"zz_golem_graphql_exec_shared.gen.go":  "1729fb254e8025777db071215120eb4dd11950f2c08039b4454b4eb143cadb55",
		ModelsFilename:                         "8aa98170330befbd792d02b648c2885e9d22441fcf8f3513c3e2931c3686ae5c",
		ResolversFilename:                      "3877b4958c68ea25c6269e77c172584be02a9fcfb6add28dca37a47c53737861",
	}
	result, err := Emit(customScalarListRequest(frameworkModule(t)))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Files) != len(want) {
		t.Fatalf("generated files = %s, want %d files", strings.Join(fileNames(result.Files), " "), len(want))
	}
	for _, file := range result.Files {
		digest := sha256.Sum256(file.Source)
		if got := hex.EncodeToString(digest[:]); got != want[file.Filename] {
			t.Errorf("%s digest = %s, want %s", file.Filename, got, want[file.Filename])
		}
		if strings.Contains(string(file.Source), "interface{}") {
			t.Errorf("%s spells an empty interface as interface{}", file.Filename)
		}
	}
}
