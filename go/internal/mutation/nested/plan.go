package nested

import (
	"errors"
	"sort"

	"github.com/eleven-am/golem/go/golem"
	compilerir "github.com/eleven-am/golem/go/internal/compiler/ir"
	mutationbind "github.com/eleven-am/golem/go/internal/mutation/bind"
	mutationfact "github.com/eleven-am/golem/go/internal/mutation/fact"
	mutationir "github.com/eleven-am/golem/go/internal/mutation/ir"
	mutationplan "github.com/eleven-am/golem/go/internal/mutation/plan"
	"github.com/eleven-am/golem/go/internal/policy/classify"
	policyir "github.com/eleven-am/golem/go/internal/policy/ir"
	"github.com/eleven-am/golem/go/internal/policy/normalize"
	"github.com/eleven-am/golem/go/internal/policy/resolve"
	"github.com/eleven-am/golem/go/internal/policy/schema"
)

func (builder *builder) updateNode(endpoint schema.RelationEndpoint, branch golem.FrozenNestedMutationBranch, branchKind mutationir.Branch, classifyTarget bool, depth uint16) (mutationir.NodeInput, error) {
	input, ok := branch.Input()
	if !ok {
		return mutationir.NodeInput{}, fail(CodeShape, branch.ModelID(), endpoint.FieldID(), "update branch has no input", nil)
	}
	boundInput, err := mutationbind.UpdateInputFromHook(input, builder.request.Registry, builder.entryHookAuthored(depth))
	if err != nil {
		return mutationir.NodeInput{}, fail(CodeBinding, branch.ModelID(), endpoint.FieldID(), "nested update input did not bind", err)
	}
	position, condition, err := builder.singlePosition(endpoint, branch)
	if err != nil {
		return mutationir.NodeInput{}, err
	}
	if condition != nil && classifyTarget {
		if err := builder.classify(*condition, classify.UseSelector, mutationir.Update, endpoint); err != nil {
			return mutationir.NodeInput{}, err
		}
	}
	node := builder.baseNode(mutationir.Update, policyir.ModelID(branch.ModelID()), endpoint.RelationID(), &position, branchKind)
	node.ScalarOperations = boundInput.Operations()
	children, childErr := builder.buildRelations(policyir.ModelID(branch.ModelID()), mutationir.Update, input.Relations(), depth+1)
	if childErr != nil {
		return mutationir.NodeInput{}, childErr
	}
	node.Children = children
	decorated, err := builder.decorate(node, condition)
	if err != nil {
		return mutationir.NodeInput{}, err
	}
	return builder.retainSource(decorated, endpoint, branch.Action(), branch), nil
}

func (builder *builder) updateManyNode(endpoint schema.RelationEndpoint, branch golem.FrozenNestedMutationBranch, depth uint16) (mutationir.NodeInput, error) {
	publicPredicate, predicateOK := branch.Predicate()
	input, inputOK := branch.Input()
	if !predicateOK || !inputOK {
		return mutationir.NodeInput{}, fail(CodeShape, branch.ModelID(), endpoint.FieldID(), "update-many predicate or input is absent", nil)
	}
	predicate, related, fields, err := builder.predicate(publicPredicate, branch.ModelID())
	if err != nil {
		return mutationir.NodeInput{}, bindFailure(err, branch.ModelID(), endpoint.FieldID(), "nested update-many predicate did not bind")
	}
	boundInput, err := mutationbind.UpdateManyInputFromHook(input, builder.request.Registry, builder.entryHookAuthored(depth))
	if err != nil {
		return mutationir.NodeInput{}, fail(CodeBinding, branch.ModelID(), endpoint.FieldID(), "nested update-many input did not bind", err)
	}
	if err := builder.classifyPosition(predicate, related, fields, classify.UseFilter, mutationir.UpdateMany, endpoint); err != nil {
		return mutationir.NodeInput{}, err
	}
	expansion, err := mutationir.NewExpansionRequirement(mutationir.ExpandRelatedPredicate, builder.request.MaxRows)
	if err != nil {
		return mutationir.NodeInput{}, fail(CodeIR, endpoint.ModelID(), endpoint.FieldID(), "update-many expansion is invalid", err)
	}
	position, err := mutationir.NewRelationPosition(mutationir.RelationPositionInput{ParentModel: policyir.ModelID(endpoint.ModelID()), Field: policyir.FieldID(endpoint.FieldID()), Relation: policyir.RelationID(endpoint.RelationID()), TargetModel: policyir.ModelID(endpoint.TargetModelID()), Kind: mutationir.PositionRelatedPredicate, Predicate: &predicate, Expansion: &expansion})
	if err != nil {
		return mutationir.NodeInput{}, fail(CodeIR, endpoint.ModelID(), endpoint.FieldID(), "update-many relation position is invalid", err)
	}
	node := builder.baseNode(mutationir.UpdateMany, policyir.ModelID(branch.ModelID()), endpoint.RelationID(), &position, mutationir.MainBranch)
	node.ScalarOperations = boundInput.Operations()
	children, childErr := builder.buildRelations(policyir.ModelID(branch.ModelID()), mutationir.UpdateMany, input.Relations(), depth+1)
	if childErr != nil {
		return mutationir.NodeInput{}, childErr
	}
	node.Children = children
	decorated, err := builder.decorateFields(node, &predicate, fields)
	if err != nil {
		return mutationir.NodeInput{}, err
	}
	return builder.retainSource(decorated, endpoint, branch.Action(), branch), nil
}

func (builder *builder) deleteNode(endpoint schema.RelationEndpoint, branch golem.FrozenNestedMutationBranch, branchKind mutationir.Branch) (mutationir.NodeInput, error) {
	position, condition, err := builder.singlePosition(endpoint, branch)
	if err != nil {
		return mutationir.NodeInput{}, err
	}
	if condition != nil {
		if err := builder.classify(*condition, classify.UseSelector, mutationir.Delete, endpoint); err != nil {
			return mutationir.NodeInput{}, err
		}
	}
	node := builder.baseNode(mutationir.Delete, policyir.ModelID(branch.ModelID()), endpoint.RelationID(), &position, branchKind)
	decorated, err := builder.decorate(node, condition)
	if err != nil {
		return mutationir.NodeInput{}, err
	}
	return builder.retainSource(decorated, endpoint, branch.Action(), branch), nil
}

func (builder *builder) deleteManyNode(endpoint schema.RelationEndpoint, branch golem.FrozenNestedMutationBranch) (mutationir.NodeInput, error) {
	public, ok := branch.Predicate()
	if !ok {
		return mutationir.NodeInput{}, fail(CodeShape, branch.ModelID(), endpoint.FieldID(), "delete-many predicate is absent", nil)
	}
	predicate, related, fields, err := builder.predicate(public, branch.ModelID())
	if err != nil {
		return mutationir.NodeInput{}, bindFailure(err, branch.ModelID(), endpoint.FieldID(), "nested delete-many predicate did not bind")
	}
	if err := builder.classifyPosition(predicate, related, fields, classify.UseFilter, mutationir.DeleteMany, endpoint); err != nil {
		return mutationir.NodeInput{}, err
	}
	expansion, err := mutationir.NewExpansionRequirement(mutationir.ExpandRelatedPredicate, builder.request.MaxRows)
	if err != nil {
		return mutationir.NodeInput{}, fail(CodeIR, endpoint.ModelID(), endpoint.FieldID(), "delete-many expansion is invalid", err)
	}
	position, err := mutationir.NewRelationPosition(mutationir.RelationPositionInput{ParentModel: policyir.ModelID(endpoint.ModelID()), Field: policyir.FieldID(endpoint.FieldID()), Relation: policyir.RelationID(endpoint.RelationID()), TargetModel: policyir.ModelID(endpoint.TargetModelID()), Kind: mutationir.PositionRelatedPredicate, Predicate: &predicate, Expansion: &expansion})
	if err != nil {
		return mutationir.NodeInput{}, fail(CodeIR, endpoint.ModelID(), endpoint.FieldID(), "delete-many relation position is invalid", err)
	}
	node := builder.baseNode(mutationir.DeleteMany, policyir.ModelID(branch.ModelID()), endpoint.RelationID(), &position, mutationir.MainBranch)
	decorated, err := builder.decorateFields(node, &predicate, fields)
	if err != nil {
		return mutationir.NodeInput{}, err
	}
	return builder.retainSource(decorated, endpoint, branch.Action(), branch), nil
}

func (builder *builder) connectOrCreateNode(endpoint schema.RelationEndpoint, branches []golem.FrozenNestedMutationBranch, depth uint16, sourceDependency bool) ([]mutationir.NodeInput, error) {
	connect, create := branches[0], branches[1]
	if connect.Branch() != golem.MutationRelationConnectOrCreateConnectBranch {
		connect, create = create, connect
	}
	public, ok := connect.Target()
	if !ok {
		return nil, fail(CodeShape, endpoint.ModelID(), endpoint.FieldID(), "connect-or-create target is absent", nil)
	}
	bound, err := builder.target(public, endpoint.TargetModelID())
	if err != nil {
		return nil, bindFailure(err, endpoint.TargetModelID(), endpoint.FieldID(), "connect-or-create target did not bind")
	}
	condition := completeTargetCondition(bound)
	if err := builder.classify(condition, classify.UseSelector, mutationir.ConnectOrCreate, endpoint); err != nil {
		return nil, err
	}
	target := bound.Target()
	position, err := mutationir.NewRelationPosition(mutationir.RelationPositionInput{ParentModel: policyir.ModelID(endpoint.ModelID()), Field: policyir.FieldID(endpoint.FieldID()), Relation: policyir.RelationID(endpoint.RelationID()), TargetModel: policyir.ModelID(endpoint.TargetModelID()), Kind: mutationir.PositionRelatedTarget, Target: &target})
	if err != nil {
		return nil, fail(CodeIR, endpoint.ModelID(), endpoint.FieldID(), "connect-or-create relation position is invalid", err)
	}
	wrapper, err := builder.decorateAs(builder.baseNode(mutationir.ConnectOrCreate, policyir.ModelID(endpoint.TargetModelID()), endpoint.RelationID(), &position, mutationir.MainBranch), &condition, endpoint.Role() == compilerir.RelationSource)
	if err != nil {
		return nil, err
	}
	connectNode, err := builder.decorateMembership(builder.baseNode(mutationir.Connect, policyir.ModelID(endpoint.TargetModelID()), golem.RelationID{}, &position, mutationir.ConnectOrCreateConnectBranch), &condition, endpoint)
	if err != nil {
		return nil, err
	}
	connectNode = builder.retainSource(connectNode, endpoint, connect.Action(), connect)
	builder.branches++
	createNode, err := builder.createNode(endpoint, create, mutationir.ConnectOrCreateCreateBranch, depth, sourceDependency)
	builder.branches--
	if err != nil {
		return nil, err
	}
	createNode.Relation = policyir.RelationID{}
	if endpoint.Role() == compilerir.RelationSource {
		probeNode, probeErr := builder.decorate(builder.baseNode(mutationir.BranchProbe, policyir.ModelID(endpoint.TargetModelID()), golem.RelationID{}, &position, mutationir.ConnectOrCreateConnectBranch), &condition)
		if probeErr != nil {
			return nil, probeErr
		}
		if sourceDependency {
			probeNode.BeforeParent = true
			probeNode = builder.retainSource(probeNode, endpoint, connect.Action(), connect)
			wrapper.BeforeParent = true
			wrapper.Children = []mutationir.NodeInput{probeNode, createNode}
			return []mutationir.NodeInput{wrapper}, nil
		}
		branchPosition, branchErr := mutationir.NewRelationPosition(mutationir.RelationPositionInput{
			ParentModel: policyir.ModelID(endpoint.ModelID()), Field: policyir.FieldID(endpoint.FieldID()), Relation: policyir.RelationID(endpoint.RelationID()),
			TargetModel: policyir.ModelID(endpoint.TargetModelID()), Kind: mutationir.PositionBranchResult,
		})
		if branchErr != nil {
			return nil, fail(CodeIR, endpoint.ModelID(), endpoint.FieldID(), "connect-or-create owner effect position is invalid", branchErr)
		}
		ownerEffect := builder.baseNode(mutationir.Connect, policyir.ModelID(endpoint.ModelID()), endpoint.RelationID(), &branchPosition, mutationir.MainBranch)
		ownerEffect, err = builder.decorateMembership(ownerEffect, nil, endpoint)
		if err != nil {
			return nil, err
		}
		// The selected branch result completes the already-running owner
		// mutation and must not become a duplicate logical owner update.
		ownerEffect.Hooks = nil
		ownerEffect.Fact = mutationir.FactRequirement{}
		connectEffect := builder.retainSource(ownerEffect, endpoint, connect.Action(), connect)
		createEffect := builder.retainSource(ownerEffect, endpoint, create.Action(), create)
		probeNode.Children = append(probeNode.Children, connectEffect)
		createNode.Children = append(createNode.Children, createEffect)
		wrapper.Children = []mutationir.NodeInput{probeNode, createNode}
		return []mutationir.NodeInput{wrapper}, nil
	}
	wrapper.Children = []mutationir.NodeInput{connectNode, createNode}
	return []mutationir.NodeInput{wrapper}, nil
}

func (builder *builder) upsertNode(endpoint schema.RelationEndpoint, branches []golem.FrozenNestedMutationBranch, depth uint16) ([]mutationir.NodeInput, error) {
	create, update := branches[0], branches[1]
	if create.Branch() != golem.MutationRelationUpsertCreateBranch {
		create, update = update, create
	}
	position, condition, err := builder.singlePosition(endpoint, update)
	if err != nil {
		return nil, err
	}
	if condition != nil {
		if err := builder.classify(*condition, classify.UseSelector, mutationir.Upsert, endpoint); err != nil {
			return nil, err
		}
	}
	wrapper, err := builder.decorate(builder.baseNode(mutationir.Upsert, policyir.ModelID(endpoint.TargetModelID()), endpoint.RelationID(), &position, mutationir.MainBranch), condition)
	if err != nil {
		return nil, err
	}
	builder.branches++
	createNode, err := builder.createNode(endpoint, create, mutationir.UpsertCreateBranch, depth, false)
	builder.branches--
	if err != nil {
		return nil, err
	}
	createNode.Relation = policyir.RelationID{}
	updateNode, err := builder.updateNode(endpoint, update, mutationir.UpsertUpdateBranch, false, depth)
	if err != nil {
		return nil, err
	}
	updateNode.Relation = policyir.RelationID{}
	wrapper.Children = []mutationir.NodeInput{createNode, updateNode}
	return []mutationir.NodeInput{wrapper}, nil
}

func (builder *builder) singlePosition(endpoint schema.RelationEndpoint, branch golem.FrozenNestedMutationBranch) (mutationir.RelationPosition, *policyir.Condition, error) {
	input := mutationir.RelationPositionInput{ParentModel: policyir.ModelID(endpoint.ModelID()), Field: policyir.FieldID(endpoint.FieldID()), Relation: policyir.RelationID(endpoint.RelationID()), TargetModel: policyir.ModelID(endpoint.TargetModelID())}
	if public, ok := branch.Target(); ok {
		bound, err := builder.target(public, endpoint.TargetModelID())
		if err != nil {
			return mutationir.RelationPosition{}, nil, bindFailure(err, endpoint.TargetModelID(), endpoint.FieldID(), "nested target did not bind")
		}
		target := bound.Target()
		input.Kind, input.Target = mutationir.PositionRelatedTarget, &target
		condition := completeTargetCondition(bound)
		position, positionErr := mutationir.NewRelationPosition(input)
		return position, &condition, positionErr
	}
	expansion, expansionErr := mutationir.NewExpansionRequirement(mutationir.ExpandCurrentToOne, 1)
	if expansionErr != nil {
		return mutationir.RelationPosition{}, nil, fail(CodeIR, endpoint.ModelID(), endpoint.FieldID(), "current relation expansion is invalid", expansionErr)
	}
	input.Kind, input.Expansion = mutationir.PositionCurrentToOne, &expansion
	position, err := mutationir.NewRelationPosition(input)
	return position, nil, err
}

func (builder *builder) decorate(node mutationir.NodeInput, position *policyir.Condition) (mutationir.NodeInput, error) {
	return builder.decorateAs(node, position, node.Operation == mutationir.BranchProbe)
}

func (builder *builder) decorateFields(node mutationir.NodeInput, position *policyir.Condition, fields []policyir.FieldID) (mutationir.NodeInput, error) {
	return builder.decorateWith(node, position, fields, node.Operation == mutationir.BranchProbe)
}

func (builder *builder) decorateAs(node mutationir.NodeInput, position *policyir.Condition, readReach bool) (mutationir.NodeInput, error) {
	return builder.decorateWith(node, position, positionFields(position), readReach)
}

func (builder *builder) decorateWith(node mutationir.NodeInput, position *policyir.Condition, fields []policyir.FieldID, readReach bool) (mutationir.NodeInput, error) {
	model, modelOK := builder.request.Registry.Model(golem.ModelID(node.Model))
	if !modelOK {
		return mutationir.NodeInput{}, fail(CodeIR, golem.ModelID(node.Model), golem.FieldID{}, "nested model is absent", nil)
	}
	if err := builder.refuseSystemOwnedWrites(node); err != nil {
		return mutationir.NodeInput{}, err
	}
	primary := make([]policyir.FieldID, len(model.PrimaryKey()))
	for index, field := range model.PrimaryKey() {
		primary[index] = policyir.FieldID(field)
	}
	if model.SubscriptionsEnabled() {
		var action mutationir.FactAction
		var before, after []policyir.FieldID
		switch node.Operation {
		case mutationir.Create:
			action, after = mutationir.FactCreated, primary
		case mutationir.Update, mutationir.UpdateMany, mutationir.Connect, mutationir.Disconnect, mutationir.SetRelation:
			action, before, after = mutationir.FactUpdated, primary, primary
		case mutationir.Delete, mutationir.DeleteMany:
			action, before = mutationir.FactDeleted, primary
		}
		if action != 0 {
			fingerprint, publicSnapshot, schemaOK := model.EventSchema()
			if !schemaOK {
				return mutationir.NodeInput{}, fail(CodeIR, golem.ModelID(node.Model), golem.FieldID{}, "subscription-enabled nested model has no normalized event schema", nil)
			}
			eventDigest, schemaErr := mutationfact.ParseEventSchemaFingerprint(fingerprint)
			if schemaErr != nil {
				return mutationir.NodeInput{}, fail(CodeIR, golem.ModelID(node.Model), golem.FieldID{}, "nested event schema is invalid", schemaErr)
			}
			eventSchema := [32]byte(eventDigest)
			snapshot := make([]policyir.FieldID, len(publicSnapshot))
			for index, field := range publicSnapshot {
				snapshot[index] = policyir.FieldID(field)
			}
			var fact mutationir.FactRequirement
			var factErr error
			if action == mutationir.FactDeleted || action == mutationir.FactUpdated {
				state := mutationir.DeleteSnapshotUnverifiable
				if snapshot != nil {
					state = mutationir.DeleteSnapshotStoredScalars
				}
				if action == mutationir.FactDeleted {
					fact, factErr = mutationir.NewDeleteFactRequirement(before, state, snapshot)
				} else {
					fact, factErr = mutationir.NewUpdateFactRequirement(before, after, state, snapshot)
				}
			} else {
				fact, factErr = mutationir.NewFactRequirement(action, before, after, nil)
			}
			if factErr != nil {
				return mutationir.NodeInput{}, fail(CodeIR, golem.ModelID(node.Model), golem.FieldID{}, "nested fact requirement is invalid", factErr)
			}
			if eventSchema != ([32]byte{}) {
				fact, factErr = fact.WithEventSchema(eventSchema)
				if factErr != nil {
					return mutationir.NodeInput{}, fail(CodeIR, golem.ModelID(node.Model), golem.FieldID{}, "nested event schema is invalid", factErr)
				}
			}
			node.Fact = fact
		}
	}
	if builder.request.Stance == mutationir.System {
		return builder.finalizeImages(node)
	}
	_, ok := builder.request.Policies.Policy(node.Model)
	if !ok {
		return mutationir.NodeInput{}, fail(CodePolicy, golem.ModelID(node.Model), golem.FieldID{}, "nested model policy is absent", mutationplan.PolicyAbsence(builder.request.Policies, node.Model))
	}
	action := actionFor(node.Operation)
	if readReach {
		action = policyir.ActionRead
	}
	granted, err := mutationplan.RowConstraint(builder.request.Policies, action, node.Model)
	if err != nil {
		return mutationir.NodeInput{}, fail(CodePolicy, golem.ModelID(node.Model), golem.FieldID{}, "nested row constraint could not resolve", err)
	}
	if !readReach {
		mutationplan.RecordGrant(builder.request.Policies, node.Model, action, nil)
	}
	if existingWrite(node.Operation) && !readReach || node.Operation == mutationir.Create && builder.branches == 0 {
		if err := grantGate(granted, action, node.Model); err != nil {
			return mutationir.NodeInput{}, err
		}
	}
	row, err := mutationplan.RowReach(builder.request.Policies, node.Model, action, builder.request.ReadRelationDepth)
	if err != nil {
		return mutationir.NodeInput{}, fail(CodePolicy, golem.ModelID(node.Model), golem.FieldID{}, "nested row constraint read reach could not resolve", err)
	}
	if node.Operation == mutationir.Create || node.Operation == mutationir.Update || node.Operation == mutationir.UpdateMany || node.Operation == mutationir.Connect || node.Operation == mutationir.Disconnect || node.Operation == mutationir.SetRelation {
		value := row
		node.RowPostcondition = &value
	}
	if node.Operation == mutationir.Create || node.Operation == mutationir.Update || node.Operation == mutationir.UpdateMany {
		reference, referenceErr := mutationplan.ReferenceCondition(builder.request.Registry, builder.request.Policies, node.Model, node.ScalarOperations, builder.request.ReadRelationDepth)
		if referenceErr != nil {
			return mutationir.NodeInput{}, fail(CodePolicy, golem.ModelID(node.Model), golem.FieldID{}, "nested foreign key read reach could not resolve", referenceErr)
		}
		node.ReferenceCondition = reference
	}
	if existing(node.Operation) {
		complete, completeErr := builder.existingConstraint(node.Model, action, granted, position, fields)
		if completeErr != nil {
			return mutationir.NodeInput{}, fail(CodePolicy, golem.ModelID(node.Model), golem.FieldID{}, "nested selecting condition could not combine", completeErr)
		}
		selection, selectionErr := mutationir.NewSelectionRequirement(action, complete)
		if selectionErr != nil {
			return mutationir.NodeInput{}, fail(CodeIR, golem.ModelID(node.Model), golem.FieldID{}, "nested selection requirement is invalid", selectionErr)
		}
		node.Selection = &selection
	}
	for _, operation := range node.ScalarOperations {
		if operation.HookAuthored() {
			continue
		}
		condition, conditionErr := mutationplan.FieldCondition(builder.request.Policies, action, node.Model, operation.FieldID())
		fieldID := operation.FieldID()
		mutationplan.RecordGrant(builder.request.Policies, node.Model, action, &fieldID)
		if conditionErr != nil {
			return mutationir.NodeInput{}, fail(CodePolicy, golem.ModelID(node.Model), golem.FieldID(operation.FieldID()), "nested field condition could not resolve", conditionErr)
		}
		condition, conditionErr = mutationplan.FieldReach(builder.request.Policies, node.Model, action, fieldID, builder.request.ReadRelationDepth)
		if conditionErr != nil {
			return mutationir.NodeInput{}, fail(CodePolicy, golem.ModelID(node.Model), golem.FieldID(operation.FieldID()), "nested field condition read reach could not resolve", conditionErr)
		}
		authorization, authorizationErr := mutationir.NewFieldAuthorization(operation.FieldID(), condition)
		if authorizationErr != nil {
			return mutationir.NodeInput{}, fail(CodeIR, golem.ModelID(node.Model), golem.FieldID(operation.FieldID()), "nested field authorization is invalid", authorizationErr)
		}
		node.FieldConditions = append(node.FieldConditions, authorization)
	}
	hooks, hookErr := builder.hooksFor(node.Operation, node.Model)
	if hookErr != nil {
		return mutationir.NodeInput{}, hookErr
	}
	node.Hooks = hooks
	return builder.finalizeImages(node)
}

func (builder *builder) refuseSystemOwnedWrites(node mutationir.NodeInput) error {
	if builder.request.Stance != mutationir.Caller {
		return nil
	}
	for _, operation := range node.ScalarOperations {
		if operation.RuntimeOwned() {
			continue
		}
		field, ok := builder.request.Registry.Field(golem.ModelID(node.Model), golem.FieldID(operation.FieldID()))
		if !ok || operation.HookAuthored() {
			continue
		}
		if compilerir.HasMode(field.Modes(), compilerir.ModeSystem) {
			return fail(CodeExposure, golem.ModelID(node.Model), golem.FieldID(operation.FieldID()), "system field is not caller writable", nil)
		}
	}
	return nil
}

func (builder *builder) decorateMembership(node mutationir.NodeInput, position *policyir.Condition, endpoint schema.RelationEndpoint) (mutationir.NodeInput, error) {
	decorated, err := builder.decorate(node, position)
	if err != nil || builder.request.Stance == mutationir.System {
		return decorated, err
	}
	return builder.decorateOwnedFields(decorated, membershipOwnedFields(endpoint), policyir.ActionUpdate, endpoint.FieldID())
}

func (builder *builder) decorateOwnedFields(node mutationir.NodeInput, fields []policyir.FieldID, action policyir.Action, relationField golem.FieldID) (mutationir.NodeInput, error) {
	if builder.request.Stance == mutationir.System || len(fields) == 0 {
		return node, nil
	}
	_, ok := builder.request.Policies.Policy(node.Model)
	if !ok {
		return mutationir.NodeInput{}, fail(CodePolicy, golem.ModelID(node.Model), relationField, "runtime-owned field policy is absent", mutationplan.PolicyAbsence(builder.request.Policies, node.Model))
	}
	for _, field := range fields {
		condition, conditionErr := mutationplan.FieldCondition(builder.request.Policies, action, node.Model, field)
		if conditionErr != nil {
			return mutationir.NodeInput{}, fail(CodePolicy, golem.ModelID(node.Model), golem.FieldID(field), "runtime-owned field condition could not resolve", conditionErr)
		}
		recorded := field
		mutationplan.RecordGrant(builder.request.Policies, node.Model, action, &recorded)
		condition, conditionErr = mutationplan.FieldReach(builder.request.Policies, node.Model, action, field, builder.request.ReadRelationDepth)
		if conditionErr != nil {
			return mutationir.NodeInput{}, fail(CodePolicy, golem.ModelID(node.Model), golem.FieldID(field), "runtime-owned field condition read reach could not resolve", conditionErr)
		}
		authorization, authorizationErr := mutationir.NewFieldAuthorization(field, condition)
		if authorizationErr != nil {
			return mutationir.NodeInput{}, fail(CodeIR, golem.ModelID(node.Model), golem.FieldID(field), "runtime-owned field authorization is invalid", authorizationErr)
		}
		node.FieldConditions = append(node.FieldConditions, authorization)
	}
	return builder.finalizeImages(node)
}

func (builder *builder) hooksFor(operation mutationir.Operation, model policyir.ModelID) ([]mutationir.HookRequirement, error) {
	if builder.request.Stance == mutationir.System || builder.request.HookInventory == nil {
		return nil, nil
	}
	inventory := builder.request.HookInventory(model)
	var phases []mutationir.HookPhase
	var hookOperation mutationir.HookOperation
	switch operation {
	case mutationir.Create:
		phases, hookOperation = inventory.Create, mutationir.HookCreate
	case mutationir.Update, mutationir.Connect, mutationir.Disconnect, mutationir.SetRelation:
		phases, hookOperation = inventory.Update, mutationir.HookUpdate
	case mutationir.Delete:
		phases, hookOperation = inventory.Delete, mutationir.HookDelete
	case mutationir.UpdateMany:
		phases, hookOperation = inventory.UpdateMany, mutationir.HookUpdateMany
	case mutationir.DeleteMany:
		phases, hookOperation = inventory.DeleteMany, mutationir.HookDeleteMany
	default:
		return nil, nil
	}
	ordered := append([]mutationir.HookPhase(nil), phases...)
	sort.SliceStable(ordered, func(i, j int) bool { return ordered[i] < ordered[j] })
	result := make([]mutationir.HookRequirement, 0, len(ordered))
	for index, phase := range ordered {
		if index != 0 && ordered[index-1] == phase {
			continue
		}
		requirement, err := mutationir.NewHookRequirement(phase, hookOperation)
		if err != nil {
			return nil, fail(CodeIR, golem.ModelID(model), golem.FieldID{}, "nested hook inventory is invalid", err)
		}
		result = append(result, requirement)
	}
	return result, nil
}

func (builder *builder) finalizeImages(node mutationir.NodeInput) (mutationir.NodeInput, error) {
	before, after, err := mutationplan.DeriveNodeImages(mutationplan.NodeImageRequest{
		Registry: builder.request.Registry, Node: node, PrivateDeleteSnapshot: node.Fact.PrivateDeleteSnapshot(),
		DependencyEvidence: builder.request.DependencyEvidence,
	})
	if err != nil {
		return mutationir.NodeInput{}, fail(CodeIR, golem.ModelID(node.Model), golem.FieldID{}, "nested image requirements are invalid", err)
	}
	node.Before, node.After = before, after
	return node, nil
}

func (builder *builder) classify(condition policyir.Condition, use classify.UseKind, operation mutationir.Operation, endpoint schema.RelationEndpoint) error {
	action := actionFor(operation)
	if endpoint.Role() == compilerir.RelationSource && (operation == mutationir.Connect || operation == mutationir.Disconnect || operation == mutationir.ConnectOrCreate) {
		action = policyir.ActionRead
	}
	if err := builder.classifyOne(condition, directFields(condition), use, operation, action, endpoint); err != nil {
		return err
	}
	return builder.classifyRelatedChildren(condition, operation, endpoint)
}

func (builder *builder) classifyPosition(condition, related policyir.Condition, fields []policyir.FieldID, use classify.UseKind, operation mutationir.Operation, endpoint schema.RelationEndpoint) error {
	if err := builder.classifyOne(condition, fields, use, operation, actionFor(operation), endpoint); err != nil {
		return err
	}
	return builder.classifyRelatedChildren(related, operation, endpoint)
}

func (builder *builder) classifyOne(condition policyir.Condition, fields []policyir.FieldID, use classify.UseKind, operation mutationir.Operation, selectingAction policyir.Action, endpoint schema.RelationEndpoint) error {
	builder.audits = append(builder.audits, PositionAudit{parent: policyir.ModelID(endpoint.ModelID()), field: policyir.FieldID(endpoint.FieldID()), model: condition.ModelID(), action: operation, use: use, fields: fields})
	if builder.request.Stance == mutationir.System || len(fields) == 0 {
		return nil
	}
	policy, ok := builder.request.Policies.Policy(condition.ModelID())
	if !ok {
		return fail(CodePolicy, golem.ModelID(condition.ModelID()), endpoint.FieldID(), "position model policy is absent", mutationplan.PolicyAbsence(builder.request.Policies, condition.ModelID()))
	}
	row, err := mutationplan.RowConstraint(builder.request.Policies, selectingAction, condition.ModelID())
	if err != nil {
		return fail(CodePolicy, golem.ModelID(condition.ModelID()), endpoint.FieldID(), "position action constraint could not resolve", err)
	}
	mutationplan.RecordGrant(builder.request.Policies, condition.ModelID(), selectingAction, nil)
	if existingWrite(operation) && selectingAction != policyir.ActionRead {
		if err := grantGate(row, selectingAction, condition.ModelID()); err != nil {
			return err
		}
	}
	complete, err := mutationplan.ExistingActionConstraint(builder.request.Policies, condition.ModelID(), selectingAction, fields, builder.request.ReadRelationDepth, condition)
	if err != nil {
		return fail(CodePolicy, golem.ModelID(condition.ModelID()), endpoint.FieldID(), "position constraint could not combine", err)
	}
	request, err := classify.NewRequestWithReach(builder.request.Registry, policy, condition.ModelID(), fields, use, selectingAction, complete, mutationplan.WriteLens(builder.request.Policies, condition.ModelID(), builder.request.ReadRelationDepth))
	if err != nil {
		return failReason(CodeClassification, golem.ReasonAuthorizationUnproven, golem.ModelID(condition.ModelID()), endpoint.FieldID(), "position classification request is invalid", err)
	}
	classifier := builder.request.Classifier
	if classifier == nil {
		classifier = defaultClassifier{}
	}
	result, err := classifier.Fields(request)
	if err != nil {
		return failReason(CodeClassification, golem.ReasonAuthorizationUnproven, golem.ModelID(condition.ModelID()), endpoint.FieldID(), "position classification failed", err)
	}
	for _, field := range fields {
		value, present := result.Field(field)
		if !present || value.Access() == classify.AccessNever || value.Access() == classify.AccessConditional && !value.DischargedByConstraint() {
			return failReason(CodeClassification, golem.ReasonAuthorizationUnproven, golem.ModelID(condition.ModelID()), golem.FieldID(field), "nested position is not readable over its complete selecting reach", nil)
		}
	}
	return nil
}

func (builder *builder) classifyRelatedChildren(condition policyir.Condition, operation mutationir.Operation, endpoint schema.RelationEndpoint) error {
	switch condition.Kind() {
	case policyir.ConditionLogical:
		_, children, _ := condition.Logical()
		for _, child := range children {
			if err := builder.classifyRelatedChildren(child, operation, endpoint); err != nil {
				return err
			}
		}
	case policyir.ConditionRelation:
		_, _, _, _, child, _ := condition.Relation()
		if child != nil {
			if err := builder.classifyOne(*child, directFields(*child), classify.UseFilter, operation, policyir.ActionRead, endpoint); err != nil {
				return err
			}
			return builder.classifyRelatedChildren(*child, operation, endpoint)
		}
	}
	return nil
}

func completeTargetCondition(bound mutationbind.BoundTarget) policyir.Condition {
	selector := bound.SelectorPredicate()
	target := bound.Target()
	if guard, ok := target.Guard(); ok {
		combined, err := conjoin(selector.ModelID(), selector, guard)
		if err == nil {
			return combined
		}
	}
	return selector
}

func directFields(condition policyir.Condition) []policyir.FieldID {
	seen := map[policyir.FieldID]struct{}{}
	var result []policyir.FieldID
	var walk func(policyir.Condition)
	walk = func(current policyir.Condition) {
		switch current.Kind() {
		case policyir.ConditionLogical:
			_, children, _ := current.Logical()
			for _, child := range children {
				walk(child)
			}
		case policyir.ConditionScalar, policyir.ConditionList, policyir.ConditionJSON:
			field, _ := current.Field()
			if _, ok := seen[field]; !ok {
				seen[field] = struct{}{}
				result = append(result, field)
			}
		case policyir.ConditionRelation:
			field, _, _, _, _, _ := current.Relation()
			if _, ok := seen[field]; !ok {
				seen[field] = struct{}{}
				result = append(result, field)
			}
		}
	}
	walk(condition)
	return result
}

func conjoin(model policyir.ModelID, conditions ...policyir.Condition) (policyir.Condition, error) {
	if len(conditions) == 1 {
		return normalize.Condition(conditions[0])
	}
	value, err := policyir.NewLogical(model, policyir.LogicalAnd, conditions)
	if err != nil {
		return policyir.Condition{}, err
	}
	return normalize.Condition(value)
}

func actionFor(operation mutationir.Operation) policyir.Action {
	if operation == mutationir.Create {
		return policyir.ActionCreate
	}
	if operation == mutationir.Delete || operation == mutationir.DeleteMany {
		return policyir.ActionDelete
	}
	return policyir.ActionUpdate
}
func existingWrite(operation mutationir.Operation) bool {
	switch operation {
	case mutationir.Update, mutationir.Delete, mutationir.Upsert, mutationir.UpdateMany, mutationir.DeleteMany:
		return true
	default:
		return false
	}
}

func CreateGranted(node mutationir.Node) error {
	if node.Operation() != mutationir.Create {
		return nil
	}
	row, present := node.RowPostcondition()
	if !present {
		return nil
	}
	return grantGate(row, policyir.ActionCreate, node.ModelID())
}

func grantGate(row policyir.Condition, action policyir.Action, model policyir.ModelID) error {
	allowed, err := resolve.ActionAllowed(row)
	if err != nil || !allowed {
		return &Error{Code: CodePolicy, Reason: golem.ReasonNotGranted, Model: golem.ModelID(model), Detail: mutationplan.ActionName(action) + " action is not granted", Cause: err}
	}
	return nil
}

func (builder *builder) reach(model policyir.ModelID, condition policyir.Condition) (policyir.Condition, error) {
	return mutationplan.WriteReach(builder.request.Policies, model, condition, builder.request.ReadRelationDepth)
}

func (builder *builder) existingConstraint(model policyir.ModelID, action policyir.Action, row policyir.Condition, position *policyir.Condition, fields []policyir.FieldID) (policyir.Condition, error) {
	if position == nil {
		return mutationplan.ExistingActionConstraint(builder.request.Policies, model, action, nil, builder.request.ReadRelationDepth)
	}
	return mutationplan.ExistingActionConstraint(builder.request.Policies, model, action, fields, builder.request.ReadRelationDepth, *position)
}

func positionFields(position *policyir.Condition) []policyir.FieldID {
	if position == nil {
		return nil
	}
	return directFields(*position)
}

func bindFailure(err error, model golem.ModelID, field golem.FieldID, detail string) error {
	var policy *Error
	if errors.As(err, &policy) && policy.Code == CodePolicy {
		return err
	}
	return fail(CodeBinding, model, field, detail, err)
}

func (builder *builder) target(public golem.FrozenMutationTarget, model golem.ModelID) (mutationbind.BoundTarget, error) {
	bound, err := mutationbind.Target(public, model, builder.request.Registry)
	if err != nil || builder.request.Stance != mutationir.Caller {
		return bound, err
	}
	guard, guarded := bound.Target().Guard()
	if !guarded {
		return bound, nil
	}
	expanded, err := builder.reach(policyir.ModelID(model), guard)
	if err != nil {
		return mutationbind.BoundTarget{}, fail(CodePolicy, model, golem.FieldID{}, "nested target guard read reach could not resolve", err)
	}
	return bound.WithGuard(expanded)
}

func (builder *builder) predicate(public golem.FrozenPredicate, model golem.ModelID) (policyir.Condition, policyir.Condition, []policyir.FieldID, error) {
	predicate, err := mutationbind.BatchPredicate(public, model, builder.request.Registry)
	if err != nil {
		return policyir.Condition{}, policyir.Condition{}, nil, err
	}
	fields := directFields(predicate)
	if builder.request.Stance != mutationir.Caller {
		return predicate, predicate, fields, nil
	}
	expanded, err := builder.reach(policyir.ModelID(model), predicate)
	if err != nil {
		return policyir.Condition{}, policyir.Condition{}, nil, fail(CodePolicy, model, golem.FieldID{}, "nested batch predicate read reach could not resolve", err)
	}
	readable, err := mutationplan.Readable(builder.request.Policies, policyir.ModelID(model), expanded, fields, builder.request.ReadRelationDepth)
	if err != nil {
		return policyir.Condition{}, policyir.Condition{}, nil, fail(CodePolicy, model, golem.FieldID{}, "nested batch predicate readable reach could not resolve", err)
	}
	return readable, expanded, fields, nil
}

func existing(operation mutationir.Operation) bool {
	switch operation {
	case mutationir.Create, mutationir.CreateMany:
		return false
	default:
		return true
	}
}
