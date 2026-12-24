package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

type migrationPlanJSON struct {
	FormatVersion uint16 `json:"formatVersion"`
	Mode          string `json:"mode"`
	Status        string `json:"status"`
	Providers     []struct {
		Provider  string `json:"provider"`
		Artifacts []struct {
			Path   string `json:"path"`
			SHA256 string `json:"sha256"`
		} `json:"artifacts"`
		Phases []struct {
			Ordinal    uint32 `json:"ordinal"`
			Operations []struct {
				ID              string   `json:"id"`
				Kind            string   `json:"kind"`
				Risk            string   `json:"risk"`
				Effect          string   `json:"effect"`
				Dependencies    []string `json:"dependencies"`
				TransactionMode string   `json:"transactionMode"`
				Approval        struct {
					Required bool `json:"required"`
					Present  bool `json:"present"`
				} `json:"approval"`
				ReviewedCompanion *struct {
					Path                string `json:"path"`
					SHA256              string `json:"sha256"`
					PostconditionDigest string `json:"postconditionDigest"`
				} `json:"reviewedCompanion,omitempty"`
				Warnings []string `json:"warnings"`
			} `json:"operations"`
		} `json:"phases"`
	} `json:"providers"`
	Warnings   []string `json:"warnings"`
	Guarantees struct {
		AppliesChanges        bool `json:"appliesChanges"`
		UsesReviewedTypedPlan bool `json:"usesReviewedTypedPlan"`
		ZeroDowntime          bool `json:"zeroDowntime"`
		DurationEstimated     bool `json:"durationEstimated"`
	} `json:"guarantees"`
}

func TestMigrationPlanProspectiveMatchesMigrationNewWithoutWriting(t *testing.T) {
	t.Parallel()
	module := writeSocialModule(t, false)
	before := treeSnapshot(t, module)
	prospective := runMigrationPlanJSON(t, module)
	if after := treeSnapshot(t, module); !reflect.DeepEqual(before, after) {
		t.Fatal("prospective plan changed the module tree")
	}
	expected := migrationPlanOperationIDs(prospective)
	createInitialReviewedMigration(t, module)
	actual := reviewedOperationIDs(t, module, "0001_initial")
	if !reflect.DeepEqual(expected, actual) {
		t.Fatalf("prospective operation IDs differ from migration new\nplan=%v\nnew=%v", expected, actual)
	}
}

func TestMigrationPlanReviewedVerifiesHistoryAndEveryArtifactBeforeRendering(t *testing.T) {
	t.Parallel()
	module := writeSocialModule(t, false)
	createInitialReviewedMigration(t, module)
	var stdout, stderr bytes.Buffer
	if code := runGolem(t, module, []string{"migration", "plan", "--migration", "0001_initial", "--provider", "postgresql", "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("reviewed plan code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	sqlPath := filepath.Join(module, "migrations", "sqlite", "0001_initial.sql")
	content, err := os.ReadFile(sqlPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sqlPath, append(content, []byte("-- tampered sibling\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	tamperedTree, err := snapshotMigrationPlanTree(module)
	if err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := runGolem(t, module, []string{"migration", "plan", "--migration", "0001_initial", "--provider", "postgresql", "--json"}, &stdout, &stderr); code != 1 || stdout.Len() != 0 {
		t.Fatalf("provider filter hid sibling tamper code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if err := verifyMigrationPlanTree(module, tamperedTree); err != nil {
		t.Fatal("reviewed error path changed the module tree")
	}

	resealed := writeSocialModule(t, false)
	createInitialReviewedMigration(t, resealed)
	rewriteReviewedSQLWithValidChecksums(t, resealed, "sqlite", "0001_initial", []byte("-- checksum-valid but not deterministic provider SQL\n"))
	stdout.Reset()
	stderr.Reset()
	if code := runGolem(t, resealed, []string{"migration", "plan", "--migration", "0001_initial", "--provider", "postgresql", "--json"}, &stdout, &stderr); code != 1 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "differs from deterministic rendering") {
		t.Fatalf("rendered before full provider verification code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
}

func TestMigrationPlanTextAndJSONShareOneCanonicalTypedReport(t *testing.T) {
	t.Parallel()
	module := writeSocialModule(t, false)
	encoded := runMigrationPlanBytes(t, module, []string{"--json"})
	if len(encoded) == 0 || len(encoded) > 16<<20 {
		t.Fatalf("public JSON size=%d", len(encoded))
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &raw); err != nil {
		t.Fatal(err)
	}
	keys := make([]string, 0, len(raw))
	for key := range raw {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	expectedKeys := []string{"formatVersion", "guarantees", "mode", "providers", "status", "warnings"}
	if !reflect.DeepEqual(keys, expectedKeys) || string(raw["formatVersion"]) != "1" {
		t.Fatalf("open or unversioned report keys=%v version=%s", keys, raw["formatVersion"])
	}
	document := decodeMigrationPlanJSON(t, encoded)
	var textOut, stderr bytes.Buffer
	if code := runGolem(t, module, []string{"migration", "plan"}, &textOut, &stderr); code != 0 {
		t.Fatalf("text plan code=%d stdout=%s stderr=%s", code, textOut.String(), stderr.String())
	}
	for _, ids := range migrationPlanOperationIDs(document) {
		for _, id := range ids {
			if !strings.Contains(textOut.String(), id) {
				t.Fatalf("text renderer omitted canonical operation %s", id)
			}
		}
	}
	for _, provider := range document.Providers {
		if !strings.Contains(strings.ToLower(textOut.String()), provider.Provider) {
			t.Fatalf("text renderer omitted provider %s", provider.Provider)
		}
	}
	count := 0
	for _, provider := range document.Providers {
		for _, phase := range provider.Phases {
			for _, operation := range phase.Operations {
				count++
				if operation.ID == "" || operation.Kind == "" || operation.Risk == "" || operation.Effect == "" || operation.TransactionMode == "" || operation.Dependencies == nil {
					t.Fatalf("operation lacks typed explanation: %#v", operation)
				}
			}
		}
	}
	if count == 0 {
		t.Fatal("initial prospective command reported no operations")
	}
}

func TestMigrationPlanExplainsSafeWideningAndReviewedBackfillWithoutClaims(t *testing.T) {
	t.Parallel()
	module := writePostgreSQLWideningModule(t)
	createInitialReviewedMigration(t, module)
	schemaPath := filepath.Join(module, "schema.go")
	content, err := os.ReadFile(schemaPath)
	if err != nil {
		t.Fatal(err)
	}
	content = bytes.Replace(content, []byte("type=varchar(16)"), []byte("type=varchar(32)"), 1)
	if err := os.WriteFile(schemaPath, content, 0o644); err != nil {
		t.Fatal(err)
	}
	widening := runMigrationPlanJSON(t, module)
	foundPreserving := false
	for _, provider := range widening.Providers {
		for _, phase := range provider.Phases {
			for _, operation := range phase.Operations {
				foundPreserving = foundPreserving || operation.Effect == "valuePreserving"
			}
		}
	}
	if !foundPreserving || widening.Guarantees.ZeroDowntime || widening.Guarantees.DurationEstimated {
		t.Fatalf("safe widening explanation invented or omitted claims: %#v", widening.Guarantees)
	}

	backfillModule, migrationID := createReviewedBackfill(t)
	backfill := runReviewedMigrationPlanJSON(t, backfillModule, migrationID)
	foundManual := false
	for _, provider := range backfill.Providers {
		for _, phase := range provider.Phases {
			for _, operation := range phase.Operations {
				if operation.Effect == "manualDataTransform" {
					foundManual = operation.ReviewedCompanion != nil && operation.ReviewedCompanion.PostconditionDigest != ""
				}
			}
		}
	}
	if !foundManual || backfill.Guarantees.ZeroDowntime || backfill.Guarantees.DurationEstimated {
		t.Fatal("reviewed backfill explanation omitted typed companion or invented operational claims")
	}
}
