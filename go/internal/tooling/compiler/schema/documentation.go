package schema

import (
	"go/ast"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
)

// ModelDocumentation describes a model or field, with an empty Field for
// the model itself. It is separate from fingerprinted schema data.
type ModelDocumentation struct {
	PackagePath string
	Model       string
	Field       string
	Description string
	Span        ir.SourceSpan
}

// EnumDocumentation carries documentation for an enum and its members.
type EnumDocumentation struct {
	PackagePath string
	Enum        string
	Member      string
	Description string
	Span        ir.SourceSpan
}

func declarationDoc(spec, group *ast.CommentGroup, single bool) *ast.CommentGroup {
	if spec == nil && single {
		return group
	}
	return spec
}
