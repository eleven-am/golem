package compile

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestModelDocumentationPreservesSchemaFingerprints(t *testing.T) {
	dir := writeSurfaceRetryFixture(t, "")
	config := Config{Dir: dir, Pattern: "."}
	before := Compile(context.Background(), config)
	if before.Compilation == nil {
		t.Fatalf("compile without docs: %#v", before.Diagnostics)
	}
	schemaPath := filepath.Join(dir, "schema.go")
	source, err := os.ReadFile(schemaPath)
	if err != nil {
		t.Fatal(err)
	}
	documented := strings.Replace(string(source), "type Note struct", "// Note is a saved message.\ntype Note struct", 1)
	if err := os.WriteFile(schemaPath, []byte(documented), 0o600); err != nil {
		t.Fatal(err)
	}
	after := Compile(context.Background(), config)
	if after.Compilation == nil {
		t.Fatalf("compile with docs: %#v", after.Diagnostics)
	}
	if before.ModelFingerprint != after.ModelFingerprint || before.ContractFingerprint != after.ContractFingerprint {
		t.Fatal("a doc-only edit changed a schema fingerprint")
	}
	for _, doc := range after.ModelDocumentation {
		if doc.Model == "Note" && doc.Field == "" && doc.Description == "Note is a saved message." {
			return
		}
	}
	t.Fatalf("Note description is missing: %#v", after.ModelDocumentation)
}
