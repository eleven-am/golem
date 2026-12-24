package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestReadOnlyCommandsLeaveNoScratchSpaceBehind(t *testing.T) {
	module := writeSingleProviderModule(t)
	createInitialReviewedMigration(t, module)
	runP8Command(t, module, "generate", "--app-out", "./app")
	database := filepath.Join(t.TempDir(), "missing.db")
	temporary := t.TempDir()
	t.Setenv("TMPDIR", temporary)
	commands := [][]string{
		{"check", "--app-out", "./app"},
		{"migration", "plan"},
		{"doctor", "--provider", "sqlite", "--dsn", database},
	}
	assertEmpty := func(when string) {
		t.Helper()
		entries, err := os.ReadDir(temporary)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("%s left %d entries in TMPDIR, the first %s", when, len(entries), entries[0].Name())
		}
	}
	for _, arguments := range commands {
		var stdout, stderr bytes.Buffer
		run(context.Background(), module, arguments, &stdout, &stderr)
		assertEmpty("a successful " + arguments[0])
	}
	if err := os.WriteFile(filepath.Join(module, "app", "broken.go"), []byte("package app\n\nvar Broken = UndefinedSymbol\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, arguments := range [][]string{commands[0], commands[2]} {
		var stdout, stderr bytes.Buffer
		if code := run(context.Background(), module, arguments, &stdout, &stderr); code == 0 {
			t.Fatalf("%v succeeded with a prospective graph that does not compile", arguments)
		}
		assertEmpty("a failed " + arguments[0])
	}
}
