package compile

import (
	"slices"
	"testing"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
)

func TestValidateCompleteRejectsDataIncarnationProjectionDrift(t *testing.T) {
	compilation := ir.CompilationIR{Contract: ir.ContractIR{DataIncarnation: &ir.DataIncarnationContractIR{Kind: "provider", Version: 1}}}
	isIncarnationDiagnostic := func(diagnostic ir.Diagnostic) bool {
		return diagnostic.Code == "P12_DATA_INCARNATION_CONTRACT"
	}
	if diagnostics := validateComplete(compilation); !slices.ContainsFunc(diagnostics, isIncarnationDiagnostic) {
		t.Fatalf("missing data incarnation agreement diagnostic: %#v", diagnostics)
	}
	compilation.Contract.DataIncarnation = nil
	if diagnostics := validateComplete(compilation); slices.ContainsFunc(diagnostics, isIncarnationDiagnostic) {
		t.Fatalf("ordinary compilation incorrectly requires data incarnation: %#v", diagnostics)
	}
}
