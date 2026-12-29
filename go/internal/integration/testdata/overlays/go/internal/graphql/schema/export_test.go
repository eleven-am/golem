package schema

import "github.com/eleven-am/golem/go/internal/compiler/ir"

var (
	PreludeForTest           = prelude
	PruneUnreachableForTest  = pruneUnreachable
	ExportedForTest          = exported
	FieldContractByIDForTest = fieldContractByID
)

func AssembleSDLForTest(compilation ir.CompilationIR) (string, error) {
	sections, err := assemble(compilation, false)
	if err != nil {
		return "", err
	}
	return sections.sdl(), nil
}

func RenderModelRootsForTest(model ir.ModelDeclIR, contract ir.ModelContractIR) (string, string, string, error) {
	fields := make(map[ir.FieldID]ir.FieldContractIR, len(contract.Fields))
	for _, field := range contract.Fields {
		fields[field.FieldID] = field
	}
	view := modelView{model: model, contract: contract, fields: fields, relations: map[ir.RelationID]ir.RelationIR{}}
	return renderRoots([]modelView{view}, ir.CompilationIR{}, false)
}

func PlanRelationInputForTest(model ir.ModelDeclIR, contract ir.ModelContractIR, field ir.FieldIR, models map[ir.ModelID]ir.ModelDeclIR, contracts map[ir.ModelID]ir.ModelContractIR, relations map[ir.RelationID]ir.RelationIR) error {
	_, err := planRelationInput(modelView{model: model, contract: contract, relations: relations}, field, models, contracts)
	return err
}
