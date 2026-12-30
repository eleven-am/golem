package catalog

import (
	"fmt"
	"strings"
)

// ToolMetadata holds the title and explicit hints authored for one tool.
type ToolMetadata struct {
	Title       string          `json:"title"`
	Annotations ToolAnnotations `json:"annotations"`
}

type ToolAnnotations struct {
	ReadOnlyHint    *bool `json:"readOnlyHint"`
	DestructiveHint *bool `json:"destructiveHint"`
	IdempotentHint  *bool `json:"idempotentHint"`
	OpenWorldHint   *bool `json:"openWorldHint"`
}

func (metadata *ToolMetadata) Validate(mutation bool) error {
	if metadata == nil || strings.TrimSpace(metadata.Title) == "" {
		return fmt.Errorf("MCPMetadata requires a nonblank Title")
	}
	hints := metadata.Annotations
	if hints.ReadOnlyHint == nil || hints.DestructiveHint == nil || hints.IdempotentHint == nil || hints.OpenWorldHint == nil {
		return fmt.Errorf("MCPMetadata requires explicit ReadOnlyHint, DestructiveHint, IdempotentHint and OpenWorldHint")
	}
	if mutation && *hints.ReadOnlyHint {
		return fmt.Errorf("an MCP mutation requires ReadOnlyHint: false")
	}
	return nil
}
