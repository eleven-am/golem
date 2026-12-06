package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/golem"
	gql "github.com/eleven-am/golem/go/graphql"
)

func documentCommandFiles(t *testing.T, query string) string {
	t.Helper()
	checker, err := gql.NewDocumentChecker(gql.DocumentCheckConfig{
		SDL:    "type Query { users: [User!]! } type User { id: ID! }",
		Limits: gql.Limits{MaxComplexity: 10}, ListBounds: gql.NewListBounds(map[string]int{"Query.users": 10}),
		ContractFingerprint: golem.SchemaDigest{1},
	})
	if err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	for name, value := range map[string]any{
		"profile.json":  checker.Profile(),
		"requests.json": gql.DocumentCheckBatch{FormatVersion: 1, Contract: (golem.SchemaDigest{1}).String(), Cases: []gql.DocumentCheckCase{{Name: "Users/read", Query: query}}},
	} {
		encoded, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(directory, name), encoded, 0600); err != nil {
			t.Fatal(err)
		}
	}
	return directory
}

func TestDocumentCheckCommandReportsCostsAndExitStatus(t *testing.T) {
	for _, test := range []struct {
		query      string
		code, cost int
	}{
		{"{ __typename }", 0, 1}, {"{ users { id } }", 1, 11}, {"{ absent }", 1, -1},
	} {
		directory := documentCommandFiles(t, test.query)
		var stdout, stderr bytes.Buffer
		code := run(context.Background(), directory, []string{"check-documents", "--profile", "profile.json", "--requests", "requests.json", "--json"}, &stdout, &stderr)
		if code != test.code || stderr.Len() != 0 {
			t.Fatalf("code=%d stderr=%s output=%s", code, &stderr, &stdout)
		}
		var report gql.DocumentCheckReport
		if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
			t.Fatal(err)
		}
		if len(report.Cases) != 1 || report.Cases[0].Name != "Users/read" {
			t.Fatalf("report=%+v", report)
		}
		result := report.Cases[0]
		if test.cost < 0 && result.Cost != nil || test.cost >= 0 && (result.Cost == nil || *result.Cost != test.cost) {
			t.Fatalf("result=%+v", result)
		}
		stdout.Reset()
		if code := run(context.Background(), directory, []string{"check-documents", "--profile", "profile.json", "--requests", "requests.json"}, &stdout, &stderr); code != test.code || !strings.Contains(stdout.String(), "Users/read") {
			t.Fatalf("text code=%d output=%s stderr=%s", code, &stdout, &stderr)
		}
	}
}

func TestDocumentCheckCommandRejectsInvalidInputs(t *testing.T) {
	directory := documentCommandFiles(t, "{ __typename }")
	for _, args := range [][]string{
		{}, {"--profile", "profile.json"}, {"--profile", "absent", "--requests", "requests.json"},
		{"--profile", "profile.json", "--requests", "requests.json", "extra"}, {"--unknown"},
	} {
		var stdout, stderr bytes.Buffer
		if code := run(context.Background(), directory, append([]string{"check-documents"}, args...), &stdout, &stderr); code != 2 || stdout.Len() != 0 || stderr.Len() == 0 {
			t.Fatalf("args=%v code=%d stdout=%s stderr=%s", args, code, &stdout, &stderr)
		}
	}
	for _, file := range []string{"profile.json", "requests.json"} {
		t.Run(file, func(t *testing.T) {
			directory := documentCommandFiles(t, "{ __typename }")
			if err := os.WriteFile(filepath.Join(directory, file), []byte(`{"formatVersion":99}`), 0600); err != nil {
				t.Fatal(err)
			}
			var stdout, stderr bytes.Buffer
			if code := run(context.Background(), directory, []string{"check-documents", "--profile", "profile.json", "--requests", "requests.json", "--json"}, &stdout, &stderr); code != 2 || stdout.Len() != 0 {
				t.Fatalf("code=%d stdout=%s stderr=%s", code, &stdout, &stderr)
			}
		})
	}
}

func TestDocumentCheckCommandReportsOutputFailures(t *testing.T) {
	directory := documentCommandFiles(t, "{ __typename }")
	for _, suffix := range [][]string{nil, {"--json"}} {
		args := append([]string{"check-documents", "--profile", "profile.json", "--requests", "requests.json"}, suffix...)
		var stderr bytes.Buffer
		if code := run(context.Background(), directory, args, refusingWriter{}, &stderr); code != 1 || !strings.Contains(stderr.String(), "refused") {
			t.Fatalf("code=%d stderr=%s", code, &stderr)
		}
	}
}
