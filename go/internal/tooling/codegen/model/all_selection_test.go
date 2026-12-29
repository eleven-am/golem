package model

import (
	"bytes"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
)

func TestEmitAllSelectionSkipsIneligibleFields(t *testing.T) {
	compiled := socialCompilation()
	model, contract := compiled.Model.Models[0], compiled.Contract.Models[0]
	enum := scalarField(id(91), "Status", 4, ir.TypeEnum)
	enum.Kind = ir.FieldEnum
	list := scalarField(id(92), "Topics", 5, ir.TypeScalarList)
	list.Kind = ir.FieldScalarList
	internal := scalarField(id(93), "Notes", 6, ir.TypeString)
	secret := scalarField(id(94), "Secret", 7, ir.TypeString)
	model.Fields = append(model.Fields, enum, list, internal, secret)
	contract.Fields = append(contract.Fields,
		ir.FieldContractIR{FieldID: internal.ID, Modes: []ir.FieldMode{ir.ModeInternal}},
		ir.FieldContractIR{FieldID: secret.ID, Modes: []ir.FieldMode{ir.ModeWriteOnly}},
	)
	var source bytes.Buffer
	emitAllSelection(&source, model, contract, "golemGeneratedPostFields")
	const want = "return golem.GeneratedAllColumns[Post](fields.ID, fields.Title, fields.Status)"
	if got := source.String(); !strings.Contains(got, want) {
		t.Fatalf("generated All selection:\n%s\nwant %s", got, want)
	}
}
