package main

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestReadOnlyCommandsWorkOnAReadOnlyCheckout(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("a read-only checkout cannot be enforced for root")
	}
	module := writeSingleProviderModule(t)
	createInitialReviewedMigration(t, module)
	runP8Command(t, module, "generate", "--app-out", "./app")
	freezeCheckout(t, module)
	before := treeSnapshot(t, module)
	for _, command := range []struct {
		arguments []string
		output    string
	}{
		{arguments: []string{"check", "--app-out", "./app"}, output: `"checked": true`},
		{arguments: []string{"inspect", "--schema", "."}, output: `"generationDigest"`},
		{arguments: []string{"migration", "plan"}},
		{arguments: []string{"doctor", "--provider", "sqlite", "--dsn", filepath.Join(t.TempDir(), "missing.db")}, output: "generation: current"},
	} {
		var stdout, stderr bytes.Buffer
		code := run(context.Background(), module, command.arguments, &stdout, &stderr)
		if command.arguments[0] != "doctor" && code != 0 || !strings.Contains(stdout.String(), command.output) {
			t.Fatalf("%v on a read-only checkout code=%d stdout=%s stderr=%s", command.arguments, code, stdout.String(), stderr.String())
		}
		if after := treeSnapshot(t, module); !reflect.DeepEqual(before, after) {
			t.Fatalf("%v changed the read-only checkout", command.arguments)
		}
	}
}

func freezeCheckout(t *testing.T, root string) {
	t.Helper()
	var directories []string
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			directories = append(directories, path)
			return nil
		}
		return os.Chmod(path, 0o444)
	})
	if err != nil {
		t.Fatal(err)
	}
	for index := len(directories) - 1; index >= 0; index-- {
		if err := os.Chmod(directories[index], 0o555); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		for _, directory := range directories {
			_ = os.Chmod(directory, 0o755)
		}
	})
}
