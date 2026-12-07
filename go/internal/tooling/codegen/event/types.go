// Package event emits deterministic typed event values and event-schema
// registries for subscription-enabled models.
package event

import (
	"github.com/eleven-am/golem/go/internal/compiler/ir"
	modelcodegen "github.com/eleven-am/golem/go/internal/tooling/codegen/model"
)

const Filename = "zz_golem_events.gen.go"

type Request struct {
	Compilation       ir.CompilationIR
	Packages          []modelcodegen.PackageSpec
	GolemImportPath   string
	RuntimeImportPath string
	FinalStamp        modelcodegen.FinalStamp
}

type File struct {
	ImportPath  string
	PackageName string
	Path        string
	Source      []byte
}
