package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/eleven-am/golem/go/internal/tooling/codegen/manifest"
)

func artifactContents(t *testing.T, module string, value manifest.Manifest) map[string]string {
	t.Helper()
	result := map[string]string{}
	for _, entry := range value.Artifacts {
		content, err := os.ReadFile(filepath.Join(module, filepath.FromSlash(entry.Path)))
		if err != nil {
			t.Fatal(err)
		}
		result[entry.Path] = string(content)
	}
	content, err := os.ReadFile(filepath.Join(module, filepath.FromSlash(manifest.DefaultPath)))
	if err != nil {
		t.Fatal(err)
	}
	result[manifest.DefaultPath] = string(content)
	return result
}

func treeSnapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	result := map[string]string{}
	err := filepath.WalkDir(root, func(name string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		relative, err := filepath.Rel(root, name)
		if err != nil {
			return err
		}
		content, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		result[filepath.ToSlash(relative)] = string(content)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return result
}
