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
		"zz_golem_graphql_exec.gen.go":         "080fb7923325ae4738baaab2bfc0c38a2e746dc8d7bd89e13b082a4e0843f9ba",
		"zz_golem_graphql_exec_builtin.gen.go": "32c26f4d468137478e408aad9de7f703d2879215e1bb80f17182ca37f94de683",
		"zz_golem_graphql_exec_shared.gen.go":  "45cf128fc7eff8cb0675f9cada168d7b6867b3ae3fba1cf800242a94359eb7bc",
		ModelsFilename:                         "f35565c34325ea8c867c3cf129319f9880cee8aa0f42598f1ad52ad116bdb403",
		ResolversFilename:                      "2fa43fca13f135e813678ea21146e8c5b33d926fe79be13dc1fc0190e473f880",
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
