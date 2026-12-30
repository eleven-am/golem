package publication

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/tooling/codegen/manifest"
)

const catalogReviewPath = "app/zz_golem_mcp.catalog.json"
const catalogReviewHeader = `{"_golemGenerated":"golem:p1:artifact:v1",`

func reviewedCatalog(tool string) manifest.Artifact {
	return manifest.Artifact{
		Path: catalogReviewPath, Kind: manifest.ArtifactMetadata, GeneratedHeader: catalogReviewHeader,
		Content: []byte(catalogReviewHeader + "\n" + `"formatVersion":2,"tools":[` + tool + `]}`),
	}
}

func TestUnacceptedMCPCatalogCannotPublish(t *testing.T) {
	directory := t.TempDir()
	request := Request{ModuleDir: directory, Prospective: build(t, reviewedCatalog(`{"name":"get_item","operation":"query"}`))}
	_, err := Apply(t.Context(), request)
	if err == nil || !strings.Contains(err.Error(), "--accept-mcp-catalog=") {
		t.Fatalf("publishing new capability without acceptance returned %v", err)
	}
	for _, path := range []string{catalogReviewPath, manifest.DefaultPath} {
		if _, err := os.Stat(filepath.Join(directory, filepath.FromSlash(path))); !os.IsNotExist(err) {
			t.Fatalf("unapproved publication changed %q: %v", path, err)
		}
	}
}

func TestMCPCatalogAcceptanceBindsReachableExpansion(t *testing.T) {
	directory := t.TempDir()
	first := reviewedCatalog(`{"name":"save_item","operation":"mutation","outputSchema":{"properties":{"item":{"properties":{"id":{"type":"string"}}}}},"writableFields":["title"]}`)
	request := Request{ModuleDir: directory, Prospective: build(t, first)}
	preview, err := Apply(t.Context(), request)
	if err == nil || len(preview.MCPReviews) != 1 || preview.MCPReviews[0].Digest == "" {
		t.Fatalf("initial review = %+v, %v", preview, err)
	}
	request.AcceptMCP = preview.MCPReviews[0].Digest
	if _, err := Apply(t.Context(), request); err != nil {
		t.Fatal(err)
	}
	second := reviewedCatalog(`{"name":"save_item","operation":"mutation","inputSchema":{"properties":{"data":{"$ref":"#/$defs/Update"}},"$defs":{"Update":{"properties":{"notes":{"type":"string"}}}}},"outputSchema":{"properties":{"item":{"properties":{"id":{"type":"string"},"notes":{"type":"string"}}}}},"writableFields":["title","notes"]}`)
	request.Prospective = build(t, second)
	request.Mode = ModeCheck
	preview, err = Apply(t.Context(), request)
	if err == nil || len(preview.MCPReviews) != 1 || len(preview.MCPReviews[0].Changes) != 1 {
		t.Fatalf("expansion review = %+v, %v", preview, err)
	}
	review := preview.MCPReviews[0]
	change := review.Changes[0]
	if !reflect.DeepEqual(change.AddedInputs, []string{"data", "data.notes"}) ||
		!reflect.DeepEqual(change.AddedOutputs, []string{"item.notes"}) ||
		!reflect.DeepEqual(change.AddedWritable, []string{"notes"}) {
		t.Fatalf("separate expansion paths = %+v", change)
	}
	request.Mode = ModePublish
	if _, err := Apply(t.Context(), request); err == nil {
		t.Fatal("previous acceptance authorized a different expansion")
	}
	if current := read(t, directory, catalogReviewPath); current != string(first.Content) {
		t.Fatal("unapproved expansion replaced the catalog")
	}
	path := filepath.Join(directory, filepath.FromSlash(catalogReviewPath))
	if err := os.WriteFile(path, second.Content, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Apply(t.Context(), request); err == nil || !strings.Contains(err.Error(), "restore the last generated MCP catalog") {
		t.Fatalf("manual catalog replacement returned %v", err)
	}
	if err := os.WriteFile(path, first.Content, 0o644); err != nil {
		t.Fatal(err)
	}
	request.AcceptMCP = review.Digest
	if _, err := Apply(t.Context(), request); err != nil {
		t.Fatal(err)
	}
	request.Mode = ModeCheck
	request.AcceptMCP = ""
	if result, err := Apply(t.Context(), request); err != nil || len(result.MCPReviews) != 0 {
		t.Fatalf("accepted catalog = %+v, %v", result, err)
	}
	prose := second
	prose.Content = []byte(strings.Replace(string(prose.Content), `"name":"save_item"`, `"name":"save_item","description":"Saves the selected item."`, 1))
	request.Mode = ModePublish
	request.Prospective = build(t, prose)
	if result, err := Apply(t.Context(), request); err != nil || len(result.MCPReviews) != 0 {
		t.Fatalf("prose-only generation = %+v, %v", result, err)
	}
}
