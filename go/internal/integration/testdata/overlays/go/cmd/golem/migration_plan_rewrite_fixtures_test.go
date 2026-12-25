package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/migration"
	codegenmanifest "github.com/eleven-am/golem/go/internal/tooling/codegen/manifest"
)

func rewriteReviewedSQLWithValidChecksums(t *testing.T, module, provider, migrationID string, replacement []byte) {
	t.Helper()
	manifestPath := filepath.Join(module, "migrations", provider, "manifest.json")
	encoded, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var history migration.Manifest
	if err := json.Unmarshal(encoded, &history); err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	for entryIndex := range history.Entries {
		entry := &history.Entries[entryIndex]
		for fileIndex := range entry.Files {
			file := &entry.Files[fileIndex]
			content, readErr := os.ReadFile(filepath.Join(module, filepath.FromSlash(file.Path)))
			if readErr != nil {
				t.Fatal(readErr)
			}
			if string(entry.ID) == migrationID && strings.HasSuffix(file.Path, ".sql") {
				content = append([]byte(nil), replacement...)
				if writeErr := os.WriteFile(filepath.Join(module, filepath.FromSlash(file.Path)), content, 0o644); writeErr != nil {
					t.Fatal(writeErr)
				}
				file.SHA256 = migration.Checksum(content)
			}
			files[file.Path] = content
		}
		for _, companion := range entry.Manual {
			content, readErr := os.ReadFile(filepath.Join(module, filepath.FromSlash(companion.File.Path)))
			if readErr != nil {
				t.Fatal(readErr)
			}
			files[companion.File.Path] = content
		}
		entry.ChainHash = ""
		entry.ChainHash = migration.ChainHash(*entry)
		if entryIndex+1 < len(history.Entries) {
			history.Entries[entryIndex+1].ParentChainHash = entry.ChainHash
		}
	}
	manifestBytes, err := migration.EncodeManifest(history, files)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, manifestBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	publicationPath := filepath.Join(module, "migrations", workflowPublicationFilenameForTest())
	publicationBytes, err := os.ReadFile(publicationPath)
	if err != nil {
		t.Fatal(err)
	}
	var publication codegenmanifest.Manifest
	if err := json.Unmarshal(publicationBytes, &publication); err != nil {
		t.Fatal(err)
	}
	for index := range publication.Artifacts {
		artifact := &publication.Artifacts[index]
		if artifact.Path == filepath.ToSlash(filepath.Join("migrations", provider, migrationID+".sql")) {
			artifact.ContentSHA256 = codegenmanifest.ContentHash(replacement)
		}
		if artifact.Path == filepath.ToSlash(filepath.Join("migrations", provider, "manifest.json")) {
			artifact.ContentSHA256 = codegenmanifest.ContentHash(manifestBytes)
		}
	}
	publicationBytes, err = json.MarshalIndent(publication, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	publicationBytes = append(publicationBytes, '\n')
	if err := os.WriteFile(publicationPath, publicationBytes, 0o644); err != nil {
		t.Fatal(err)
	}
}

func workflowPublicationFilenameForTest() string { return ".golem-publication.json" }

func rewriteManifestWithUnknownOperation(t *testing.T, module, provider string) {
	t.Helper()
	manifestPath := filepath.Join(module, "migrations", provider, "manifest.json")
	encoded, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var history migration.Manifest
	if err := json.Unmarshal(encoded, &history); err != nil {
		t.Fatal(err)
	}
	if len(history.Entries) == 0 || len(history.Entries[0].Operations) == 0 {
		t.Fatal("unknown-operation fixture has no operation")
	}
	history.Entries[0].Operations[0].Kind = migration.OperationKind("futureUnknownKind")
	history.Entries[0].ChainHash = ""
	history.Entries[0].ChainHash = migration.ChainHash(history.Entries[0])
	encoded, err = json.MarshalIndent(history, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	encoded = append(encoded, '\n')
	if err := os.WriteFile(manifestPath, encoded, 0o644); err != nil {
		t.Fatal(err)
	}
	publicationPath := filepath.Join(module, "migrations", workflowPublicationFilenameForTest())
	publicationBytes, err := os.ReadFile(publicationPath)
	if err != nil {
		t.Fatal(err)
	}
	var publication codegenmanifest.Manifest
	if err := json.Unmarshal(publicationBytes, &publication); err != nil {
		t.Fatal(err)
	}
	manifestRelative := filepath.ToSlash(filepath.Join("migrations", provider, "manifest.json"))
	for index := range publication.Artifacts {
		if publication.Artifacts[index].Path == manifestRelative {
			publication.Artifacts[index].ContentSHA256 = codegenmanifest.ContentHash(encoded)
		}
	}
	publicationBytes, err = json.MarshalIndent(publication, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	publicationBytes = append(publicationBytes, '\n')
	if err := os.WriteFile(publicationPath, publicationBytes, 0o644); err != nil {
		t.Fatal(err)
	}
}
