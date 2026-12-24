package schema

import (
	"github.com/eleven-am/golem/go/internal/compiler/ir"
)

type targetShape struct {
	create, update, updateMany bool
	versioned                  bool
	membershipNeedsExpectation bool
}

// relationTargetShape describes what the target of a relation can structurally
// accept. Membership operations write the relation's source-side foreign-key
// owner; from an inverse field that owner is the selected target row, and
// GraphQL cannot carry a separate concurrency expectation for it.
func relationTargetShape(field ir.FieldIR, target ir.ModelDeclIR, contract ir.ModelContractIR, names nestedInputNames, relations map[ir.RelationID]ir.RelationIR) targetShape {
	create, update, updateMany := modelInputCapabilitiesWithout(target, contract, names.excluded, relations)
	versioned := target.OptimisticConcurrency != nil
	return targetShape{
		create: create, update: update, updateMany: updateMany, versioned: versioned,
		membershipNeedsExpectation: field.Relation.Role == ir.RelationInverse && versioned,
	}
}

func (shape targetShape) createActions(many bool) []ir.RelationWriteAction {
	var actions []ir.RelationWriteAction
	if shape.create {
		actions = append(actions, ir.RelationWriteCreate)
		if many {
			actions = append(actions, ir.RelationWriteCreateMany)
		}
	}
	if !shape.membershipNeedsExpectation {
		actions = append(actions, ir.RelationWriteConnect)
		if shape.create {
			actions = append(actions, ir.RelationWriteConnectOrCreate)
		}
	}
	return actions
}

func (shape targetShape) updateActions(many, required, inverse bool) []ir.RelationWriteAction {
	existing := !shape.versioned
	membership := !shape.membershipNeedsExpectation
	if many {
		return feasible([]feasibleAction{
			{ir.RelationWriteCreate, shape.create},
			{ir.RelationWriteCreateMany, shape.create},
			{ir.RelationWriteConnect, membership},
			{ir.RelationWriteDisconnect, membership},
			{ir.RelationWriteSet, membership},
			{ir.RelationWriteDelete, existing},
			{ir.RelationWriteDeleteMany, existing},
			{ir.RelationWriteConnectOrCreate, shape.create && membership},
			{ir.RelationWriteUpdate, shape.update && existing},
			{ir.RelationWriteUpdateMany, shape.updateMany && existing},
			{ir.RelationWriteUpsert, shape.create && shape.update && existing},
		})
	}
	return feasible([]feasibleAction{
		{ir.RelationWriteCreate, shape.create},
		{ir.RelationWriteConnect, membership},
		{ir.RelationWriteConnectOrCreate, shape.create && membership},
		{ir.RelationWriteUpdate, shape.update && existing},
		{ir.RelationWriteUpsert, shape.create && shape.update && existing},
		{ir.RelationWriteDisconnect, !required && membership},
		{ir.RelationWriteDelete, (!required || inverse) && existing},
	})
}

type feasibleAction struct {
	action   ir.RelationWriteAction
	feasible bool
}

func feasible(candidates []feasibleAction) []ir.RelationWriteAction {
	var actions []ir.RelationWriteAction
	for _, candidate := range candidates {
		if candidate.feasible {
			actions = append(actions, candidate.action)
		}
	}
	return actions
}
