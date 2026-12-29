package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSchemaDocumentationBlocksGenerationAndChecking(t *testing.T) {
	files := quickstartDocumentedFiles(t, documentedChapter(t, "quickstart"))
	const comment = "// Title is the heading shown in the notebook."
	source := files["notes/schema.go"]
	if !strings.Contains(source, comment) {
		t.Fatal("documented quickstart no longer contains the field description")
	}
	files["notes/schema.go"] = strings.Replace(source, comment, "// Title TODO", 1)
	dir := writeDocumentedModule(t, "notes", files)
	var preview, previewErr bytes.Buffer
	if code := runGolem(t, dir, []string{"inspect", "--docs", "--schema", "./notes"}, &preview, &previewErr); code != 0 {
		t.Fatalf("inspect --docs exited %d\n%s\n%s", code, preview.String(), previewErr.String())
	}
	var documentation inspectDocumentationOutput
	if err := json.Unmarshal(preview.Bytes(), &documentation); err != nil {
		t.Fatal(err)
	}
	if documentation.FormatVersion != 1 || !strings.Contains(documentation.SDL, "type Note") || strings.Contains(documentation.SDL, "Title TODO") ||
		len(documentation.Diagnostics) != 1 || documentation.Diagnostics[0].Code != "P5_SCHEMA_DESCRIPTION" ||
		!strings.Contains(preview.String(), "Note.title") {
		t.Fatalf("unexpected documentation preview: %s", preview.String())
	}
	for _, args := range [][]string{
		{"check", "--docs", "--schema", "./notes"},
		{"check", "--schema", "./notes", "--app-out", "./notes"},
		{"generate", "--schema", "./notes", "--app-out", "./notes"},
	} {
		var stdout, stderr bytes.Buffer
		if code := runGolem(t, dir, args, &stdout, &stderr); code != 1 || !strings.Contains(stdout.String(), "P5_SCHEMA_DESCRIPTION") || !strings.Contains(stdout.String(), "Note.title") {
			t.Fatalf("%v exited %d\n%s\n%s", args, code, stdout.String(), stderr.String())
		}
	}
	artifacts, err := filepath.Glob(filepath.Join(dir, "notes", "zz_golem*"))
	if err != nil || len(artifacts) != 0 {
		t.Fatalf("failed generation left files %v, error %v", artifacts, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes/schema.go"), []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	args := []string{"check", "--docs", "--schema", "./notes"}
	if code := runGolem(t, dir, args, &stdout, &stderr); code != 0 {
		t.Fatalf("documented schema exited %d\n%s\n%s", code, stdout.String(), stderr.String())
	}
}
