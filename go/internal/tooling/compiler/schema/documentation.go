package schema

import "github.com/eleven-am/golem/go/internal/compiler/ir"

// ModelDocumentation describes a model or field, with an empty Field for
// the model itself. It is separate from fingerprinted schema data.
type ModelDocumentation struct {
	PackagePath string
	Model       string
	Field       string
	Description string
	Span        ir.SourceSpan
}
