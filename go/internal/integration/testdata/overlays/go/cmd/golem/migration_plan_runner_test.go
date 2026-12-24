package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/eleven-am/golem/go/internal/migration"
)

func runMigrationPlanJSON(t *testing.T, module string) migrationPlanJSON {
	t.Helper()
	return decodeMigrationPlanJSON(t, runMigrationPlanBytes(t, module, []string{"--json"}))
}

func runReviewedMigrationPlanJSON(t *testing.T, module, migrationID string) migrationPlanJSON {
	t.Helper()
	return decodeMigrationPlanJSON(t, runMigrationPlanBytes(t, module, []string{"--migration", migrationID, "--json"}))
}

func runMigrationPlanBytes(t *testing.T, module string, args []string) []byte {
	t.Helper()
	var stdout, stderr bytes.Buffer
	command := append([]string{"migration", "plan"}, args...)
	if code := runGolem(t, module, command, &stdout, &stderr); code != 0 {
		t.Fatalf("migration plan args=%v code=%d stdout=%s stderr=%s", args, code, stdout.String(), stderr.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("migration plan args=%v stderr=%s", args, stderr.String())
	}
	return append([]byte(nil), stdout.Bytes()...)
}

func decodeMigrationPlanJSON(t *testing.T, encoded []byte) migrationPlanJSON {
	t.Helper()
	var result migrationPlanJSON
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	if err := decoder.Decode(&result); err != nil {
		t.Fatalf("decode migration plan: %v\n%s", err, encoded)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		t.Fatalf("migration plan JSON has trailing input: %v", err)
	}
	return result
}

func migrationPlanOperationIDs(document migrationPlanJSON) map[string][]string {
	result := map[string][]string{}
	for _, provider := range document.Providers {
		for _, phase := range provider.Phases {
			for _, operation := range phase.Operations {
				result[provider.Provider] = append(result[provider.Provider], operation.ID)
			}
		}
	}
	return result
}

func reviewedOperationIDs(t *testing.T, module, migrationID string) map[string][]string {
	t.Helper()
	result := map[string][]string{}
	for _, provider := range []string{"sqlite", "postgresql"} {
		encoded, err := os.ReadFile(filepath.Join(module, "migrations", provider, "manifest.json"))
		if err != nil {
			t.Fatal(err)
		}
		var history migration.Manifest
		if err := json.Unmarshal(encoded, &history); err != nil {
			t.Fatal(err)
		}
		for _, entry := range history.Entries {
			if string(entry.ID) != migrationID {
				continue
			}
			for _, phase := range entry.Phases {
				result[provider] = append(result[provider], operationIDs(entry, phase.Operations)...)
			}
		}
	}
	return result
}

func operationIDs(entry migration.ManifestEntry, ids []migration.OperationID) []string {
	result := make([]string, len(ids))
	for index := range ids {
		result[index] = string(ids[index])
	}
	return result
}
