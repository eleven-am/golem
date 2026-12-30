package codegen

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/graphql/adaptersurface"
	"github.com/eleven-am/golem/go/internal/tooling/mcp/catalog"
)

// MCPFilename is the generated SDK-independent application capability.
const MCPFilename = "zz_golem_mcp.gen.go"

// MCPExecutionView describes one schema over the normal application caller.
type MCPExecutionView struct {
	SDL            string
	Compilation    ir.CompilationIR
	MutationModels []MutationModel
}

// MCPRequest wires fixed catalog documents to shared GraphQL execution.
type MCPRequest struct {
	PackageName     string
	AppImportPath   string
	GolemImportPath string
	Actor           ir.GoNamedTypeIR
	Catalog         catalog.DocumentCatalogArtifact
	Public          *MCPExecutionView
	Private         *MCPExecutionView
	PublicGraphQL   bool
}

// EmitMCP generates an in-process fixed-tool capability with no SDK imports.
func EmitMCP(request MCPRequest) ([]byte, error) {
	if request.GolemImportPath == "" {
		request.GolemImportPath = DefaultGolemImportPath
	}
	module := strings.TrimSuffix(request.GolemImportPath, "/golem")
	imports := map[string]string{
		"fmt": "fmt", module + "/graphql": "golemgraphql",
	}
	if request.Public != nil || request.Private != nil {
		imports["context"] = "context"
		imports[request.GolemImportPath] = "golem"
		imports[module+"/runtime"] = "golemruntime"
	}
	qualify := func(path, preferred string) string {
		if path == request.AppImportPath {
			return ""
		}
		if alias := imports[path]; alias != "" {
			return alias
		}
		alias := preferred
		for i := 2; slices.Contains(slices.Collect(maps.Values(imports)), alias); i++ {
			alias = preferred + strconv.Itoa(i)
		}
		imports[path] = alias
		return alias
	}

	var members bytes.Buffer
	if !request.PublicGraphQL && request.Private != nil {
		members.WriteString(adaptersurface.CallerCapabilityDeclaration)
	}
	actor := request.Actor.Name
	if request.Public != nil || request.Private != nil {
		if alias := qualify(request.Actor.PackagePath, "golemactor"); alias != "" {
			actor = alias + "." + actor
		}
	}
	for _, view := range []struct {
		name string
		data *MCPExecutionView
	}{
		{name: "Public", data: request.Public},
		{name: "Private", data: request.Private},
	} {
		if view.data != nil {
			if err := writeMCPExecutor(&members, view.name, *view.data, actor, qualify); err != nil {
				return nil, err
			}
		}
	}
	members.WriteString("// MCP prepares the generated tools for an in-process protocol adapter.\n")
	members.WriteString("func (app *App[P]) MCP(config golemgraphql.Config[P], writes ...golemgraphql.MCPWriteHooks[P, *CallerTx[P]]) (*golemgraphql.MCPRuntime[P], error) {\n")
	members.WriteString("\tif app == nil || app.runtime == nil { return nil, fmt.Errorf(\"MCP application is unavailable\") }\n")
	members.WriteString("\tif len(writes) > 1 { return nil, fmt.Errorf(\"MCP application accepts one write policy\") }\n")
	members.WriteString("\tvar boundary golemgraphql.MCPWriteBoundary[P]\n")
	members.WriteString("\tif len(writes) == 1 { var err error; boundary, err = golemgraphql.NewMCPWriteBoundary(writes[0], golemGeneratedMCPWriteTransaction[P]); if err != nil { return nil, err } }\n")
	members.WriteString("\tvar public, private *golemgraphql.Server[P]\n")
	if request.Public != nil {
		members.WriteString("\tif config.PrincipalFromContext == nil { config.PrincipalFromContext = func(context.Context) (P, bool) { var zero P; return zero, false } }\n")
	}
	if request.Public != nil || request.Private != nil {
		members.WriteString("\tvar err error\n")
	}
	if request.Public != nil {
		members.WriteString("\tpublic, err = app.golemGeneratedMCPPublicServer(config)\n\tif err != nil { return nil, err }\n")
	}
	if request.Private != nil {
		members.WriteString("\tprivate, err = app.golemGeneratedMCPPrivateServer(config)\n\tif err != nil { return nil, err }\n")
	}
	fmt.Fprintf(&members, "\treturn golemgraphql.NewMCPRuntime([]byte(%q), []golemgraphql.MCPFixedTool{\n", request.Catalog.Published)
	for _, tool := range request.Catalog.Executables {
		fmt.Fprintf(&members, "\t\t{Name: %q, Document: %q, OperationName: %q, Private: %t",
			tool.Name, tool.Source, tool.OperationName, tool.Private)
		if tool.FlatRoot != "" {
			fmt.Fprintf(&members, ", FlatRoot: %q", tool.FlatRoot)
		}
		if tool.ReadComplexity != 0 {
			fmt.Fprintf(&members, ", ReadComplexity: %d", tool.ReadComplexity)
		}
		if page := tool.Page; page != nil {
			fmt.Fprintf(&members, ", Page: &golemgraphql.MCPPage{Root: %q, Key: %q, Default: %d, Maximum: %d, Fields: []golemgraphql.MCPPageField{", page.Root, page.Key, page.Default, page.Maximum)
			for _, field := range page.Fields {
				fmt.Fprintf(&members, "{Output: %q, Input: %q},", field.Output, field.Input)
			}
			members.WriteString("}}")
		}
		members.WriteString("},\n")
	}
	members.WriteString("\t}, public, private, boundary)\n}\n")
	members.WriteString(`
func golemGeneratedMCPWriteTransaction[P any](ctx context.Context, caller golemgraphql.CallerExecution, run func(context.Context, *CallerTx[P], golemgraphql.CallerExecution) error) error {
	bound, ok := caller.(interface {
		golemMCPWriteTransaction(context.Context, func(context.Context, *CallerTx[P], golemgraphql.CallerExecution) error) error
	})
	if !ok {
		return fmt.Errorf("MCP transaction caller is unavailable")
	}
	return bound.golemMCPWriteTransaction(ctx, run)
}
`)

	var source bytes.Buffer
	fmt.Fprintf(&source, "// Code generated by golem. DO NOT EDIT.\n\npackage %s\n\nimport (\n", request.PackageName)
	for _, path := range slices.Sorted(maps.Keys(imports)) {
		fmt.Fprintf(&source, "\t%s %q\n", imports[path], path)
	}
	source.WriteString(")\n\n")
	source.Write(members.Bytes())
	return formatGeneratedSource(source.Bytes())
}

func writeMCPExecutor(body *bytes.Buffer, name string, view MCPExecutionView, actor string, qualify func(string, string) string) error {
	descriptors := make([]string, len(view.MutationModels))
	for i, model := range view.MutationModels {
		descriptor := "GolemGenerated" + model.GoName + "Descriptor"
		if alias := qualify(model.PackagePath, "golemmodels"); alias != "" {
			descriptor = alias + "." + descriptor
		}
		descriptors[i] = descriptor
	}
	computed, err := renderComputedBindings(&view.Compilation, qualify)
	if err != nil {
		return err
	}
	custom, err := renderCustomBindings(&view.Compilation, qualify)
	if err != nil {
		return err
	}
	prefix := "golemGeneratedMCP" + name
	var common bytes.Buffer
	writeGraphQLCaller(&common, &view.Compilation, actor, false)
	writeGraphQLCallerFactory(&common, actor, descriptors)
	body.WriteString(strings.ReplaceAll(common.String(), "golemGeneratedGraphQL", prefix))
	fmt.Fprintf(body, `
func (caller *%sCaller[P]) golemMCPWriteTransaction(ctx context.Context, run func(context.Context, *CallerTx[P], golemgraphql.CallerExecution) error) error {
	return golemruntime.WithCallerMutationTransaction(ctx, caller.public.runtime, func(ctx context.Context, tx *golemruntime.CallerTx[P, %s], scoped *golemruntime.Caller[P, %s]) error {
		execution, err := %sExecution(golemGeneratedCaller(scoped))
		if err != nil {
			return err
		}
		return run(ctx, golemGeneratedOperationTx(tx), execution)
	})
}
`, prefix, actor, actor, prefix)
	fmt.Fprintf(body, "func (app *App[P]) %sServer(config golemgraphql.Config[P]) (*golemgraphql.Server[P], error) {\n", prefix)
	body.WriteString("\tpublicBundle := GolemGeneratedSchemaBundle()\n")
	body.WriteString("\tconfig.ContractFingerprint = publicBundle.Contract().Fingerprint()\n")
	body.WriteString("\tconfig.Observer, config.Provider, config.EventLimits = app.observer, app.provider, app.runtime.EventLimits()\n")
	body.WriteString("\tconfig.ExecutableSchema, config.Introspection = nil, false\n")
	if name == "Private" {
		contract, err := ir.CanonicalContract(view.Compilation.Contract)
		if err != nil {
			return err
		}
		fingerprint, err := ir.ContractFingerprint(view.Compilation.Contract)
		if err != nil {
			return err
		}
		raw, err := hex.DecodeString(string(fingerprint))
		if err != nil || len(raw) != 32 {
			return fmt.Errorf("invalid private MCP contract fingerprint")
		}
		fmt.Fprintf(body, "\tprivateContract := []byte(%q)\n", contract)
		if len(computed)+len(custom) != 0 {
			fmt.Fprintf(body, "\tcontract := golem.GeneratedSchemaDocument(%d, %d, golem.SchemaDigest(%#v), privateContract)\n", ir.ContractFormatVersion, ir.CanonicalFormatVersion, [32]byte(raw))
			body.WriteString("\tbundle := golem.GeneratedSchemaBundle(publicBundle.GenerationDigest(), publicBundle.GeneratorVersion(), publicBundle.TemplateABIVersion(), publicBundle.Model(), contract)\n")
		}
		writeGraphQLBindingSetup(body, computed, custom)
		fmt.Fprintf(body, "\treturn golemgraphql.NewGeneratedMCPServer(%q, privateContract, config, golemgraphql.GeneratedExecutorConfig[P]{\n", view.SDL)
	} else {
		body.WriteString("\tbundle := publicBundle\n\tconfig.Bundle = bundle\n")
		writeGraphQLBindingSetup(body, computed, custom)
		body.WriteString("\texecutor, err := golemgraphql.NewGeneratedExecutor(golemgraphql.GeneratedExecutorConfig[P]{\n")
	}
	common.Reset()
	writeGraphQLExecutorConfig(&common, &view.Compilation, computed, custom)
	generated := strings.ReplaceAll(common.String(), "golemGeneratedGraphQL", prefix)
	if name == "Private" {
		generated = strings.Replace(generated, "Bundle: bundle", "Bundle: publicBundle", 1)
	}
	body.WriteString(generated)
	body.WriteString("\t})\n")
	if name != "Private" {
		fmt.Fprintf(body, "\tif err != nil { return nil, err }\n\treturn golemgraphql.NewServer(%q, config, executor)\n", view.SDL)
	}
	body.WriteString("}\n\n")
	return nil
}
