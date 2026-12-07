package integration

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"golang.org/x/mod/modfile"
)

func TestCompilerIRIsPrivate(t *testing.T) {
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("integration source is unavailable")
	}
	root := filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(source))))
	owner := os.Getenv("GOLEM_TOOLING_OWNER")
	if owner == "" {
		owner = filepath.Join(root, "go", "internal", "tooling")
	}
	encoded, err := os.ReadFile(filepath.Join(owner, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	modulePath := modfile.ModulePath(encoded)
	if modulePath == "" {
		t.Fatal("compiler module identity is absent")
	}
	stage := t.TempDir()
	program := filepath.Join(stage, "main.go")
	text := fmt.Sprintf("package main\nimport (\"context\"; schema %q)\nfunc main(){result:=schema.Extract(context.Background(),schema.Config{});_ = result.Raw}\n", modulePath+"/compiler/schema")
	if err := os.WriteFile(program, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	command := exec.CommandContext(ctx, "go", "build", "-o", filepath.Join(stage, "probe"), program)
	command.Dir = root
	command.WaitDelay = 5 * time.Second
	output, buildErr := command.CombinedOutput()
	if buildErr == nil {
		t.Fatalf("an external application can obtain compiler IR from %s", modulePath)
	}
	if !strings.Contains(string(output), "use of internal package") {
		t.Fatalf("compiler privacy was not enforced by the internal boundary: %v\n%s", buildErr, output)
	}
}
