package mcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"testing"

	"github.com/eleven-am/golem/go/graphql"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestEmbeddedPDFResult(t *testing.T) {
	const pdf = "%PDF-1.7\n\x00\xff\n%%EOF"
	const metadata = `{"filename":"statement.pdf","mime_type":"application/pdf","size_bytes":17}`
	const mime = "application/pdf"
	const uri = "nabu://documents/statement.pdf"
	encoded := base64.StdEncoding.EncodeToString([]byte(pdf))
	catalog := `{"formatVersion":2,"tools":[{` + readNoteMetadata + `,"name":"get_statement","description":"Read statement","operation":"query","operationDigest":"sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","embeddedResourceMimeType":"application/pdf",
 "inputSchema":{"type":"object"},"outputSchema":{"type":"object","properties":{"filename":{"type":"string"},"mime_type":{"type":"string"},"size_bytes":{"type":"integer"}},"required":["filename","mime_type","size_bytes"],"additionalProperties":false}}]}`
	tools, err := readCatalog([]byte(catalog), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, contentType, blob, code string
		limit                         int
		denied                        bool
	}{
		{"round trip", mime, encoded, "", len(pdf) + len(metadata), false},
		{"wrong MIME", "text/plain", encoded, "INTERNAL_SERVER_ERROR", 1000, false},
		{"too large", mime, encoded, "LIMIT_EXCEEDED", len(pdf) + len(metadata) - 1, false},
		{"malformed", mime, "AA!==", "INTERNAL_SERVER_ERROR", 1000, false},
		{"field denied", mime, encoded, "FORBIDDEN", 1000, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			backend := &testBackend{run: func(context.Context, string, string, map[string]any) graphql.Response {
				response := graphql.Response{Data: map[string]any{"filename": "statement.pdf", "mime_type": mime, "size_bytes": len(pdf), "resource": map[string]any{"uri": uri, "mimeType": tc.contentType, "blob": tc.blob}}}
				if tc.denied {
					response.Errors = []graphql.Error{{Message: "denied", Path: []any{"statement", "resource", "blob"}, Extensions: map[string]any{"code": "FORBIDDEN"}}}
				}
				return response
			}}
			config := testConfig(backend)
			config.Eligible = func(context.Context, string, Tool) bool { return true }
			config.MaxResponseBytes = tc.limit
			result := executeRead(t.Context(), config, "reader", tools[0], json.RawMessage(`{}`))
			if tc.code != "" {
				if !result.IsError || result.StructuredContent != nil || len(result.Content) != 1 || result.Meta["golem"].(map[string]string)["code"] != tc.code {
					t.Fatalf("failure = %#v, want %s", result, tc.code)
				}
				if _, embedded := result.Content[0].(*sdk.EmbeddedResource); embedded {
					t.Fatal("failure returned resource bytes")
				}
				return
			}
			if result.IsError || len(result.Content) != 1 {
				t.Fatalf("PDF result = %#v", result)
			}
			resource, ok := result.Content[0].(*sdk.EmbeddedResource)
			if !ok || string(resource.Resource.Blob) != pdf || resource.Resource.MIMEType != mime || resource.Resource.URI != uri {
				t.Fatalf("resource = %#v", result.Content)
			}
			wire, err := json.Marshal(result)
			if err != nil {
				t.Fatal(err)
			}
			var received struct {
				Content []struct {
					Type     string
					Resource sdk.ResourceContents
				}
			}
			if err := json.Unmarshal(wire, &received); err != nil || len(received.Content) != 1 ||
				received.Content[0].Type != "resource" || string(received.Content[0].Resource.Blob) != pdf {
				t.Fatalf("wire resource = %+v, %v", received, err)
			}

			if got, _ := json.Marshal(result.StructuredContent); string(got) != metadata {
				t.Fatalf("structured content = %s", got)
			}
		})
	}
}
