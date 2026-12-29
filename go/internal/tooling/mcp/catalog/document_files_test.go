package catalog

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestLoadReviewedDocumentsReadsOnlyExplicitRegistrations(t *testing.T) {
	root := t.TempDir()
	alpha := "query Alpha { a }\nquery Both { b }\n"
	zulu := "mutation Zulu { z }\n"
	writeReviewedDocument(t, root, "tools/alpha.graphql", alpha)
	writeReviewedDocument(t, root, "tools/zulu.graphql", zulu)
	writeReviewedDocument(t, root, "tools/unreviewed.graphql", "query Private { private }\n")
	registrations := []DocumentRegistration{
		{Path: "tools/zulu.graphql", OperationName: "Zulu"},
		{Path: "tools/alpha.graphql", OperationName: "Both"},
		{Path: "tools/alpha.graphql", OperationName: "Alpha"},
	}
	want := []Document{
		{SourceName: "tools/alpha.graphql", Source: alpha, OperationName: "Alpha"},
		{SourceName: "tools/alpha.graphql", Source: alpha, OperationName: "Both"},
		{SourceName: "tools/zulu.graphql", Source: zulu, OperationName: "Zulu"},
	}
	for range 2 {
		got, err := LoadReviewedDocuments(root, registrations)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("loaded documents = %#v, %v, want %#v", got, err, want)
		}
		slices.Reverse(registrations)
	}
}

func TestLoadReviewedDocumentsRejectsUnreviewablePaths(t *testing.T) {
	root := t.TempDir()
	for _, path := range []string{
		"", ".", "/tools/secret.graphql", "../secret.graphql", "tools/../secret.graphql",
		"./reviewed.graphql", "tools//reviewed.graphql", "tools\\reviewed.graphql",
		"C:/tools/reviewed.graphql", "C:reviewed.graphql",
	} {
		t.Run(path, func(t *testing.T) {
			got, err := LoadReviewedDocuments(root, []DocumentRegistration{{Path: path, OperationName: "Reviewed"}})
			if got != nil || err == nil || !strings.Contains(err.Error(), "module-relative file path") {
				t.Fatalf("loaded invalid path %q: %#v, %v", path, got, err)
			}
		})
	}
}

func TestLoadReviewedDocumentsRejectsSymbolicLinks(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	writeReviewedDocument(t, root, "tools/local.graphql", "query Reviewed { local }")
	writeReviewedDocument(t, outside, "external.graphql", "query Reviewed { external }")
	for _, link := range []struct{ path, target string }{
		{"local.graphql", "tools/local.graphql"},
		{"external.graphql", filepath.Join(outside, "external.graphql")},
		{"internal-directory", "tools"},
		{"external-directory", outside},
	} {
		if err := os.Symlink(link.target, filepath.Join(root, link.path)); err != nil {
			t.Skipf("symbolic links unavailable: %v", err)
		}
	}
	for _, path := range []string{"local.graphql", "external.graphql", "internal-directory/local.graphql", "external-directory/external.graphql"} {
		t.Run(path, func(t *testing.T) {
			got, err := LoadReviewedDocuments(root, []DocumentRegistration{{Path: path, OperationName: "Reviewed"}})
			if got != nil || err == nil || !strings.Contains(err.Error(), "symbolic link") {
				t.Fatalf("loaded symbolic link %q: %#v, %v", path, got, err)
			}
		})
	}
}

func TestLoadReviewedDocumentsReportsInvalidRegistrations(t *testing.T) {
	root := t.TempDir()
	writeReviewedDocument(t, root, "tools/reviewed.graphql", "query Reviewed { local }")
	valid := DocumentRegistration{Path: "tools/reviewed.graphql", OperationName: "Reviewed"}
	for _, test := range []struct {
		registration DocumentRegistration
		message      string
	}{
		{valid, "more than once"},
		{DocumentRegistration{Path: valid.Path}, "requires a named operation"},
		{DocumentRegistration{Path: "tools", OperationName: "Reviewed"}, "not a regular file"},
		{DocumentRegistration{Path: valid.Path + "/other.graphql", OperationName: "Reviewed"}, "not a directory"},
		{DocumentRegistration{Path: "tools/wrong.graphql", OperationName: "Reviewed"}, "wrong.graphql"},
	} {
		got, err := LoadReviewedDocuments(root, []DocumentRegistration{valid, test.registration})
		if got != nil || err == nil || !strings.Contains(err.Error(), test.message) {
			t.Errorf("registration %#v: %#v, %v, want %q", test.registration, got, err, test.message)
		}
	}
}

func writeReviewedDocument(t *testing.T, root, path, source string) {
	t.Helper()
	destination := filepath.Join(root, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(destination, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
}
