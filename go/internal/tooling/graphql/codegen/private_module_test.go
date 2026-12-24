package codegen

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/tooling/gotoolchain"
	"golang.org/x/mod/modfile"
)

func TestPrivateModuleRequiresEverySelectedModuleWithItsReplacement(t *testing.T) {
	source, err := privateGQLGenModuleSource([]selectedModule{
		{Path: "example.test/dependency", Version: "v1.4.0"},
		{Path: "example.test/forked", Version: "v1.0.0", Replace: &selectedModule{Path: "example.test/fork", Version: "v1.1.0", Dir: "/modcache/example.test/fork@v1.1.0"}},
		{Path: "example.test/local", Version: "v0.3.0", Replace: &selectedModule{Path: "../local", Dir: "/work/local"}},
		{Path: "example.test/main", Dir: "/work/main"},
	})
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := modfile.Parse("go.mod", source, nil)
	if err != nil {
		t.Fatalf("private module does not parse: %v\n%s", err, source)
	}
	var requirements, replacements []string
	for _, requirement := range parsed.Require {
		requirements = append(requirements, requirement.Mod.Path+" "+requirement.Mod.Version)
	}
	for _, replacement := range parsed.Replace {
		replacements = append(replacements, strings.TrimSpace(replacement.Old.Path+" => "+replacement.New.Path+" "+replacement.New.Version))
	}
	wantRequirements := "example.test/dependency v1.4.0, example.test/forked v1.0.0, example.test/local v0.3.0, example.test/main v0.0.0"
	if got := strings.Join(requirements, ", "); got != wantRequirements {
		t.Errorf("requirements = %s\nwant %s", got, wantRequirements)
	}
	wantReplacements := "example.test/forked => example.test/fork v1.1.0, example.test/local => /work/local, example.test/main => /work/main"
	if got := strings.Join(replacements, ", "); got != wantReplacements {
		t.Errorf("replacements = %s\nwant %s", got, wantReplacements)
	}
}

func TestPrivateModuleFollowsTheConsumerWorkspaceAndLoadsOffline(t *testing.T) {
	framework, err := filepath.Abs(filepath.Join("../../../.."))
	if err != nil {
		t.Fatal(err)
	}
	consumer := t.TempDir()
	if err := os.WriteFile(filepath.Join(consumer, "go.mod"), []byte("module example.test/consumer\n\ngo 1.26.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	workspace := filepath.Join(t.TempDir(), "go.work")
	work := "go 1.26.0\n\nuse (\n\t" + filepath.ToSlash(framework) + "\n\t" + filepath.ToSlash(consumer) + "\n)\n"
	if err := os.WriteFile(workspace, []byte(work), 0o600); err != nil {
		t.Fatal(err)
	}
	request := Request{GolemImportPath: DefaultGolemImportPath, GraphQLImportPath: DefaultGraphQLImportPath, Env: []string{"GOWORK=" + workspace}}
	module, err := resolvePrivateGQLGenModule(request, consumer)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := modfile.Parse("go.mod", module.source, nil)
	if err != nil {
		t.Fatalf("private module does not parse: %v\n%s", err, module.source)
	}
	replaced := ""
	for _, replacement := range parsed.Replace {
		if replacement.Old.Path == "github.com/eleven-am/golem/go" {
			replaced = replacement.New.Path
		}
	}
	if replaced != filepath.ToSlash(framework) {
		t.Errorf("framework replacement = %q, want the workspace module %q\n%s", replaced, framework, module.source)
	}
	if len(module.directories) != 1 || module.directories[0] != framework {
		t.Errorf("local source directories = %q, want only %q", module.directories, framework)
	}
	moduleCache := moduleCacheWithoutChecksumLookups(t, module, bindPackages(request))
	private := t.TempDir()
	if err := module.write(private); err != nil {
		t.Fatal(err)
	}
	offline := []string{
		"GOMODCACHE=" + moduleCache, "GOPROXY=off", "GOSUMDB=sum.golang.org", "GONOSUMDB=", "GONOSUMCHECK=", "GOPRIVATE=", "GOFLAGS=",
		"HTTPS_PROXY=http://127.0.0.1:9", "HTTP_PROXY=http://127.0.0.1:9",
	}
	if err := verifyPrivateModuleLoads(private, privateModuleEnvironmentFor(t, offline), bindPackages(request)); err != nil {
		t.Fatalf("the private module of a workspace consumer does not load offline: %v", err)
	}
	unchanged, err := os.ReadFile(filepath.Join(consumer, "go.mod"))
	if err != nil || string(unchanged) != "module example.test/consumer\n\ngo 1.26.0\n" {
		t.Errorf("resolution rewrote the consumer module file: %q, %v", unchanged, err)
	}
}

func moduleCacheWithoutChecksumLookups(t *testing.T, module privateModule, packages []string) string {
	t.Helper()
	hostDownloads := filepath.Join(goEnvironmentValue(t, "GOMODCACHE"), "cache", "download")
	moduleCache := t.TempDir()
	fill := t.TempDir()
	if err := os.WriteFile(filepath.Join(fill, "go.mod"), module.source, 0o600); err != nil {
		t.Fatal(err)
	}
	download, err := gotoolchain.Command(context.Background(), []string{
		"GOWORK=off", "GOFLAGS=-mod=mod -modcacherw", "GOSUMDB=off", "GOMODCACHE=" + moduleCache,
		"GOPROXY=file://" + filepath.ToSlash(hostDownloads),
	}, append([]string{"list", "-deps"}, packages...)...)
	if err != nil {
		t.Fatal(err)
	}
	download.Dir = fill
	if output, err := download.CombinedOutput(); err != nil {
		t.Fatalf("fill a module cache for the private module: %v\n%s", err, output)
	}
	return moduleCache
}
