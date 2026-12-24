package codegen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	gqlast "github.com/vektah/gqlparser/v2/ast"
)

func TestEmitReportsTheGoCommandsReasonWhenTheBindPackagesCannotBeResolved(t *testing.T) {
	t.Setenv("GOMODCACHE", t.TempDir())
	t.Setenv("GOPROXY", "off")
	_, err := Emit(customScalarListRequest(frameworkModule(t)))
	if err == nil {
		t.Fatal("generation succeeded without the modules that provide the bind packages")
	}
	if !strings.Contains(err.Error(), "module lookup disabled by GOPROXY=off") || strings.Contains(err.Error(), "unable to find type") {
		t.Fatalf("error does not carry the go command's reason: %v", err)
	}
}

func TestExecutableGenerationReportsWhyThePrivateModuleCannotLoad(t *testing.T) {
	source, err := privateGQLGenModuleSource([]selectedModule{
		{Path: "github.com/99designs/gqlgen", Version: GQLGenVersion},
		{Path: "github.com/eleven-am/golem/go", Dir: frameworkModule(t)},
	})
	if err != nil {
		t.Fatal(err)
	}
	request := customScalarListRequest(t.TempDir())
	request.GraphQLImportPath = DefaultGraphQLImportPath
	gqlgenConfig := NewConfig()
	gqlgenConfig.Sources = []*gqlast.Source{{Name: SDLFilename, Input: request.SDL}}
	if err := gqlgenConfig.LoadSchema(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOMODCACHE", t.TempDir())
	t.Setenv("GOPROXY", "off")
	_, err = generateUnstampedExecutable(request, gqlgenConfig.Schema, request.ModuleDir, privateModule{source: source})
	if err == nil {
		t.Fatal("generation succeeded in a private module that cannot load gqlgen")
	}
	if !strings.Contains(err.Error(), "module lookup disabled by GOPROXY=off") || strings.Contains(err.Error(), "unable to find type") {
		t.Fatalf("error does not carry the go command's reason: %v", err)
	}
}

func privateModuleGenerationInputs(t *testing.T) (Request, *gqlast.Schema, privateModule) {
	t.Helper()
	request := customScalarListRequest(frameworkModule(t))
	request.GraphQLImportPath = DefaultGraphQLImportPath
	module, err := resolvePrivateGQLGenModule(request, request.ModuleDir)
	if err != nil {
		t.Fatal(err)
	}
	gqlgenConfig := NewConfig()
	gqlgenConfig.Sources = []*gqlast.Source{{Name: SDLFilename, Input: request.SDL}}
	if err := gqlgenConfig.LoadSchema(); err != nil {
		t.Fatal(err)
	}
	request.ModuleDir = t.TempDir()
	return request, gqlgenConfig.Schema, module
}

func TestExecutableGenerationLoadsThePrivateModuleWithTheRequestEnvironment(t *testing.T) {
	request, schema, module := privateModuleGenerationInputs(t)
	request.Env = []string{"GOMODCACHE=" + t.TempDir(), "GOPROXY=off"}
	_, err := generateUnstampedExecutable(request, schema, request.ModuleDir, module)
	if err == nil || !strings.Contains(err.Error(), "module lookup disabled by GOPROXY=off") {
		t.Fatalf("generation error = %v; want the go command's reason under the request's empty module cache", err)
	}
}

func TestExecutableGenerationKeepsTheRequestGoFlags(t *testing.T) {
	request, schema, module := privateModuleGenerationInputs(t)
	overlay := filepath.Join(t.TempDir(), "missing-overlay.json")
	request.Env = []string{"GOFLAGS=-mod=readonly -overlay=" + overlay}
	_, err := generateUnstampedExecutable(request, schema, request.ModuleDir, module)
	if err == nil || !strings.Contains(err.Error(), overlay) {
		t.Fatalf("generation error = %v; want the go command to read the request's overlay %s", err, overlay)
	}
}

func TestExecutableGenerationOwnsTheModuleFlagsOfThePrivateModule(t *testing.T) {
	request, schema, module := privateModuleGenerationInputs(t)
	request.Env = []string{"GOFLAGS=-mod=readonly -modfile=" + filepath.Join(t.TempDir(), "elsewhere.mod")}
	files, err := generateUnstampedExecutable(request, schema, request.ModuleDir, module)
	if err != nil {
		t.Fatalf("generation with module flags in the request's GOFLAGS: %v", err)
	}
	if len(files) == 0 {
		t.Fatal("generation produced no files")
	}
}

func TestExecutableGenerationKeepsTheProcessGoFlags(t *testing.T) {
	request, schema, module := privateModuleGenerationInputs(t)
	overlay := filepath.Join(t.TempDir(), "missing-overlay.json")
	t.Setenv("GOFLAGS", "-p=1 -mod=mod -overlay="+overlay)
	_, err := generateUnstampedExecutable(request, schema, request.ModuleDir, module)
	if err == nil || !strings.Contains(err.Error(), overlay) {
		t.Fatalf("generation error = %v; want the go command to read the process's overlay %s", err, overlay)
	}
}

func TestExecutableGenerationKeepsTheGoFlagsOfTheGoEnvironmentFile(t *testing.T) {
	request, schema, module := privateModuleGenerationInputs(t)
	overlay := filepath.Join(t.TempDir(), "missing-overlay.json")
	environmentFile := filepath.Join(t.TempDir(), "go.env")
	if err := os.WriteFile(environmentFile, []byte("GOFLAGS=-overlay="+overlay+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOENV", environmentFile)
	t.Setenv("GOFLAGS", "")
	if err := os.Unsetenv("GOFLAGS"); err != nil {
		t.Fatal(err)
	}
	_, err := generateUnstampedExecutable(request, schema, request.ModuleDir, module)
	if err == nil || !strings.Contains(err.Error(), overlay) {
		t.Fatalf("generation error = %v; want the go command to read the overlay saved in the go environment file %s", err, overlay)
	}
}

func privateModuleEnvironmentFor(t *testing.T, requestEnvironment []string) []string {
	t.Helper()
	environment, err := privateModuleEnvironment(requestEnvironment)
	if err != nil {
		t.Fatal(err)
	}
	return environment
}
