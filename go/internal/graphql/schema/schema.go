// Package schema lowers normalized ContractIR plus logical ModelIR into a
// deterministic provider-neutral GraphQL schema. It never inspects Go source,
// SQL names, or provider catalogs.
package schema

import (
	"bytes"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	graphqlextension "github.com/eleven-am/golem/go/internal/graphql/extension"
)

// Document is a generated GraphQL schema.
type Document struct {
	// SDL is the schema text.
	SDL string
	// RelationInputs records the client nested write surface of every
	// GraphQL-visible relation field of an exposed model, in GraphQL model
	// order and then field declaration order.
	RelationInputs []RelationInput
	// TypeOwners maps each named type and enum the generator declared to the
	// part of the schema it was rendered with: a model's GraphQL name for
	// everything rendered with that model, including the nested inputs it
	// uses to write related models, or OwnerOperations, OwnerEvents or
	// OwnerShared. It may name types that pruning removed from SDL. Code
	// generators use it to group the code for each type.
	TypeOwners map[string]string
}

const (
	// OwnerOperations owns the Query, Mutation and Subscription roots and
	// their shared payloads.
	OwnerOperations = "operations"
	// OwnerEvents owns the subscription event types.
	OwnerEvents = "events"
	// OwnerShared owns types used across models: scalars, their filters and
	// update envelopes, enums, declared GraphQL types, relation filters and
	// the relation inputs that omit one side.
	OwnerShared = "shared"
)

var definitionName = regexp.MustCompile(`(?m)^(?:type|input|enum|scalar|interface|union) ([_A-Za-z][_0-9A-Za-z]*)`)

type ownedSections struct {
	texts          []string
	owners         map[string]string
	relationInputs []RelationInput
}

func (sections ownedSections) sdl() string {
	return strings.Join(sections.texts, "\n\n") + "\n"
}

func (sections *ownedSections) add(owner string, texts ...string) {
	for _, text := range texts {
		sections.texts = append(sections.texts, text)
		for _, match := range definitionName.FindAllStringSubmatch(text, -1) {
			sections.owners[match[1]] = owner
		}
	}
}

type modelView struct {
	model     ir.ModelDeclIR
	contract  ir.ModelContractIR
	fields    map[ir.FieldID]ir.FieldContractIR
	relations map[ir.RelationID]ir.RelationIR
}

func validateOptimisticConcurrencyProjection(model ir.ModelDeclIR, contract ir.ModelContractIR) error {
	if (model.OptimisticConcurrency == nil) != (contract.OptimisticConcurrency == nil) {
		return fmt.Errorf("GraphQL model %s has inconsistent optimistic-concurrency projections", contract.ModelID)
	}
	if model.OptimisticConcurrency != nil && *model.OptimisticConcurrency != *contract.OptimisticConcurrency {
		return fmt.Errorf("GraphQL model %s has mismatched optimistic-concurrency fields", contract.ModelID)
	}
	return nil
}

// Build renders the GraphQL schema of compilation, keeping only the types
// reachable from its operation roots, and records the owner of each type. It
// fails when the contract is not normalized or cannot be rendered.
func Build(compilation ir.CompilationIR) (Document, error) {
	return build(compilation, false)
}

func build(compilation ir.CompilationIR, allowMutationOnly bool) (Document, error) {
	assembled, err := assemble(compilation, allowMutationOnly)
	if err != nil {
		return Document{}, err
	}
	pruned, err := pruneUnreachable(assembled.sdl())
	if err != nil {
		return Document{}, err
	}
	return Document{SDL: pruned, RelationInputs: assembled.relationInputs, TypeOwners: assembled.owners}, nil
}

func assemble(compilation ir.CompilationIR, allowMutationOnly bool) (ownedSections, error) {
	if compilation.Contract.GraphQLABIVersion == 0 {
		return ownedSections{}, fmt.Errorf("GraphQL ContractIR is not normalized")
	}
	if err := ir.ValidateGraphQLTypeDefinitions(compilation.Contract); err != nil {
		return ownedSections{}, err
	}
	models := make(map[ir.ModelID]ir.ModelDeclIR, len(compilation.Model.Models))
	for _, model := range compilation.Model.Models {
		models[model.ID] = model
	}
	relations := make(map[ir.RelationID]ir.RelationIR, len(compilation.Model.Relations))
	for _, relation := range compilation.Model.Relations {
		relations[relation.ID] = relation
	}
	contracts := append([]ir.ModelContractIR(nil), compilation.Contract.Models...)
	sort.Slice(contracts, func(i, j int) bool {
		if contracts[i].GraphQLName != contracts[j].GraphQLName {
			return contracts[i].GraphQLName < contracts[j].GraphQLName
		}
		return contracts[i].ModelID < contracts[j].ModelID
	})
	views := make([]modelView, 0, len(contracts))
	for _, contract := range contracts {
		if !contract.Exposed {
			continue
		}
		model, ok := models[contract.ModelID]
		if !ok {
			return ownedSections{}, fmt.Errorf("GraphQL contract references unknown model %s", contract.ModelID)
		}
		if err := validateOptimisticConcurrencyProjection(model, contract); err != nil {
			return ownedSections{}, err
		}
		fieldContracts := make(map[ir.FieldID]ir.FieldContractIR, len(contract.Fields))
		for _, field := range contract.Fields {
			fieldContracts[field.FieldID] = field
		}
		views = append(views, modelView{model: model, contract: contract, fields: fieldContracts, relations: relations})
	}
	contractByModel := make(map[ir.ModelID]ir.ModelContractIR, len(contracts))
	for _, value := range contracts {
		contractByModel[value.ModelID] = value
	}
	enumByID := make(map[ir.EnumID]ir.EnumContractIR, len(compilation.Contract.Enums))
	for _, value := range compilation.Contract.Enums {
		enumByID[value.EnumID] = value
	}
	sections := ownedSections{owners: map[string]string{}}
	sections.add(OwnerShared, prelude())
	for _, enum := range sortedEnums(compilation.Contract.Enums) {
		sections.add(OwnerShared, renderEnum(enum))
	}
	definitions := append([]ir.GraphQLTypeDefinitionIR(nil), compilation.Contract.GraphQLTypes...)
	sort.Slice(definitions, func(i, j int) bool { return definitions[i].Name < definitions[j].Name })
	for _, definition := range definitions {
		kind := "type"
		if definition.Kind == ir.GraphQLTypeInputObject {
			kind = "input"
		}
		var section strings.Builder
		fmt.Fprintf(&section, "%s %s", kind, definition.Name)
		if definition.OneOf {
			section.WriteString(" @oneOf")
		}
		section.WriteString(" {\n")
		fields := append([]ir.GraphQLObjectFieldIR(nil), definition.Fields...)
		sort.Slice(fields, func(i, j int) bool { return fields[i].Name < fields[j].Name })
		for _, field := range fields {
			typeName, err := graphQLTypeSDL(field.Type)
			if err != nil {
				return ownedSections{}, fmt.Errorf("GraphQL field %s.%s: %w", definition.Name, field.Name, err)
			}
			fmt.Fprintf(&section, "  %s: %s\n", field.Name, typeName)
		}
		section.WriteString("}")
		sections.add(OwnerShared, section.String())
	}
	for _, view := range views {
		section, relationInputs, err := renderModel(view, models, contractByModel, enumByID, compilation.Contract.GraphQLABIVersion >= ir.KeysetGraphQLABIVersion)
		if err != nil {
			return ownedSections{}, err
		}
		sections.add(view.contract.GraphQLName, section...)
		sections.relationInputs = append(sections.relationInputs, relationInputs...)
		analytics, err := renderAnalyticsModel(view, models, contractByModel, enumByID)
		if err != nil {
			return ownedSections{}, err
		}
		sections.add(view.contract.GraphQLName, analytics...)
	}
	withoutInputs, err := allRelationWithoutInputTypes(views, models, contractByModel, enumByID)
	if err != nil {
		return ownedSections{}, err
	}
	sections.add(OwnerShared, withoutInputs...)
	sections.add(OwnerShared, allRelationFilterTypes(views, contractByModel)...)
	query, mutation, subscription, err := renderRoots(views, compilation, allowMutationOnly)
	if err != nil {
		return ownedSections{}, err
	}
	if query == "" {
		return ownedSections{}, fmt.Errorf("generated GraphQL schema requires at least one enabled query root")
	}
	sections.add(OwnerOperations, query)
	if mutation != "" {
		sections.add(OwnerOperations, mutation, "type BatchPayload {\n  count: Int!\n}")
	}
	if subscription != "" {
		events, eventErr := renderEventTypes(views, enumByID)
		if eventErr != nil {
			return ownedSections{}, eventErr
		}
		sections.add(OwnerEvents, events...)
		sections.add(OwnerOperations, subscription)
	}
	return sections, nil
}

func prelude() string {
	base := `directive @oneOf on INPUT_OBJECT

scalar BigInt
scalar Decimal
scalar UUID
scalar Date
scalar Time
scalar DateTime
scalar Bytes
scalar JSON

enum SortOrder { asc desc }

enum QueryMode { sensitive insensitive }`
	var out strings.Builder
	out.WriteString(base)
	for _, scalar := range scalarDefinitions() {
		fmt.Fprintf(&out, "\n%s", renderScalarFilter(scalar, false))
		fmt.Fprintf(&out, "\n%s", renderScalarFilter(scalar, true))
		if analyticsScalar(scalar.name) {
			fmt.Fprintf(&out, "\n%s", renderAnalyticsFilter(scalar.name, scalar.ordered))
		}
		fmt.Fprintf(&out, "\n%s", renderUpdateEnvelope(scalar.name, scalar.name, scalar.numeric, false))
		fmt.Fprintf(&out, "\n%s", renderUpdateEnvelope("Nullable"+scalar.name, scalar.name, scalar.numeric, true))
	}
	for _, scalar := range listElementDefinitions() {
		fmt.Fprintf(&out, "\n%s", renderListFilter(scalar.name, scalar.name, false))
		fmt.Fprintf(&out, "\n%s", renderListFilter("Nullable"+scalar.name, scalar.name, true))
		fmt.Fprintf(&out, "\n%s", renderUpdateEnvelope(scalar.name+"List", "["+scalar.name+"!]", false, false))
		fmt.Fprintf(&out, "\n%s", renderUpdateEnvelope("Nullable"+scalar.name+"List", "["+scalar.name+"!]", false, true))
	}
	fmt.Fprintf(&out, "\n%s", renderJSONFilter(false))
	fmt.Fprintf(&out, "\n%s", renderJSONFilter(true))
	fmt.Fprintf(&out, "\n%s", renderUpdateEnvelope("JSON", "JSON", false, false))
	fmt.Fprintf(&out, "\n%s", renderUpdateEnvelope("NullableJSON", "JSON", false, true))
	return out.String()
}

type scalarDefinition struct {
	name    string
	ordered bool
	text    bool
	numeric bool
}

func scalarDefinitions() []scalarDefinition {
	return []scalarDefinition{
		{name: "Boolean"},
		{name: "Int", ordered: true, numeric: true},
		{name: "BigInt", ordered: true, numeric: true},
		{name: "Float", ordered: true, numeric: true},
		{name: "Decimal", ordered: true, numeric: true},
		{name: "String", ordered: true, text: true},
		{name: "UUID"},
		{name: "Date", ordered: true},
		{name: "Time", ordered: true},
		{name: "DateTime", ordered: true},
		{name: "Bytes"},
	}
}

// Scalar-list operators are portable only for the element kinds accepted by
// P2's closed operator registry. Bytes and JSON are intentionally absent.
func listElementDefinitions() []scalarDefinition {
	values := scalarDefinitions()
	result := make([]scalarDefinition, 0, len(values)-1)
	for _, value := range values {
		if value.name != "Bytes" {
			result = append(result, value)
		}
	}
	return result
}

func renderScalarFilter(definition scalarDefinition, nullable bool) string {
	name := definition.name
	if nullable {
		name = "Nullable" + name
	}
	fields := []string{
		"equals: " + definition.name,
		"not: " + definition.name,
		"in: [" + definition.name + "!]",
		"notIn: [" + definition.name + "!]",
	}
	if definition.ordered {
		fields = append(fields, "lt: "+definition.name, "lte: "+definition.name, "gt: "+definition.name, "gte: "+definition.name)
	}
	if definition.text {
		fields = append(fields, "contains: String", "startsWith: String", "endsWith: String", "mode: QueryMode")
	}
	if nullable {
		fields = append(fields, "isNull: Boolean")
	}
	return fmt.Sprintf("input %sFilter { %s }", name, strings.Join(fields, " "))
}

func analyticsScalar(name string) bool {
	switch name {
	case "Boolean", "Int", "BigInt", "Float", "Decimal", "String", "UUID", "Date", "Time", "DateTime":
		return true
	default:
		return false
	}
}

func renderAnalyticsFilter(name string, ordered bool) string {
	fields := []string{"equals: " + name, "not: " + name}
	if ordered {
		fields = append(fields, "lt: "+name, "lte: "+name, "gt: "+name, "gte: "+name)
	}
	if name == "String" {
		fields = append(fields, "contains: String", "startsWith: String", "endsWith: String", "mode: QueryMode")
	}
	fields = append(fields, "isNull: Boolean")
	return fmt.Sprintf("input %sAnalyticsFilter { %s }", name, strings.Join(fields, " "))
}

func renderListFilter(name, element string, nullable bool) string {
	fields := []string{"equals: [" + element + "!]", "has: " + element, "hasEvery: [" + element + "!]", "hasSome: [" + element + "!]", "isEmpty: Boolean"}
	if nullable {
		fields = append(fields, "isNull: Boolean")
	}
	return fmt.Sprintf("input %sListFilter { %s }", name, strings.Join(fields, " "))
}

func renderJSONFilter(nullable bool) string {
	name := "JSON"
	if nullable {
		name = "NullableJSON"
	}
	fields := []string{
		"equals: JSON", "not: JSON", "lt: JSON", "lte: JSON", "gt: JSON", "gte: JSON",
		"stringContains: String", "stringStartsWith: String", "stringEndsWith: String",
		"arrayContains: JSON", "arrayStartsWith: JSON", "arrayEndsWith: JSON",
		"path: [String!]", "mode: QueryMode",
	}
	if nullable {
		fields = append(fields, "isNull: Boolean")
	}
	return fmt.Sprintf("input %sFilter { %s }", name, strings.Join(fields, " "))
}

func renderUpdateEnvelope(name, value string, numeric, nullable bool) string {
	fields := []string{"set: " + value}
	if nullable {
		fields = append(fields, "setNull: Boolean")
	}
	if numeric {
		fields = append(fields, "increment: "+value, "decrement: "+value)
	}
	return fmt.Sprintf("input %sUpdateOperationsInput @oneOf { %s }", name, strings.Join(fields, " "))
}

func sortedEnums(values []ir.EnumContractIR) []ir.EnumContractIR {
	result := append([]ir.EnumContractIR(nil), values...)
	sort.Slice(result, func(i, j int) bool {
		if result[i].GraphQLName != result[j].GraphQLName {
			return result[i].GraphQLName < result[j].GraphQLName
		}
		return result[i].EnumID < result[j].EnumID
	})
	return result
}

func renderEnum(enum ir.EnumContractIR) string {
	values := append([]ir.EnumValueContractIR(nil), enum.Values...)
	sort.Slice(values, func(i, j int) bool { return values[i].GraphQLName < values[j].GraphQLName })
	var out strings.Builder
	fmt.Fprintf(&out, "enum %s {\n", enum.GraphQLName)
	for _, value := range values {
		fmt.Fprintf(&out, "  %s\n", value.GraphQLName)
	}
	out.WriteString("}")
	fmt.Fprintf(&out, "\n\ninput %sFilter { equals: %s not: %s in: [%s!] notIn: [%s!] }", enum.GraphQLName, enum.GraphQLName, enum.GraphQLName, enum.GraphQLName, enum.GraphQLName)
	fmt.Fprintf(&out, "\n\ninput Nullable%sFilter { equals: %s not: %s in: [%s!] notIn: [%s!] isNull: Boolean }", enum.GraphQLName, enum.GraphQLName, enum.GraphQLName, enum.GraphQLName, enum.GraphQLName)
	fmt.Fprintf(&out, "\n\ninput %sAnalyticsFilter { equals: %s not: %s isNull: Boolean }", enum.GraphQLName, enum.GraphQLName, enum.GraphQLName)
	fmt.Fprintf(&out, "\n\n%s", renderUpdateEnvelope(enum.GraphQLName, enum.GraphQLName, false, false))
	fmt.Fprintf(&out, "\n\n%s", renderUpdateEnvelope("Nullable"+enum.GraphQLName, enum.GraphQLName, false, true))
	fmt.Fprintf(&out, "\n\n%s", renderListFilter(enum.GraphQLName, enum.GraphQLName, false))
	fmt.Fprintf(&out, "\n\n%s", renderListFilter("Nullable"+enum.GraphQLName, enum.GraphQLName, true))
	fmt.Fprintf(&out, "\n\n%s", renderUpdateEnvelope(enum.GraphQLName+"List", "["+enum.GraphQLName+"!]", false, false))
	fmt.Fprintf(&out, "\n\n%s", renderUpdateEnvelope("Nullable"+enum.GraphQLName+"List", "["+enum.GraphQLName+"!]", false, true))
	return out.String()
}

func renderModel(view modelView, models map[ir.ModelID]ir.ModelDeclIR, contracts map[ir.ModelID]ir.ModelContractIR, enums map[ir.EnumID]ir.EnumContractIR, generatedPages bool) ([]string, []RelationInput, error) {
	name := view.contract.GraphQLName
	versioned := view.model.OptimisticConcurrency != nil
	relationCreateFields, relationUpdateFields, err := relationOwnedMutationFields(view.model, view.contract, view.relations, nil)
	if err != nil {
		return nil, nil, err
	}
	var output, count, where, order, scalarEnum, unique, create, update, updateMany strings.Builder
	fmt.Fprintf(&output, "type %s {\n", name)
	fmt.Fprintf(&where, "input %sWhereInput {\n  all: Boolean\n  AND: [%sWhereInput!]\n  OR: [%sWhereInput!]\n  NOT: [%sWhereInput!]\n", name, name, name, name)
	fmt.Fprintf(&order, "input %sOrderByInput {\n", name)
	fmt.Fprintf(&scalarEnum, "enum %sScalarField {\n", name)
	fmt.Fprintf(&unique, "input %sWhereUniqueInput @oneOf {\n", name)
	fmt.Fprintf(&create, "input %sCreateInput {\n", name)
	fmt.Fprintf(&update, "input %sUpdateInput {\n", name)
	fmt.Fprintf(&updateMany, "input %sUpdateManyInput {\n", name)
	var countFields []string
	readScalarCount := 0
	createCount, updateCount, updateManyCount := 0, 0, 0
	fields := append([]ir.FieldIR(nil), view.model.Fields...)
	sort.Slice(fields, func(i, j int) bool {
		if fields[i].DeclarationOrder != fields[j].DeclarationOrder {
			return fields[i].DeclarationOrder < fields[j].DeclarationOrder
		}
		return fields[i].ID < fields[j].ID
	})
	for _, field := range fields {
		fc, ok := view.fields[field.ID]
		if !ok {
			return nil, nil, fmt.Errorf("model %s field %s has no GraphQL contract", name, field.ID)
		}
		if hidden(fc.Modes) {
			continue
		}
		readable := ir.ModesGraphQLReadable(fc.Modes)
		writableCreate := !notCallerWritable(fc.Modes)
		writableUpdate := writableCreate && !ir.HasMode(fc.Modes, ir.ModeImmutable)
		if field.Kind == ir.FieldRelation {
			relation := relationForField(field, view.relations)
			if relation == nil {
				return nil, nil, fmt.Errorf("model %s relation field %s has no relation edge", name, field.ID)
			}
			targetID := relation.TargetModel
			if field.Relation.Role == ir.RelationInverse {
				targetID = relation.SourceModel
			}
			target, exists := contracts[targetID]
			if !exists || !target.Exposed {
				return nil, nil, fmt.Errorf("exposed relation %s.%s targets hidden model %s", name, fc.GraphQLName, targetID)
			}
			many := field.Relation.Kind == ir.RelationHasMany
			if readable {
				if many {
					fmt.Fprintf(&output, "  %s(where: %sWhereInput, orderBy: [%sOrderByInput!], cursor: %sWhereUniqueInput, distinct: [%sScalarField!], skip: Int, take: Int = %d): [%s!]\n", fc.GraphQLName, target.GraphQLName, target.GraphQLName, target.GraphQLName, target.GraphQLName, target.Limits.DefaultTake(), target.GraphQLName)
					countFields = append(countFields, fmt.Sprintf("  %s(where: %sWhereInput): Int", fc.GraphQLName, target.GraphQLName))
					fmt.Fprintf(&where, "  %s: %sListRelationFilter\n", fc.GraphQLName, target.GraphQLName)
				} else {
					fmt.Fprintf(&output, "  %s: %s\n", fc.GraphQLName, target.GraphQLName)
					fmt.Fprintf(&where, "  %s: %sRelationFilter\n", fc.GraphQLName, target.GraphQLName)
				}
			}
			plan, planErr := planRelationInput(view, field, models, contracts)
			if planErr != nil {
				return nil, nil, planErr
			}
			if len(plan.create) != 0 {
				fmt.Fprintf(&create, "  %s: %sCreateRelationInput%s\n", fc.GraphQLName, plan.prefix, bang(plan.requiredInCreate()))
				createCount++
			}
			if len(plan.update) != 0 {
				fmt.Fprintf(&update, "  %s: %sUpdateRelationInput\n", fc.GraphQLName, plan.prefix)
				updateCount++
			}
			continue
		}
		if ir.IsRowVersionField(field) {
			if readable {
				fmt.Fprintf(&output, "  %s: String!\n", fc.GraphQLName)
			}
			continue
		}
		writableCreate = writableCreate && !field.Scalar.DatabaseReadOnly && field.Scalar.Generation == nil
		writableUpdate = writableUpdate && !field.Scalar.DatabaseReadOnly && field.Scalar.Generation == nil
		if view.model.OptimisticConcurrency != nil && field.ID == *view.model.OptimisticConcurrency {
			writableCreate, writableUpdate = false, false
		}
		base, filter, updateType, scalarErr := scalarGraphQL(field.Scalar.Type, enums)
		if scalarErr != nil {
			return nil, nil, fmt.Errorf("model %s field %s: %w", name, fc.GraphQLName, scalarErr)
		}
		if field.Scalar.Nullable {
			filter = "Nullable" + filter
			updateType = "Nullable" + updateType
		}
		if readable {
			fmt.Fprintf(&output, "  %s: %s\n", fc.GraphQLName, base)
			fmt.Fprintf(&where, "  %s: %s\n", fc.GraphQLName, filter)
			fmt.Fprintf(&order, "  %s: SortOrder\n", fc.GraphQLName)
			fmt.Fprintf(&scalarEnum, "  %s\n", fc.GraphQLName)
			readScalarCount++
		}
		if writableCreate && !relationCreateFields[field.ID] && !hookOwnedCreateField(view.contract, field.ID) {
			required := field.Scalar != nil && !field.Scalar.Nullable && field.Scalar.Default == nil
			fmt.Fprintf(&create, "  %s: %s%s\n", fc.GraphQLName, base, bang(required))
			createCount++
		}
		if writableUpdate {
			if !relationUpdateFields[field.ID] {
				fmt.Fprintf(&update, "  %s: %s\n", fc.GraphQLName, updateType)
				updateCount++
			}
			if !versioned {
				fmt.Fprintf(&updateMany, "  %s: %s\n", fc.GraphQLName, updateType)
				updateManyCount++
			}
		}
	}
	computed := append([]ir.ComputedFieldContractIR(nil), view.contract.Computed...)
	sort.Slice(computed, func(i, j int) bool {
		if computed[i].Name != computed[j].Name {
			return computed[i].Name < computed[j].Name
		}
		return computed[i].ExtensionID < computed[j].ExtensionID
	})
	for _, field := range computed {
		result, typeErr := graphQLTypeSDL(field.Result)
		if typeErr != nil {
			return nil, nil, fmt.Errorf("model %s computed field %s: %w", name, field.Name, typeErr)
		}
		arguments, argumentErr := renderGraphQLArguments(field.Arguments, 0)
		if argumentErr != nil {
			return nil, nil, fmt.Errorf("model %s computed field %s: %w", name, field.Name, argumentErr)
		}
		fmt.Fprintf(&output, "  %s%s: %s\n", field.Name, arguments, result)
	}
	if len(countFields) > 0 {
		fmt.Fprintf(&output, "  _count: %sCountOutput\n", name)
		fmt.Fprintf(&count, "type %sCountOutput {\n%s\n}", name, strings.Join(countFields, "\n"))
	}
	output.WriteString("}")
	where.WriteString("}")
	order.WriteString("}")
	scalarEnum.WriteString("}")
	create.WriteString("}")
	update.WriteString("}")
	updateMany.WriteString("}")
	compound := []string{}
	selectors := append([]ir.SelectorContractIR(nil), view.contract.Selectors...)
	sort.Slice(selectors, func(i, j int) bool {
		if selectors[i].Name != selectors[j].Name {
			return selectors[i].Name < selectors[j].Name
		}
		return selectors[i].KeyID < selectors[j].KeyID
	})
	for _, selector := range selectors {
		if ir.SelectorHasInternalField(view.contract, selector) {
			continue
		}
		if len(selector.Fields) == 1 {
			field := fieldByID(view.model, selector.Fields[0])
			fc := view.fields[selector.Fields[0]]
			if field == nil || field.Scalar == nil || !ir.ModesGraphQLReadable(fc.Modes) {
				return nil, nil, fmt.Errorf("selector %s.%s contains an unexposed field", name, selector.Name)
			}
			base, _, _, err := scalarGraphQL(field.Scalar.Type, enums)
			if err != nil {
				return nil, nil, err
			}
			fmt.Fprintf(&unique, "  %s: %s\n", selector.Name, base)
		} else {
			compoundName := name + exported(selector.Name) + "CompoundUniqueInput"
			var body strings.Builder
			fmt.Fprintf(&body, "input %s {\n", compoundName)
			for _, id := range selector.Fields {
				field := fieldByID(view.model, id)
				fc := view.fields[id]
				if field == nil || field.Scalar == nil || !ir.ModesGraphQLReadable(fc.Modes) {
					return nil, nil, fmt.Errorf("selector %s.%s contains an unexposed field", name, selector.Name)
				}
				base, _, _, err := scalarGraphQL(field.Scalar.Type, enums)
				if err != nil {
					return nil, nil, err
				}
				fmt.Fprintf(&body, "  %s: %s!\n", fc.GraphQLName, base)
			}
			body.WriteString("}")
			compound = append(compound, body.String())
			fmt.Fprintf(&unique, "  %s: %s\n", selector.Name, compoundName)
		}
	}
	unique.WriteString("}")
	if len(view.contract.Selectors) == 0 {
		return nil, nil, fmt.Errorf("model %s has no public unique selector", name)
	}
	sections := []string{output.String()}
	for _, operation := range view.contract.Operations {
		if generatedPages && operation == ir.OperationFindMany {
			sections = append(sections, fmt.Sprintf("type %sListPage {\n  items: [%s!]!\n  next: String\n}", name, name))
			break
		}
	}
	if count.Len() > 0 {
		sections = append(sections, count.String())
	}
	sections = append(sections, where.String())
	if readScalarCount > 0 {
		sections = append(sections, order.String(), scalarEnum.String())
	}
	sections = append(sections, unique.String())
	sections = append(sections, compound...)
	if createCount > 0 {
		sections = append(sections, create.String())
	}
	if updateCount > 0 {
		sections = append(sections, update.String())
	}
	if updateManyCount > 0 {
		sections = append(sections, updateMany.String())
	}
	if versioned {
		sections = append(sections, fmt.Sprintf("input %sConcurrencyExpectationInput {\n  version: BigInt\n  absent: Boolean\n}", name))
	}
	relationSections, relationInputs, err := relationMutationTypes(view, contracts, models)
	if err != nil {
		return nil, nil, err
	}
	return append(sections, relationSections...), relationInputs, nil
}

func renderRoots(views []modelView, compilation ir.CompilationIR, allowMutationOnly bool) (string, string, string, error) {
	var query, mutation, subscription bytes.Buffer
	query.WriteString("type Query {\n")
	mutation.WriteString("type Mutation {\n")
	subscription.WriteString("type Subscription {\n")
	queryCount, mutationCount, subscriptionCount := 0, 0, 0
	for _, view := range views {
		enabled := map[ir.Operation]bool{}
		for _, operation := range view.contract.Operations {
			enabled[operation] = true
		}
		name, roots := view.contract.GraphQLName, view.contract.Roots
		unavailable := unavailableMutationOperations(view.model, view.contract, view.relations)
		if (enabled[ir.OperationCreate] || enabled[ir.OperationUpsert]) && unavailable[ir.OperationCreate] != "" {
			return "", "", "", fmt.Errorf("P8_GRAPHQL_HOOK_OWNED_EMPTY_CREATE: model %s enables create or upsert but its GraphQL create input has no client-owned fields", name)
		}
		if enabled[ir.OperationFindOne] {
			fmt.Fprintf(&query, "  %s(where: %sWhereUniqueInput!): %s\n", roots.FindOne, name, name)
			queryCount++
		}
		if enabled[ir.OperationFindMany] {
			if compilation.Contract.GraphQLABIVersion >= ir.KeysetGraphQLABIVersion {
				limit, maximum := view.contract.Limits.GeneratedListPageSizes()
				if maximum == 0 {
					return "", "", "", fmt.Errorf("P8_GRAPHQL_PAGE_LIMIT: model %s needs room for a page item and lookahead", name)
				}
				fmt.Fprintf(&query, "  %s(where: %sWhereInput, orderBy: [%sOrderByInput!], first: Int = %d, after: String): %sListPage!\n", roots.FindMany, name, name, limit, name)
			} else {
				fmt.Fprintf(&query, "  %s(where: %sWhereInput, orderBy: [%sOrderByInput!], cursor: %sWhereUniqueInput, distinct: [%sScalarField!], skip: Int, take: Int = %d): [%s!]!\n", roots.FindMany, name, name, name, name, view.contract.Limits.DefaultTake(), name)
			}
			queryCount++
		}
		if enabled[ir.OperationAggregate] {
			fmt.Fprintf(&query, "  %s(where: %sWhereInput): %sAggregate!\n", roots.Aggregate, name, name)
			queryCount++
		}
		if enabled[ir.OperationGroupBy] {
			fmt.Fprintf(&query, "  %s(by: [%sGroupField!]!, where: %sWhereInput, having: %sGroupHavingInput, orderBy: [%sGroupOrderByInput!], skip: Int, take: Int): [%sGroup!]!\n", roots.GroupBy, name, name, name, name, name)
			queryCount++
		}
		if enabled[ir.OperationRelationGroupBy] {
			fmt.Fprintf(&query, "  %s(by: [%sRelationGroupField!]!, where: %sWhereInput, having: %sRelationGroupHavingInput, orderBy: [%sRelationGroupOrderByInput!], skip: Int, take: Int): [%sRelationGroup!]!\n", roots.RelationGroupBy, name, name, name, name, name)
			queryCount++
		}
		if enabled[ir.OperationCreate] && unavailable[ir.OperationCreate] == "" {
			fmt.Fprintf(&mutation, "  %s(data: %sCreateInput!): %s!\n", roots.Create, name, name)
			mutationCount++
		}
		versioned := view.model.OptimisticConcurrency != nil
		if enabled[ir.OperationUpdate] && unavailable[ir.OperationUpdate] == "" {
			if versioned {
				fmt.Fprintf(&mutation, "  %s(where: %sWhereUniqueInput!, expectedVersion: BigInt!, data: %sUpdateInput!): %s!\n", roots.Update, name, name, name)
			} else {
				fmt.Fprintf(&mutation, "  %s(where: %sWhereUniqueInput!, data: %sUpdateInput!): %s!\n", roots.Update, name, name, name)
			}
			mutationCount++
		}
		if enabled[ir.OperationUpsert] && unavailable[ir.OperationUpsert] == "" {
			if versioned {
				fmt.Fprintf(&mutation, "  %s(where: %sWhereUniqueInput!, expectation: %sConcurrencyExpectationInput!, create: %sCreateInput!, update: %sUpdateInput!): %s!\n", roots.Upsert, name, name, name, name, name)
			} else {
				fmt.Fprintf(&mutation, "  %s(where: %sWhereUniqueInput!, create: %sCreateInput!, update: %sUpdateInput!): %s!\n", roots.Upsert, name, name, name, name)
			}
			mutationCount++
		}
		if enabled[ir.OperationDelete] {
			if versioned {
				fmt.Fprintf(&mutation, "  %s(where: %sWhereUniqueInput!, expectedVersion: BigInt!): %s!\n", roots.Delete, name, name)
			} else {
				fmt.Fprintf(&mutation, "  %s(where: %sWhereUniqueInput!): %s!\n", roots.Delete, name, name)
			}
			mutationCount++
		}
		if enabled[ir.OperationUpdateMany] && unavailable[ir.OperationUpdateMany] == "" {
			fmt.Fprintf(&mutation, "  %s(where: %sWhereInput!, data: %sUpdateManyInput!): BatchPayload!\n", roots.UpdateMany, name, name)
			mutationCount++
		}
		if enabled[ir.OperationDeleteMany] && unavailable[ir.OperationDeleteMany] == "" {
			fmt.Fprintf(&mutation, "  %s(where: %sWhereInput!): BatchPayload!\n", roots.DeleteMany, name)
			mutationCount++
		}
		if view.contract.Subscriptions {
			if view.contract.Event == nil {
				return "", "", "", fmt.Errorf("model %s enables subscriptions without an event contract", name)
			}
			fmt.Fprintf(&subscription, "  %s(where: %sWhereInput): %s!\n", roots.Events, name, view.contract.Event.PayloadTypeName)
			subscriptionCount++
		}
	}
	operations := append([]ir.CustomOperationContractIR(nil), compilation.Contract.CustomOperations...)
	sort.Slice(operations, func(i, j int) bool {
		if operations[i].Operation != operations[j].Operation {
			return operations[i].Operation < operations[j].Operation
		}
		if operations[i].Name != operations[j].Name {
			return operations[i].Name < operations[j].Name
		}
		return operations[i].ExtensionID < operations[j].ExtensionID
	})
	for _, operation := range operations {
		if operation.Invalidation != nil {
			arguments, err := renderGraphQLArguments(operation.InvalidationArguments(), 0)
			if err != nil {
				return "", "", "", fmt.Errorf("custom invalidation %s: %w", operation.Name, err)
			}
			fmt.Fprintf(&subscription, "  %s%s: Boolean!\n", operation.Invalidation.SubscriptionField, arguments)
			subscriptionCount++
		}
		result, err := graphQLTypeSDL(operation.Result)
		if err != nil {
			return "", "", "", fmt.Errorf("custom %s %s result: %w", operation.Operation, operation.Name, err)
		}
		takeDefault, _ := graphqlextension.SearchTakeDefault(compilation, operation)
		if operation.Pagination != nil {
			takeDefault = operation.Pagination.DefaultTake
		}
		arguments, err := renderGraphQLArguments(operation.Arguments, takeDefault)
		if err != nil {
			return "", "", "", fmt.Errorf("custom %s %s: %w", operation.Operation, operation.Name, err)
		}
		switch operation.Operation {
		case ir.CustomOperationQuery:
			fmt.Fprintf(&query, "  %s%s: %s\n", operation.Name, arguments, result)
			queryCount++
		case ir.CustomOperationMutation:
			fmt.Fprintf(&mutation, "  %s%s: %s\n", operation.Name, arguments, result)
			mutationCount++
		default:
			return "", "", "", fmt.Errorf("custom operation %s has unsupported kind %q", operation.Name, operation.Operation)
		}
	}
	query.WriteString("}")
	mutation.WriteString("}")
	subscription.WriteString("}")
	if queryCount == 0 {
		if allowMutationOnly && mutationCount != 0 {
			return "type Query {\n  golemMCPPlaceholder: Boolean\n}", mutation.String(), "", nil
		}
		return "", "", "", nil
	}
	if mutationCount == 0 {
		if subscriptionCount == 0 {
			return query.String(), "", "", nil
		}
		return query.String(), "", subscription.String(), nil
	}
	if subscriptionCount == 0 {
		return query.String(), mutation.String(), "", nil
	}
	return query.String(), mutation.String(), subscription.String(), nil
}

func renderEventTypes(views []modelView, enums map[ir.EnumID]ir.EnumContractIR) ([]string, error) {
	sections := []string{"enum GolemEventType {\n  CREATED\n  UPDATED\n  DELETED\n  EXITED\n}"}
	for _, view := range views {
		if !view.contract.Subscriptions {
			continue
		}
		event := view.contract.Event
		if event == nil || event.PayloadTypeName == "" || len(event.Schema.IdentityFields) == 0 {
			return nil, fmt.Errorf("model %s has an incomplete event contract", view.contract.GraphQLName)
		}
		identityType := ""
		if len(event.Schema.IdentityFields) == 1 {
			field := fieldByID(view.model, event.Schema.IdentityFields[0].FieldID)
			if field == nil || field.Scalar == nil {
				return nil, fmt.Errorf("model %s event identity references a non-scalar field", view.contract.GraphQLName)
			}
			base, _, _, err := scalarGraphQL(field.Scalar.Type, enums)
			if err != nil {
				return nil, fmt.Errorf("model %s event identity: %w", view.contract.GraphQLName, err)
			}
			identityType = base
		} else {
			if event.IdentityTypeName == "" {
				return nil, fmt.Errorf("model %s compound event identity has no type name", view.contract.GraphQLName)
			}
			var identity strings.Builder
			fmt.Fprintf(&identity, "type %s {\n", event.IdentityTypeName)
			for _, identityField := range event.Schema.IdentityFields {
				field := fieldByID(view.model, identityField.FieldID)
				contract, ok := view.fields[identityField.FieldID]
				if field == nil || field.Scalar == nil || !ok || contract.GraphQLName == "" {
					return nil, fmt.Errorf("model %s compound event identity references an unavailable field", view.contract.GraphQLName)
				}
				base, _, _, err := scalarGraphQL(field.Scalar.Type, enums)
				if err != nil {
					return nil, fmt.Errorf("model %s event identity field %s: %w", view.contract.GraphQLName, identityField.FieldID, err)
				}
				fmt.Fprintf(&identity, "  %s: %s!\n", contract.GraphQLName, base)
			}
			identity.WriteString("}")
			sections = append(sections, identity.String())
			identityType = event.IdentityTypeName
		}
		sections = append(sections, fmt.Sprintf("type %s {\n  eventID: UUID!\n  causationID: UUID!\n  transactionOrdinal: Int!\n  recordedAt: DateTime!\n  version: String!\n  type: GolemEventType!\n  id: %s!\n  entity: %s\n}", event.PayloadTypeName, identityType, view.contract.GraphQLName))
	}
	return sections, nil
}

func renderGraphQLArguments(arguments []ir.GraphQLArgumentContractIR, takeDefault uint32) (string, error) {
	if len(arguments) == 0 {
		return "", nil
	}
	values := make([]string, len(arguments))
	for index, argument := range arguments {
		typeName, err := graphQLTypeSDL(argument.Type)
		if err != nil {
			return "", fmt.Errorf("argument %s: %w", argument.Name, err)
		}
		values[index] = argument.Name + ": " + typeName
		if argument.Name == "take" && takeDefault != 0 {
			values[index] += fmt.Sprintf(" = %d", takeDefault)
		}
	}
	return "(" + strings.Join(values, ", ") + ")", nil
}

func graphQLTypeSDL(value ir.GraphQLTypeIR) (string, error) {
	var base string
	switch value.Kind {
	case ir.GraphQLTypeScalar, ir.GraphQLTypeEnum, ir.GraphQLTypeModel, ir.GraphQLTypeObject, ir.GraphQLTypeInputObject:
		base = value.Name
	case ir.GraphQLTypePredicate:
		base = value.Name + "WhereInput"
	case ir.GraphQLTypeSelector:
		base = value.Name + "WhereUniqueInput"
	case ir.GraphQLTypeCreateInput:
		base = value.Name + "CreateInput"
	case ir.GraphQLTypeUpdateInput:
		base = value.Name + "UpdateInput"
	case ir.GraphQLTypeUpdateManyInput:
		base = value.Name + "UpdateManyInput"
	case ir.GraphQLTypeList:
		if value.Element == nil {
			return "", fmt.Errorf("list type has no element")
		}
		element, err := graphQLTypeSDL(*value.Element)
		if err != nil {
			return "", err
		}
		base = "[" + element + "]"
	default:
		return "", fmt.Errorf("unsupported GraphQL type kind %q", value.Kind)
	}
	if base == "" {
		return "", fmt.Errorf("GraphQL type name is empty")
	}
	if !value.Nullable {
		base += "!"
	}
	return base, nil
}

func allRelationFilterTypes(views []modelView, contracts map[ir.ModelID]ir.ModelContractIR) []string {
	seen := map[string]string{}
	for _, view := range views {
		for _, field := range view.model.Fields {
			if field.Kind != ir.FieldRelation {
				continue
			}
			fc := view.fields[field.ID]
			if !ir.ModesGraphQLReadable(fc.Modes) {
				continue
			}
			relation := relationForField(field, view.relations)
			if relation == nil {
				continue
			}
			targetID := relation.TargetModel
			if field.Relation.Role == ir.RelationInverse {
				targetID = relation.SourceModel
			}
			target := contracts[targetID]
			many := field.Relation.Kind == ir.RelationHasMany
			name := target.GraphQLName + "RelationFilter"
			body := fmt.Sprintf("input %s {\n  is: %sWhereInput\n  isNot: %sWhereInput\n}", name, target.GraphQLName, target.GraphQLName)
			if many {
				name = target.GraphQLName + "ListRelationFilter"
				body = fmt.Sprintf("input %s {\n  some: %sWhereInput\n  every: %sWhereInput\n  none: %sWhereInput\n}", name, target.GraphQLName, target.GraphQLName, target.GraphQLName)
			}
			seen[name] = body
		}
	}
	names := make([]string, 0, len(seen))
	for name := range seen {
		names = append(names, name)
	}
	sort.Strings(names)
	result := make([]string, len(names))
	for index, name := range names {
		result[index] = seen[name]
	}
	return result
}

func containsFieldID(values []ir.FieldID, id ir.FieldID) bool {
	for _, value := range values {
		if value == id {
			return true
		}
	}
	return false
}

func fieldContractByID(contract ir.ModelContractIR, id ir.FieldID) (ir.FieldContractIR, bool) {
	for _, field := range contract.Fields {
		if field.FieldID == id {
			return field, true
		}
	}
	return ir.FieldContractIR{}, false
}

func scalarGraphQL(logical ir.LogicalTypeIR, enums map[ir.EnumID]ir.EnumContractIR) (base, filter, update string, err error) {
	if name, ok := ir.ScalarGraphQLName(logical.Kind); ok {
		return name, name + "Filter", name + "UpdateOperationsInput", nil
	}
	switch logical.Kind {
	case ir.TypeEnum:
		if logical.EnumID == nil {
			return "", "", "", fmt.Errorf("enum type has no identity")
		}
		enum, ok := enums[*logical.EnumID]
		if !ok {
			return "", "", "", fmt.Errorf("unknown enum %s", *logical.EnumID)
		}
		return enum.GraphQLName, enum.GraphQLName + "Filter", enum.GraphQLName + "UpdateOperationsInput", nil
	case ir.TypeScalarList:
		if logical.Element == nil {
			return "", "", "", fmt.Errorf("scalar list has no element")
		}
		element, _, _, nestedErr := scalarGraphQL(*logical.Element, enums)
		if nestedErr != nil {
			return "", "", "", nestedErr
		}
		return "[" + element + "!]", element + "ListFilter", element + "ListUpdateOperationsInput", nil
	default:
		return "", "", "", fmt.Errorf("unsupported logical GraphQL type %s", logical.Kind)
	}
}

func relationForField(field ir.FieldIR, relations map[ir.RelationID]ir.RelationIR) *ir.RelationIR {
	if field.Relation == nil {
		return nil
	}
	value, ok := relations[field.Relation.RelationID]
	if !ok {
		return nil
	}
	return &value
}

func fieldByID(model ir.ModelDeclIR, id ir.FieldID) *ir.FieldIR {
	for index := range model.Fields {
		if model.Fields[index].ID == id {
			return &model.Fields[index]
		}
	}
	return nil
}
func hidden(values []ir.FieldMode) bool { return ir.ModesGraphQLHidden(values) }

func notCallerWritable(values []ir.FieldMode) bool {
	return ir.HasMode(values, ir.ModeReadOnly) || ir.HasMode(values, ir.ModeSystem)
}
func exported(value string) string {
	if value == "" {
		return value
	}
	return strings.ToUpper(value[:1]) + value[1:]
}
func bang(value bool) string {
	if value {
		return "!"
	}
	return ""
}
