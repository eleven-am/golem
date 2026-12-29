package schema

import (
	"context"
	"testing"
)

func TestExtractModelDocumentation(t *testing.T) {
	result := Extract(context.Background(), Config{Dir: "testdata/social", Pattern: "."})
	if len(result.Diagnostics) != 0 {
		t.Fatalf("Extract diagnostics: %#v", result.Diagnostics)
	}
	for _, doc := range result.ModelDocumentation {
		if doc.PackagePath == "" || doc.Span.RelativeFile == "" || doc.Span.StartLine == 0 {
			t.Fatalf("missing source identity: %#v", doc)
		}
	}
	found := map[string]string{}
	for _, doc := range result.ModelDocumentation {
		if doc.Model == "Post" {
			found[doc.Field] = doc.Description
		}
	}
	for field, want := range map[string]string{
		"":       "Post is a message published by a user.\n\nPosts appear in the social feed.",
		"Title":  "Title is the public heading.",
		"Author": "Author is the person who wrote the post.",
		"ID":     "",
	} {
		got, ok := found[field]
		if !ok || got != want {
			t.Errorf("Post %q description = %q (present %v), want %q", field, got, ok, want)
		}
	}
}
