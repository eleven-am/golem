package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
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
		{"doctor", "--provider", "sqlite", "--dsn", database, "--json"},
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
	for index, arguments := range commands {
		var stdout, stderr bytes.Buffer
		code := run(context.Background(), module, arguments, &stdout, &stderr)
		wantCode := 0
		if arguments[0] == "doctor" {
			wantCode = 1
		}
		if code != wantCode || strings.Contains(stdout.String(), "GOLEM_DOCTOR_SCHEMA_COMPILE_FAILED") {
			t.Fatalf("%v exited %d, want %d with the schema compiled; stdout=%s stderr=%s", commands[index], code, wantCode, stdout.String(), stderr.String())
		}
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
