package integration

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestApplicationProviderIsolation(t *testing.T) {
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("integration source location is unavailable")
	}
	root := filepath.Dir(filepath.Dir(filepath.Dir(source)))
	if supplied := os.Getenv("GOLEM_PROVIDER_SOURCE"); supplied != "" {
		root = supplied
	}
	for _, scenario := range []struct {
		name      string
		packages  []string
		forbidden []string
	}{
		{"core", []string{"./runtime"}, []string{"github.com/jackc/pgx/", "github.com/ncruces/go-sqlite3", "modernc.org/sqlite"}},
		{"sqlite", []string{"./runtime", "github.com/eleven-am/golem/go/provider/sqlite"}, []string{"github.com/jackc/pgx/", "modernc.org/sqlite"}},
		{"postgresql", []string{"./runtime", "github.com/eleven-am/golem/go/provider/postgresql"}, []string{"github.com/ncruces/go-sqlite3", "modernc.org/sqlite", "github.com/eleven-am/golem/go/provider/sqlite"}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			arguments := append([]string{"list", "-deps", "-f", "{{.ImportPath}}"}, scenario.packages...)
			command := exec.CommandContext(ctx, "go", arguments...)
			command.Dir = root
			command.Env = os.Environ()
			command.WaitDelay = 5 * time.Second
			output, err := command.CombinedOutput()
			if err != nil {
				t.Fatalf("resolve application dependencies: %v\n%s", err, output)
			}
			for _, dependency := range strings.Fields(string(output)) {
				for _, prefix := range scenario.forbidden {
					if strings.HasPrefix(dependency, prefix) {
						t.Errorf("application imports excluded provider dependency %s", dependency)
					}
				}
			}
		})
	}
}
