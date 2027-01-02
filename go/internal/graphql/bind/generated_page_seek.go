package bind

import (
	"bytes"
	"encoding/json"

	compilerir "github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/pagecontract"
	policyir "github.com/eleven-am/golem/go/internal/policy/ir"
	readir "github.com/eleven-am/golem/go/internal/read/ir"
)

// SeekGeneratedPage decodes every position with the corresponding order
// field's scalar type before constructing an exclusive value boundary.
func (b *Binder) SeekGeneratedPage(id compilerir.ModelID, page GeneratedPage, position json.RawMessage) (readir.Request, error) {
	var values []json.RawMessage
	orders := page.Request.OrderBy()
	if err := json.Unmarshal(position, &values); err != nil || len(values) != len(orders) {
		return readir.Request{}, pagecontract.ErrInvalidKeyset
	}
	model, contract, err := b.model(id)
	if err != nil {
		return readir.Request{}, err
	}
	byID := make(map[policyir.FieldID]compilerir.ScalarFieldIR)
	for _, field := range indexFields(model, contract) {
		if field.model.Scalar != nil && compilerir.ModesGraphQLReadable(field.contract.Modes) {
			id, err := policyFieldID(field.model.ID)
			if err != nil {
				return readir.Request{}, err
			}
			byID[id] = *field.model.Scalar
		}
	}
	state := inputState{binder: b}
	components := make([]policyir.Condition, 0, len(orders))
	for index, order := range orders {
		field, ok := byID[order.FieldID()]
		if !ok {
			return readir.Request{}, pagecontract.ErrInvalidKeyset
		}
		var value any
		decoder := json.NewDecoder(bytes.NewReader(values[index]))
		decoder.UseNumber()
		if err := decoder.Decode(&value); err != nil {
			return readir.Request{}, pagecontract.ErrInvalidKeyset
		}
		typ, err := bindType(field.Type, field.Nullable)
		if err != nil {
			return readir.Request{}, pagecontract.ErrInvalidKeyset
		}
		code, operand := policyir.OperatorIsNull, policyir.NoOperand()
		if value != nil {
			typed, err := state.value(field.Type, value)
			if err != nil {
				return readir.Request{}, pagecontract.ErrInvalidKeyset
			}
			operand, err = policyir.OneOperand(typed)
			if err != nil {
				return readir.Request{}, pagecontract.ErrInvalidKeyset
			}
			code = policyir.OperatorEqual
		} else if !field.Nullable {
			return readir.Request{}, pagecontract.ErrInvalidKeyset
		}
		condition, err := state.leafScalar(page.Request.ModelID(), order.FieldID(), typ, code, policyir.ComparisonSensitive, operand)
		if err != nil {
			return readir.Request{}, pagecontract.ErrInvalidKeyset
		}
		components = append(components, condition)
	}
	where, err := combine(page.Request.ModelID(), policyir.LogicalAnd, components)
	if err != nil {
		return readir.Request{}, pagecontract.ErrInvalidKeyset
	}
	seek, err := readir.NewSeek(where)
	if err != nil {
		return readir.Request{}, pagecontract.ErrInvalidKeyset
	}
	request := generatedPageReadInput(page.Request, orders, page.Request.Selection())
	request.Seek = &seek
	return readir.NewRequest(request)
}
