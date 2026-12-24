package gotoolchain

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExplainFindsNothingInAWorkingEnvironment(t *testing.T) {
	if problems := Explain(context.Background()); len(problems) != 0 {
		t.Fatalf("working environment problems = %#v", problems)
	}
}

func TestExplainNamesAnUnwritableBuildCache(t *testing.T) {
	cache := readOnlyDirectory(t)
	t.Setenv("GOCACHE", cache)
	problems := Explain(context.Background())
	if len(problems) != 1 || problems[0].Setting != "GOCACHE" || !strings.Contains(problems[0].Error(), cache) || problems[0].Remedy == "" {
		t.Fatalf("problems = %#v, want one GOCACHE problem naming %s", problems, cache)
	}
}

func TestExplainNamesTheCachesAnUnsetHomeLeavesWithoutALocation(t *testing.T) {
	for _, name := range []string{"HOME", "GOCACHE", "XDG_CACHE_HOME", "GOPATH", "GOMODCACHE"} {
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	problems := Explain(context.Background())
	if len(problems) != 2 || problems[0].Setting != "GOCACHE" || problems[1].Setting != "GOMODCACHE" {
		t.Fatalf("problems = %#v, want GOCACHE and GOMODCACHE", problems)
	}
}

func TestExplainNamesAnUnwritableWorkDirectory(t *testing.T) {
	work := readOnlyDirectory(t)
	t.Setenv("GOTMPDIR", work)
	problems := Explain(context.Background())
	if len(problems) != 1 || problems[0].Setting != "GOTMPDIR" || !strings.Contains(problems[0].Error(), work) {
		t.Fatalf("problems = %#v, want one work-directory problem naming %s", problems, work)
	}
}

func readOnlyDirectory(t *testing.T) string {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("a read-only directory cannot be enforced for root")
	}
	directory := filepath.Join(t.TempDir(), "read-only")
	if err := os.Mkdir(directory, 0o555); err != nil {
		t.Fatal(err)
	}
	return directory
}
