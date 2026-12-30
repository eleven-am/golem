package schema

import (
	"slices"
	"strings"

	"github.com/vektah/gqlparser/v2/ast"
)

// generatedNestedWrite identifies relation helpers and the equivalent model
// input from which nested create and update members inherit authored prose.
func generatedNestedWrite(name string, relations []RelationInput) (description, source string) {
	for _, relation := range relations {
		if !slices.Contains(relation.Types, name) {
			continue
		}
		action, _, _ := strings.Cut(strings.TrimPrefix(name, relation.Target), "Without")
		switch action {
		case "ConnectOrCreate":
			return "Identifies a related record to link and supplies values to create it if absent.", ""
		case "UpdateManyWithWhere":
			return "Updates related records that match the supplied filter.", ""
		case "UpdateWithWhere":
			return "Updates a related record selected by its unique key.", ""
		case "Upsert", "UpsertWithWhere":
			return "Updates a related record or creates it if absent.", ""
		case "Create":
			return "Supplies values to create a related record.", relation.Target + "CreateInput"
		case "Update":
			return "Supplies changes to an existing related record.", relation.Target + "UpdateInput"
		}
	}
	return "", ""
}

func generatedAnalyticsType(owner string, definition *ast.Definition) string {
	name, found := strings.CutPrefix(definition.Name, owner)
	if owner == "" || !found {
		return ""
	}
	switch name {
	case "GroupField", "RelationGroupField":
		return "A field available for grouping matching records."
	case "Aggregate":
		return "Aggregate values for the matching records."
	case "Group", "RelationGroup":
		return "A group of matching records and its aggregate values."
	case "GroupKey", "RelationGroupKey":
		return "Field values that identify a group of matching records."
	case "CountAggregate", "SumAggregate", "AvgAggregate", "MinAggregate", "MaxAggregate":
		return "Aggregate values calculated separately for each field."
	}
	if definition.Kind == ast.InputObject {
		switch {
		case strings.HasSuffix(name, "HavingInput"):
			return "Filters groups by their grouping keys or aggregate values."
		case strings.HasSuffix(name, "OrderByInput") && name != "OrderByInput":
			return "Orders groups by their grouping keys or aggregate values."
		}
	}
	return ""
}

func generatedAnalyticsField(definition *ast.Definition, field *ast.FieldDefinition) string {
	if definition.Kind == ast.InputObject {
		if description := generatedPredicateDescriptions[field.Name]; description != "" && field.Type.Name() == definition.Name {
			return description
		}
		if strings.HasSuffix(definition.Name, "HavingInput") {
			return "Filters groups by the value of " + field.Name + "."
		}
		return "Sets the group ordering by " + field.Name + "."
	}
	switch {
	case strings.HasSuffix(definition.Name, "GroupKey"):
		return "The " + field.Name + " value used to group records."
	case field.Name == "key" && strings.HasSuffix(field.Type.Name(), "GroupKey"):
		return "The values shared by the records in this group."
	case field.Name == "count" && field.Type.Name() == "BigInt" && !strings.HasSuffix(definition.Name, "CountAggregate"):
		return "The number of matching records."
	case strings.HasSuffix(field.Type.Name(), "Aggregate"):
		return "The " + field.Name + " aggregate values for matching records."
	default:
		return "The aggregate value calculated for " + field.Name + "."
	}
}
