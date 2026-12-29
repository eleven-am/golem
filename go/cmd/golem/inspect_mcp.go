package main

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

func writeMCPInspection(stdout io.Writer, catalog []byte, name string) error {
	if name == "" {
		_, err := io.WriteString(stdout, strings.TrimRight(string(catalog), "\n")+"\n")
		return err
	}
	var inventory struct {
		FormatVersion uint16            `json:"formatVersion"`
		Tools         []json.RawMessage `json:"tools"`
	}
	if err := json.Unmarshal(catalog, &inventory); err != nil {
		return fmt.Errorf("read normalized MCP catalog: %w", err)
	}
	for _, raw := range inventory.Tools {
		var tool struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(raw, &tool); err != nil {
			return fmt.Errorf("read tool name from normalized MCP catalog: %w", err)
		}
		if name == tool.Name {
			return encodeJSON(stdout, struct {
				FormatVersion uint16          `json:"formatVersion"`
				Tool          json.RawMessage `json:"tool"`
			}{FormatVersion: inventory.FormatVersion, Tool: raw})
		}
	}
	return fmt.Errorf("MCP tool %q is not registered", name)
}
