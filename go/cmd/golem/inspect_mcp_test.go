package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestInspectMCPReadsNormalizedCatalog(t *testing.T) {
	catalog := []byte(`{"formatVersion":1,"tools":[{"name":"ReadNote","description":"Find <one> note.","operationDigest":"abc","inputSchema":{"type":"object"},"explain":{"source":"registered"}}]}` + "\n")
	var output bytes.Buffer
	if err := writeMCPInspection(&output, catalog, ""); err != nil || !bytes.Equal(output.Bytes(), catalog) {
		t.Fatalf("whole catalog = %s, %v", output.Bytes(), err)
	}
	output.Reset()
	if err := writeMCPInspection(&output, catalog, "ReadNote"); err != nil {
		t.Fatal(err)
	}
	var detail struct {
		FormatVersion int             `json:"formatVersion"`
		Tool          json.RawMessage `json:"tool"`
	}
	if err := json.Unmarshal(output.Bytes(), &detail); err != nil || detail.FormatVersion != 1 {
		t.Fatalf("detail = %s, %v", output.Bytes(), err)
	}
	for _, field := range []string{"operationDigest", "inputSchema", "explain", "Find <one> note."} {
		if !bytes.Contains(detail.Tool, []byte(field)) {
			t.Errorf("selected tool omitted %q: %s", field, detail.Tool)
		}
	}
	output.Reset()
	if err := writeMCPInspection(&output, catalog, "readnote"); err == nil || !strings.Contains(err.Error(), "not registered") || output.Len() != 0 {
		t.Fatalf("case-insensitive lookup produced %s, %v", output.Bytes(), err)
	}
}

func TestInspectMCPRejectsConflictingModesBeforeAnalysis(t *testing.T) {
	for _, test := range []struct {
		args []string
		want string
	}{
		{[]string{"--docs", "--mcp"}, "mutually exclusive"},
		{[]string{"--mcp", "--mcp-tool", "read_note"}, "mutually exclusive"},
		{[]string{"--docs", "--mcp-tool=read_note"}, "mutually exclusive"},
		{[]string{"--mcp-tool="}, "requires a registered tool name"},
	} {
		var stdout, stderr bytes.Buffer
		if code := runInspect(t.Context(), "", test.args, &stdout, &stderr); code != 2 || stdout.Len() != 0 || !strings.Contains(stderr.String(), test.want) {
			t.Errorf("inspect %v returned %d, stdout=%q stderr=%q", test.args, code, stdout.String(), stderr.String())
		}
	}
}
