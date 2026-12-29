package pipeline

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/tooling/codegen/manifest"
	graphqlcodegen "github.com/eleven-am/golem/go/internal/tooling/graphql/codegen"
)

func TestMCPKernelPipelineRequiresPrivateOperationDocumentation(t *testing.T) {
	const source = `package app

import (
	"context"

	"github.com/eleven-am/golem/go/golem"
)

type PrivateExportArgs struct {
	Format string
}

func ExportNotes(context.Context, *Caller[Principal], PrivateExportArgs) ([]byte, error) {
	return nil, nil
}

func DefineOperations(operations *golem.Operations) {
	golem.Mutation(operations, "exportNotes", ExportNotes, golem.MCP("", "Export notes as a downloadable document."))
}
`
	fixture := newKernelModeFixture(t)
	fixture.setMode(t, true)
	writePipelineAcceptanceFile(t, fixture.root, "app/private_export.go", source)
	cache := &graphqlcodegen.ExecutableCache{}
	request := fixture.request(cache)
	ctx := context.Background()
	analysis, err := Analyze(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	var findings *DiagnosticsError
	if err := analysis.CheckDocumentation(); !errors.As(err, &findings) || len(findings.Diagnostics) != 2 {
		t.Fatalf("documentation check = %v, want private argument and resolver diagnostics", err)
	}
	for index, expected := range []string{"MCP.exportNotes(format)", "MCP.exportNotes needs"} {
		finding := findings.Diagnostics[index]
		if finding.Code != "P5_SCHEMA_DESCRIPTION" || !strings.Contains(finding.Message, expected) || !strings.HasSuffix(finding.Primary.RelativeFile, "private_export.go") {
			t.Fatalf("unexpected documentation finding: %#v", finding)
		}
	}

	documented := strings.Replace(source, "\tFormat string", "\t// Format selects the output representation.\n\tFormat string", 1)
	documented = strings.Replace(documented, "func ExportNotes(", "// ExportNotes renders the caller's notes as a downloadable document.\nfunc ExportNotes(", 1)
	writePipelineAcceptanceFile(t, fixture.root, "app/private_export.go", documented)
	analysis, err = Analyze(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	if err := analysis.CheckDocumentation(); err != nil {
		t.Fatal(err)
	}
	if analysis.graphqlSchema != nil || len(analysis.compiled.MCPCustom) != 1 {
		t.Fatalf("kernel analysis public schema = %v, private operation count = %d", analysis.graphqlSchema != nil, len(analysis.compiled.MCPCustom))
	}
	private := analysis.mcpExposure
	if private == nil || !strings.Contains(private.schema.SDL, "exportNotes(") ||
		len(private.compilation.Contract.CustomOperations) != 1 {
		t.Fatalf("private mutation is missing from the internal execution schema: %#v", private)
	}
	built, err := analysis.Build(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, artifact := range built.Prospective.Artifacts {
		switch artifact.Kind {
		case manifest.ArtifactGraphQLGo, manifest.ArtifactGraphQLSDL, manifest.ArtifactClientTS:
			t.Fatalf("kernel mode published a GraphQL artifact %s", artifact.Path)
		}
	}
	if got := cache.Generations(); got != 0 {
		t.Fatalf("kernel mode ran gqlgen %d times", got)
	}
}
