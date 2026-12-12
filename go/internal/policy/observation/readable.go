package observation

import (
	"github.com/eleven-am/golem/go/golem"
	"github.com/eleven-am/golem/go/internal/policy/ir"
	"github.com/eleven-am/golem/go/internal/policy/schema"
	policysql "github.com/eleven-am/golem/go/internal/policy/sql"
)

type readableRoute struct {
	hop   schema.RelationEndpoint
	child *fieldProjection
}

func ReadableReach(registry *schema.Registry, provider ir.Provider, paths [][]schema.RelationEndpoint, questions []ir.Condition) (*ir.Condition, error) {
	if len(paths) == 0 || len(paths) > MaxPaths {
		return nil, nil
	}
	first := paths[0]
	if len(first) == 0 {
		return nil, nil
	}
	last := first[len(first)-1]
	target := ir.ModelID(last.TargetModelID())
	projector := witnessProjector{root: target, registry: registry, resolver: policysql.SchemaResolver(registry), provider: provider}
	alternatives := make([]ir.Condition, 0, len(paths))
	for _, path := range paths {
		if len(path) == 0 || ir.ModelID(path[len(path)-1].TargetModelID()) != target {
			return nil, nil
		}
		scope := projector.readableProjection(path)
		necessary := make([]ir.Condition, 0, len(questions))
		for _, question := range questions {
			projected, err := projector.project(question, scope)
			if err != nil {
				return nil, err
			}
			necessary = append(necessary, projected.upper)
		}
		upper, err := logical(target, ir.LogicalAnd, necessary)
		if err != nil {
			return nil, err
		}
		if constant, known := upper.Constant(); known && constant {
			return nil, nil
		}
		alternatives = append(alternatives, upper)
	}
	upper, err := logical(target, ir.LogicalOr, alternatives)
	if constant, known := upper.Constant(); err != nil || known && constant {
		return nil, err
	}
	return &upper, nil
}

func (projector witnessProjector) readableProjection(path []schema.RelationEndpoint) fieldProjection {
	last := path[len(path)-1]
	child := fieldProjection{owner: projector.root, fields: make(map[ir.FieldID]policysql.Field), route: &readableRoute{}}
	for _, pair := range last.Correlation() {
		field, found := projector.resolver.Field(projector.provider, projector.root, ir.FieldID(pair.ChildFieldID()))
		if found && readableCorrelationKind(field.Type.Kind()) {
			child.fields[field.ID] = field
		}
	}
	for index := len(path) - 1; index >= 0; index-- {
		hop := path[index]
		descendant := child
		parent := fieldProjection{
			owner: ir.ModelID(hop.ModelID()), fields: make(map[ir.FieldID]policysql.Field),
			route: &readableRoute{hop: hop, child: &descendant},
		}
		for _, pair := range hop.Correlation() {
			field, mapped := child.fields[ir.FieldID(pair.ChildFieldID())]
			if !mapped {
				continue
			}
			id := ir.FieldID(pair.ParentFieldID())
			source, found := projector.resolver.Field(projector.provider, parent.owner, id)
			if found && source.Type.Kind() == field.Type.Kind() {
				parent.fields[id] = field
			}
		}
		child = parent
	}
	return child
}

func readableCorrelationKind(kind ir.ValueKind) bool {
	switch kind {
	case ir.ValueUUID, ir.ValueInt16, ir.ValueInt32, ir.ValueInt64:
		return true
	default:
		return false
	}
}

func (projector witnessProjector) readableRelation(input ir.Condition, route *readableRoute) (bounds, error) {
	field, relation, _, cardinality, child, _ := input.Relation()
	operation, _ := input.Operator()
	if route.child == nil || child == nil || operation != ir.OperatorRelationIs ||
		cardinality != ir.RelationToOne || golem.FieldID(field) != route.hop.FieldID() || golem.RelationID(relation) != route.hop.RelationID() {
		return unknown(projector.root)
	}
	projected, err := projector.project(*child, *route.child)
	if err != nil {
		return bounds{}, err
	}
	lower, err := ir.NewConstant(projector.root, false)
	return bounds{lower: lower, upper: projected.upper}, err
}
