package main

import (
	"os"
	"path/filepath"
	"testing"
)

// commandModuleRoot is the golem Go module directory, resolved once at
// package initialisation so it is unaffected by later working-directory changes.
var commandModuleRoot = resolveCommandModuleRoot()

func resolveCommandModuleRoot() string {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		panic(err)
	}
	return root
}

// commandTestdata returns the path of a file under this package's testdata
// directory, independent of the process working directory.
func commandTestdata(elements ...string) string {
	return filepath.Join(append([]string{commandModuleRoot, "cmd", "golem", "testdata"}, elements...)...)
}

func TestCommandModuleRootSurvivesWorkingDirectoryChange(t *testing.T) {
	expected := commandModuleRoot
	t.Chdir(t.TempDir())
	if actual := commandModuleRoot; actual != expected {
		t.Fatalf("module root = %q after working directory change, want %q", actual, expected)
	}
	if _, err := os.Stat(commandTestdata("customscalar", "schema.go")); err != nil {
		t.Fatal(err)
	}
}
