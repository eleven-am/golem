package catalog

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/mcpcontract"
)

func TestReceiptLookupRequiresMatchingFixedRead(t *testing.T) {
	const schema = `
		type Query {
			"Read the current receipt."
			status(
				"The receipt reference."
				id: ID!
			): Receipt!
		}
		type Mutation {
			"Write the event."
			create: Receipt!
		}
		"The durable write receipt."
		type Receipt {
			"The receipt reference."
			id: ID!
			"The time the write finished."
			completedAt: String
		}
	`
	read := Document{
		SourceName: "status.graphql", OperationName: "Status", Metadata: fixtureToolMetadata("Read receipt", true),
		Source:       "# Read a receipt.\nquery Status($id: ID!) { receipt: status(id: $id) { id completedAt } }",
		FlatResponse: true, JSONWire: true, KeepNull: []string{"receipt.completedAt"},
	}
	write := Document{
		SourceName: "create.graphql", OperationName: "Create", Metadata: fixtureToolMetadata("Create event", false),
		Source:       "# Create an event.\nmutation Create { result: create { id completedAt } }",
		FlatResponse: true, JSONWire: true, KeepNull: []string{"result.completedAt"},
		ReceiptLookup: &mcpcontract.ReceiptLookup{Tool: "status", Argument: "id"},
	}
	artifact, err := BuildDocumentCatalog(schema, []Document{write, read}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var published DocumentCatalog
	if err := json.Unmarshal(artifact.Published, &published); err != nil {
		t.Fatal(err)
	}
	if len(published.Tools) != 2 || published.Tools[0].ReceiptLookup == nil || *published.Tools[0].ReceiptLookup != *write.ReceiptLookup {
		t.Fatalf("published receipt linkage: %s", artifact.Published)
	}
	read.KeepNull = nil
	if _, err := BuildDocumentCatalog(schema, []Document{write, read}, nil, nil); err == nil || !strings.Contains(err.Error(), "same output shape") {
		t.Fatalf("receipt wire mismatch error = %v", err)
	}
	if _, err := BuildDocumentCatalog(schema, []Document{write}, nil, nil); err == nil || !strings.Contains(err.Error(), "requires a fixed receipt read") {
		t.Fatalf("missing receipt read error = %v", err)
	}
}
