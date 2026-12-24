package schema

import (
	"fmt"
	"strings"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
)

// relationMutationTypes renders the relation input envelopes of view's
// relation fields and records the client surface of each relation field.
func relationMutationTypes(view modelView, contracts map[ir.ModelID]ir.ModelContractIR, models map[ir.ModelID]ir.ModelDeclIR) ([]string, []RelationInput, error) {
	var sections []string
	var inputs []RelationInput
	for _, field := range declarationOrder(view.model.Fields) {
		if field.Kind != ir.FieldRelation {
			continue
		}
		plan, err := planRelationInput(view, field, models, contracts)
		if err != nil {
			return nil, nil, err
		}
		if plan.field.Relation == nil {
			continue
		}
		inputs = append(inputs, plan.report(view))
		if len(plan.create) != 0 {
			sections = append(sections, plan.renderCreate())
		}
		if len(plan.update) != 0 {
			sections = append(sections, plan.renderUpdate())
		}
	}
	return sections, inputs, nil
}

func (plan relationInputPlan) renderCreate() string {
	target := plan.target.GraphQLName
	fields := make([]string, 0, len(plan.create))
	for _, action := range plan.create {
		switch action {
		case ir.RelationWriteCreate:
			fields = append(fields, plan.listField("create", plan.names.create))
		case ir.RelationWriteCreateMany:
			fields = append(fields, plan.listField("createMany", plan.names.create))
		case ir.RelationWriteConnect:
			fields = append(fields, plan.listField("connect", target+"WhereUniqueInput"))
		case ir.RelationWriteConnectOrCreate:
			fields = append(fields, plan.listField("connectOrCreate", plan.names.connectOrCreate))
		}
	}
	if plan.many {
		body := fmt.Sprintf("input %sCreateRelationInput {\n%s\n}", plan.prefix, strings.Join(fields, "\n"))
		if plan.offers(plan.create, ir.RelationWriteConnectOrCreate) {
			body += fmt.Sprintf("\n\ninput %s {\n  where: %sWhereUniqueInput!\n  create: %s!\n}", plan.names.connectOrCreate, target, plan.names.create)
		}
		return body
	}
	body := fmt.Sprintf("input %sCreateRelationInput @oneOf {\n%s\n}", plan.prefix, strings.Join(fields, "\n"))
	if plan.offers(plan.create, ir.RelationWriteConnectOrCreate) {
		body += "\n\n" + plan.toOneConnectOrCreateHelper()
	}
	return body
}

func (plan relationInputPlan) renderUpdate() string {
	target := plan.target.GraphQLName
	fields := make([]string, 0, len(plan.update))
	var helpers []string
	for _, action := range plan.update {
		switch action {
		case ir.RelationWriteCreate:
			fields = append(fields, plan.listField("create", plan.names.create))
		case ir.RelationWriteCreateMany:
			fields = append(fields, plan.listField("createMany", plan.names.create))
		case ir.RelationWriteConnect:
			fields = append(fields, plan.listField("connect", target+"WhereUniqueInput"))
		case ir.RelationWriteConnectOrCreate:
			fields = append(fields, plan.listField("connectOrCreate", plan.names.connectOrCreate))
			if !plan.many && !plan.offers(plan.create, ir.RelationWriteConnectOrCreate) {
				helpers = append(helpers, plan.toOneConnectOrCreateHelper())
			}
		case ir.RelationWriteDisconnect:
			if plan.many {
				fields = append(fields, "  disconnect: ["+target+"WhereUniqueInput!]")
			} else {
				fields = append(fields, "  disconnect: Boolean")
			}
		case ir.RelationWriteSet:
			fields = append(fields, "  set: ["+target+"WhereUniqueInput!]")
		case ir.RelationWriteDelete:
			if plan.many {
				fields = append(fields, "  delete: ["+target+"WhereUniqueInput!]")
			} else {
				fields = append(fields, "  delete: Boolean")
			}
		case ir.RelationWriteDeleteMany:
			fields = append(fields, "  deleteMany: ["+target+"WhereInput!]")
		case ir.RelationWriteUpdate:
			if plan.many {
				fields = append(fields, "  update: ["+plan.names.updateWithWhere+"!]")
				helpers = append(helpers, fmt.Sprintf("input %s { where: %sWhereUniqueInput! data: %s! }", plan.names.updateWithWhere, target, plan.names.update))
			} else {
				fields = append(fields, "  update: "+plan.names.update)
			}
		case ir.RelationWriteUpdateMany:
			fields = append(fields, "  updateMany: ["+plan.names.updateManyWithWhere+"!]")
			helpers = append(helpers, fmt.Sprintf("input %s { where: %sWhereInput! data: %sUpdateManyInput! }", plan.names.updateManyWithWhere, target, target))
		case ir.RelationWriteUpsert:
			if plan.many {
				fields = append(fields, "  upsert: ["+plan.names.upsertWithWhere+"!]")
				helpers = append(helpers, fmt.Sprintf("input %s { where: %sWhereUniqueInput! create: %s! update: %s! }", plan.names.upsertWithWhere, target, plan.names.create, plan.names.update))
			} else {
				fields = append(fields, "  upsert: "+plan.names.upsert)
				helpers = append(helpers, fmt.Sprintf("input %s { create: %s! update: %s! }", plan.names.upsert, plan.names.create, plan.names.update))
			}
		}
	}
	body := fmt.Sprintf("input %sUpdateRelationInput {\n%s\n}", plan.prefix, strings.Join(fields, "\n"))
	if len(helpers) > 0 {
		body += "\n\n" + strings.Join(helpers, "\n\n")
	}
	return body
}

func (plan relationInputPlan) listField(name, element string) string {
	if plan.many {
		return "  " + name + ": [" + element + "!]"
	}
	return "  " + name + ": " + element
}

func (plan relationInputPlan) toOneConnectOrCreateHelper() string {
	return fmt.Sprintf("input %s { where: %sWhereUniqueInput! create: %s! }", plan.names.connectOrCreate, plan.target.GraphQLName, plan.names.create)
}
