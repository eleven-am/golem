package catalog

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestCatalogMutationRequiresOneUnconditionalExecutableResponseRoot(t *testing.T) {
	tests := []struct {
		name, source, rejected string
	}{
		{"single", `mutation Tool { marked: mark(id: 1) { id } }`, ""},
		{"merged", `mutation Tool { same: mark(id: 1) { id } ...Fields }
fragment Fields on Mutation { same: mark(id: 1) { title } }`, ""},
		{"static skip", `mutation Tool { mark(id: 1) { id } second: mark(id: 2) @skip(if: true) { id } }`, ""},
		{"aliases", `mutation Tool { first: mark(id: 1) { id } second: mark(id: 1) { id } }`, "found 2"},
		{"inline", `mutation Tool { mark(id: 1) { id } ... on Mutation { second: mark(id: 2) { id } } }`, "found 2"},
		{"spread", `mutation Tool { mark(id: 1) { id } ...Extra }
fragment Extra on Mutation { ... on Mutation { second: mark(id: 2) { id } } }`, "found 2"},
		{"variable default", `mutation Tool($extra: Boolean! = false) { mark(id: 1) { id } ...Extra @include(if: $extra) }
fragment Extra on Mutation { second: mark(id: 2) { id } }`, "found 2"},
		{"conditional only", `mutation Tool($run: Boolean!) { mark(id: 1) @include(if: $run) { id } }`, "unconditional executable response root"},
		{"empty execution", `mutation Tool { mark(id: 1) @skip(if: true) { id } }`, "found 0"},
		{"typename only", `mutation Tool { type: __typename }`, "unconditional executable response root"},
		{"read", `query Tool { first: article(id: 1) { id } second: article(id: 2) { id } }`, ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			doc := Document{Metadata: fixtureToolMetadata("Review article", test.name == "read"), SourceName: "tools/tool.graphql", OperationName: "Tool", Source: test.source, Description: "A reviewed operation."}
			artifact, err := BuildDocumentCatalog(artifactSDL, []Document{doc}, nil, nil)
			if test.rejected != "" {
				if err == nil || !strings.Contains(err.Error(), test.rejected) || !strings.Contains(err.Error(), doc.SourceName) || !strings.Contains(err.Error(), doc.OperationName) {
					t.Fatalf("rejection = %v, want source-aware %q", err, test.rejected)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			frozen, err := executableSource(doc)
			if err != nil {
				t.Fatal(err)
			}
			var published DocumentCatalog
			if err := json.Unmarshal(artifact.Published, &published); err != nil {
				t.Fatal(err)
			}
			wantDigest := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(frozen)))
			if artifact.Executables[0].Source != frozen || published.Tools[0].OperationDigest != wantDigest {
				t.Fatal("catalog changed the frozen document or operation digest")
			}
		})
	}
}
