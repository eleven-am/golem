package mcp

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/eleven-am/golem/go/graphql"
)

func bindReceiptReads(tools []compiledTool) error {
	byName := make(map[string]*compiledTool, len(tools))
	for index := range tools {
		byName[tools[index].metadata.Name] = &tools[index]
	}
	for index := range tools {
		tool := &tools[index]
		lookup := tool.receiptLookup
		if lookup == nil {
			continue
		}
		read := byName[lookup.Tool]
		if read == nil || read.write || read.embeddedResourceMIME != "" {
			return fmt.Errorf("MCP write tool %q requires receipt read %q", tool.metadata.Name, lookup.Tool)
		}
		input := read.input.Schema()
		field := input.Properties[lookup.Argument]
		if len(input.Required) != 1 || input.Required[0] != lookup.Argument || field == nil || field.Type != "string" {
			return fmt.Errorf("invalid receipt argument for MCP tool %q", tool.metadata.Name)
		}
		tool.receiptRead = read
	}
	return nil
}

func readWriteReceipt[P any](ctx context.Context, config Config[P], principal P, tool compiledTool, receipt string) graphql.Response {
	read := tool.receiptRead
	if ctx.Err() != nil || read == nil || receipt == "" || !toolEligible(ctx, config, nil, principal, *read) {
		return graphql.Response{}
	}
	raw, _ := json.Marshal(map[string]string{tool.receiptLookup.Argument: receipt})
	input, err := toolInput(*read, raw)
	if err != nil {
		return graphql.Response{}
	}
	return config.Backend.ExecuteMCPTool(ctx, principal, read.metadata.Name, input)
}
