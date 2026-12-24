package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEveryCommandRedactsURLsInWhatItPrints(t *testing.T) {
	t.Parallel()
	module := writeSingleProviderModule(t)
	for _, input := range []struct {
		flag, value, secret string
	}{
		{flag: "--root", value: "postgres://host/db?password=secret", secret: "password=secret"},
		{flag: "--schema", value: "postgres://host/db?password=secret", secret: "password=secret"},
		{flag: "--schema", value: "postgres://u:p@h/db", secret: "u:p"},
	} {
		for _, arguments := range [][]string{
			{"check", input.flag, input.value, "--app-out", "./app"},
			{"generate", input.flag, input.value, "--app-out", "./app"},
			{"inspect", input.flag, input.value},
			{"doctor", input.flag, input.value, "--provider", "sqlite", "--dsn", filepath.Join(t.TempDir(), "missing.db"), "--json"},
			{"migration", "plan", input.flag, input.value},
		} {
			var stdout, stderr bytes.Buffer
			code := run(context.Background(), module, arguments, &stdout, &stderr)
			if code == 0 {
				t.Fatalf("%v succeeded with a URL argument: stdout=%s", arguments, stdout.String())
			}
			if printed := stdout.String() + stderr.String(); strings.Contains(printed, input.secret) {
				t.Errorf("%v printed %q: %s", arguments, input.secret, printed)
			}
		}
	}
}

func TestPublishingCommandsPrintModuleRelativePaths(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("an unreadable file cannot be enforced for root")
	}
	module := writeSingleProviderModule(t)
	createInitialReviewedMigration(t, module)
	runP8Command(t, module, "generate", "--app-out", "./app")
	lock := filepath.Join(module, ".golem", "generation.lock")
	if err := os.Chmod(lock, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(lock, 0o600) })
	for _, arguments := range [][]string{
		{"check", "--app-out", "./app"},
		{"generate", "--app-out", "./app"},
		{"inspect", "--schema", "."},
	} {
		var stdout, stderr bytes.Buffer
		code := run(context.Background(), module, arguments, &stdout, &stderr)
		if code != 1 || !strings.Contains(stderr.String(), ".golem/generation.lock") || strings.Contains(stderr.String(), module) {
			t.Errorf("%v code=%d stderr=%s, want the lock named relative to the module", arguments, code, stderr.String())
		}
	}
}
