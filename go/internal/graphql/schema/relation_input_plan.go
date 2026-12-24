package schema

import (
	"fmt"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
)

// RelationInput is the client nested write surface of one GraphQL-visible
// relation field of an exposed model. FieldID identifies the field; Model,
// Field and Target are GraphQL names. CreateInput and UpdateInput are the
// conventional names of the field's relation input envelopes, which the
// schema contains only when CreateActions or UpdateActions is non-empty.
// Types lists every input type name the envelopes may reference, whether or
// not this schema renders it, so a previous schema can be joined to the field
// by exact type name.
type RelationInput struct {
	FieldID       ir.FieldID
	Model         string
	Field         string
	Target        string
	Level         ir.NestedWriteLevel
	CreateInput   string
	UpdateInput   string
	CreateActions []ir.RelationWriteAction
	UpdateActions []ir.RelationWriteAction
	Types         []string
}

// relationInputPlan is the rendered client surface of one relation field: the
// actions its create and update envelopes offer after the owner's client rule
// and the structural feasibility of the target.
type relationInputPlan struct {
	field    ir.FieldIR
	level    ir.NestedWriteLevel
	target   ir.ModelContractIR
	names    nestedInputNames
	prefix   string
	many     bool
	required bool
	create   []ir.RelationWriteAction
	update   []ir.RelationWriteAction
}

func (plan relationInputPlan) offers(actions []ir.RelationWriteAction, wanted ir.RelationWriteAction) bool {
	for _, action := range actions {
		if action == wanted {
			return true
		}
	}
	return false
}

// planRelationInput resolves the client surface of a relation field of model.
// A field whose rule allows no client action yields an empty plan. It fails
// when the relation or a writable relation's target is unavailable.
func planRelationInput(view modelView, field ir.FieldIR, models map[ir.ModelID]ir.ModelDeclIR, contracts map[ir.ModelID]ir.ModelContractIR) (relationInputPlan, error) {
	fieldContract, ok := fieldContractByID(view.contract, field.ID)
	if field.Relation == nil || !ok || ir.ModesGraphQLHidden(fieldContract.Modes) {
		return relationInputPlan{}, nil
	}
	createPermission := fieldContract.RelationWriteRule().Allowed(ir.AudienceClient, ir.ParentCreate)
	updatePermission := fieldContract.RelationWriteRule().Allowed(ir.AudienceClient, ir.ParentUpdate)
	relation := relationForField(field, view.relations)
	if relation == nil {
		return relationInputPlan{}, fmt.Errorf("GraphQL relation %s is absent", field.Relation.RelationID)
	}
	targetID := relation.TargetModel
	if field.Relation.Role == ir.RelationInverse {
		targetID = relation.SourceModel
	}
	targetModel, modelOK := models[targetID]
	targetContract, contractOK := contracts[targetID]
	if !modelOK || !contractOK || !targetContract.Exposed {
		if !createPermission.Any() && !updatePermission.Any() {
			return relationInputPlan{}, nil
		}
		return relationInputPlan{}, fmt.Errorf("GraphQL relation %s target model %s is unavailable", relation.ID, targetID)
	}
	names, err := relationNestedInputNames(view, field, targetContract)
	if err != nil {
		return relationInputPlan{}, err
	}
	required, err := ir.RelationRequired(field, view.model, models, view.relations)
	if err != nil {
		return relationInputPlan{}, fmt.Errorf("GraphQL %w", err)
	}
	plan := relationInputPlan{
		field: field, level: fieldContract.NestedWrites, target: targetContract, names: names,
		prefix:   view.contract.GraphQLName + exported(fieldContract.GraphQLName),
		many:     field.Relation.Kind == ir.RelationHasMany,
		required: required,
	}
	shape := relationTargetShape(field, targetModel, targetContract, names, view.relations)
	if !hookOwnedCreateRelation(field, view.model, view.contract, view.relations) {
		plan.create = permitted(shape.createActions(plan.many), createPermission)
	}
	if view.model.OptimisticConcurrency == nil {
		plan.update = permitted(shape.updateActions(plan.many, required, field.Relation.Role == ir.RelationInverse), updatePermission)
	}
	return plan, nil
}

func permitted(actions []ir.RelationWriteAction, permission ir.RelationWritePermission) []ir.RelationWriteAction {
	var result []ir.RelationWriteAction
	for _, action := range actions {
		if permission.Permits(action) {
			result = append(result, action)
		}
	}
	return result
}

func (plan relationInputPlan) carriesTargetInput() bool {
	for _, actions := range [][]ir.RelationWriteAction{plan.create, plan.update} {
		for _, action := range actions {
			switch action {
			case ir.RelationWriteCreate, ir.RelationWriteCreateMany, ir.RelationWriteConnectOrCreate, ir.RelationWriteUpdate, ir.RelationWriteUpdateMany, ir.RelationWriteUpsert:
				return true
			}
		}
	}
	return false
}

func (plan relationInputPlan) requiredInCreate() bool {
	return plan.required && !plan.many && plan.field.Relation.Role != ir.RelationInverse
}

func (plan relationInputPlan) report(view modelView) RelationInput {
	fieldContract, _ := fieldContractByID(view.contract, plan.field.ID)
	createInput, updateInput := plan.prefix+"CreateRelationInput", plan.prefix+"UpdateRelationInput"
	return RelationInput{
		FieldID: plan.field.ID, Model: view.contract.GraphQLName, Field: fieldContract.GraphQLName, Target: plan.target.GraphQLName,
		Level: plan.level, CreateInput: createInput, UpdateInput: updateInput,
		CreateActions: append([]ir.RelationWriteAction(nil), plan.create...),
		UpdateActions: append([]ir.RelationWriteAction(nil), plan.update...),
		Types:         append([]string{createInput, updateInput}, plan.names.all()...),
	}
}
