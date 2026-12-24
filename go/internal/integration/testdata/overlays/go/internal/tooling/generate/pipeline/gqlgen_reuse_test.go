package pipeline

import (
	"context"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/tooling/gotoolchain/gotoolchaintest"
	graphqlcodegen "github.com/eleven-am/golem/go/internal/tooling/graphql/codegen"
)

var gqlgenWorkspace = regexp.MustCompile(`/golemgqlgentmp[0-9]+ :: `)

func TestBuildRunsPinnedGQLGenOncePerBuildAndOncePerSharedCache(t *testing.T) {
	log, recording := gotoolchaintest.Record(t)
	if !recording {
		return
	}

	alone, err := Build(context.Background(), multipackageRequest(t))
	if err != nil {
		t.Fatal(err)
	}
	if runs := gqlgenRuns(t, log); runs != 1 {
		t.Fatalf("one Build ran gqlgen %d times, want 1", runs)
	}

	cache := &graphqlcodegen.ExecutableCache{}
	shared := multipackageRequest(t)
	shared.GraphQLExecutables = cache
	first, err := Build(context.Background(), shared)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Build(context.Background(), shared)
	if err != nil {
		t.Fatal(err)
	}
	if runs := gqlgenRuns(t, log); runs != 1 {
		t.Fatalf("two Builds sharing a cache ran gqlgen %d times, want 1", runs)
	}
	if got := cache.Generations(); got != 1 {
		t.Fatalf("shared cache generations = %d, want 1", got)
	}
	assertManifestResultsEqual(t, alone.Prospective, first.Prospective)
	assertManifestResultsEqual(t, alone.Prospective, second.Prospective)
}

func gqlgenRuns(t *testing.T, log string) int {
	t.Helper()
	return goInvocations(t, log).gqlgenRuns
}

type goInvocationCounts struct {
	gqlgenRuns          int
	schemaLoads         int
	prospectiveCompiles int
}

var (
	schemaLoad         = regexp.MustCompile(` :: list -e -json \S+$`)
	prospectivePackage = regexp.MustCompile(`(?:^| )github\.com/eleven-am/golem/go/internal/tooling/generate/pipeline/testdata/multipkg/app(?: |$)`)
)

func goInvocations(t *testing.T, log string) goInvocationCounts {
	t.Helper()
	content, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(log, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	workspaces := map[string]bool{}
	counts := goInvocationCounts{}
	for _, line := range strings.Split(string(content), "\n") {
		if location := gqlgenWorkspace.FindStringIndex(line); location != nil {
			workspaces[line[:location[1]]] = true
		}
		if schemaLoad.MatchString(line) {
			counts.schemaLoads++
		}
		if strings.Contains(line, " :: list ") && strings.Contains(line, " -compiled=true ") && prospectivePackage.MatchString(line) {
			counts.prospectiveCompiles++
		}
	}
	counts.gqlgenRuns = len(workspaces)
	return counts
}
