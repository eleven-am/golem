package schema

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"unicode"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/parser"
)

type descriptionPath struct{ typ, field, arg string }

// Describe renders available documentation and locates omissions in the
// reachable GraphQL schema. The caller decides how to present diagnostics.
func Describe(document Document, descriptions []ir.Description) (Document, []ir.Diagnostic, error) {
	sdl := []rune(document.SDL)
	parsed, err := parser.ParseSchema(&ast.Source{Name: "generated.graphql", Input: document.SDL})
	if err != nil {
		return Document{}, nil, err
	}
	metadata := make(map[descriptionPath]ir.Description, len(descriptions))
	for _, doc := range descriptions {
		metadata[descriptionPath{doc.Type, doc.Field, doc.Argument}] = doc
	}
	type insertion struct {
		offset int
		text   string
	}
	var additions []insertion
	var diagnostics []ir.Diagnostic
	reported := map[ir.SourceSpan]bool{}
	add := func(path descriptionPath, offset int, generated string) {
		doc, exists := metadata[path]
		if finding := missingDescription(doc); exists && finding != nil {
			if !reported[doc.Span] {
				diagnostics = append(diagnostics, *finding)
				reported[doc.Span] = true
			}
			return
		}
		if exists {
			generated = doc.Text
		}
		if generated != "" {
			quoted, _ := json.Marshal(generated)
			additions = append(additions, insertion{offset, string(quoted) + " "})
		}
	}
	for _, def := range parsed.Definitions {
		offset := def.Position.Start
		for offset > 0 && sdl[offset-1] != '\n' {
			offset--
		}
		nestedDescription, nestedSource := generatedNestedWrite(def.Name, document.RelationInputs)
		owner := document.TypeOwners[def.Name]
		analytics := generatedAnalyticsType(owner, def)
		typeDescription := generatedTypeDescription(def)
		listPage := def.Kind == ast.Object && owner != "" && def.Name == owner+"ListPage"
		if listPage {
			typeDescription = "A page of matching " + owner + " records and its continuation token."
		}
		if typeDescription == "" {
			typeDescription = nestedDescription + analytics
		}
		add(descriptionPath{typ: def.Name}, offset, typeDescription)
		for _, member := range def.EnumValues {
			description := generatedMemberDescriptions[def.Name][member.Name]
			if analytics != "" {
				description = "Groups records by " + member.Name + "."
			}
			add(descriptionPath{typ: def.Name, field: member.Name}, member.Position.Start, description)
		}
		for _, field := range def.Fields {
			path := descriptionPath{typ: def.Name, field: field.Name}
			description := generatedFieldDescription(def, field)
			switch {
			case listPage:
				description = generatedListPageDescriptions[field.Name]
			case nestedSource != "":
				if inherited, ok := metadata[descriptionPath{typ: nestedSource, field: field.Name}]; ok {
					metadata[path] = inherited
				}
			case nestedDescription != "":
				description = generatedArgumentDescriptions[field.Name]
			case analytics != "":
				description = generatedAnalyticsField(def, field)
			}
			add(path, field.Position.Start, description)
			for _, arg := range field.Arguments {
				add(descriptionPath{def.Name, field.Name, arg.Name}, arg.Position.Start, generatedArgumentDescriptions[arg.Name])
			}
		}
	}
	sort.SliceStable(additions, func(i, j int) bool { return additions[i].offset < additions[j].offset })
	var rendered strings.Builder
	start := 0
	for _, entry := range additions {
		rendered.WriteString(string(sdl[start:entry.offset]))
		rendered.WriteString(entry.text)
		start = entry.offset
	}
	rendered.WriteString(string(sdl[start:]))
	document.SDL = rendered.String()
	ir.SortDiagnostics(diagnostics)
	return document, diagnostics, nil
}

// ValidateDescriptions reports missing documentation for an already selected
// set of source declarations. Describe uses the same diagnostic for public SDL.
func ValidateDescriptions(descriptions []ir.Description) []ir.Diagnostic {
	var diagnostics []ir.Diagnostic
	reported := make(map[ir.SourceSpan]bool)
	for _, doc := range descriptions {
		if finding := missingDescription(doc); finding != nil && !reported[doc.Span] {
			diagnostics = append(diagnostics, *finding)
			reported[doc.Span] = true
		}
	}
	ir.SortDiagnostics(diagnostics)
	return diagnostics
}

func missingDescription(doc ir.Description) *ir.Diagnostic {
	if doc.GoName == "" || MeaningfulDescription(doc.Text, doc.GoName) {
		return nil
	}
	name := doc.Type
	if doc.Field != "" {
		name += "." + doc.Field
	}
	if doc.Argument != "" {
		name += "(" + doc.Argument + ")"
	}
	finding := ir.NewError("P5_SCHEMA_DESCRIPTION", fmt.Sprintf("%s needs a Go doc comment describing %s", name, doc.GoName), doc.Span)
	return &finding
}

// MeaningfulDescription rejects blank text, a bare declaration name, and common placeholders.
func MeaningfulDescription(description, declaration string) bool {
	text := strings.TrimSpace(description)
	if strings.IndexFunc(text, unicode.IsLetter) < 0 || strings.EqualFold(strings.TrimRight(text, ".:!?"), declaration) {
		return false
	}
	first := strings.Fields(text)[0]
	if strings.EqualFold(strings.TrimRight(first, ":."), declaration) {
		text = strings.TrimSpace(strings.TrimLeft(text[len(first):], " -:"))
		if text == "" {
			return false
		}
		first = strings.Fields(text)[0]
	}
	first, _, _ = strings.Cut(strings.TrimLeft(first, "(["), "(")
	switch strings.ToUpper(strings.Trim(first, ".:!?-)]")) {
	case "TODO", "TBD", "FIXME":
		return false
	}
	return true
}

func generatedTypeDescription(definition *ast.Definition) string {
	if description := generatedTypeDescriptions[definition.Name]; description != "" {
		return description
	}
	if definition.Kind == ast.Enum && strings.HasSuffix(definition.Name, "ScalarField") {
		return "A model field available for scalar field selection."
	}
	if definition.Kind == ast.InputObject {
		for _, entry := range generatedInputDescriptions {
			if strings.HasSuffix(definition.Name, entry.suffix) {
				return entry.description
			}
		}
	}
	if definition.Kind == ast.Object && strings.HasSuffix(definition.Name, "CountOutput") {
		return "Counts of related records visible to the caller."
	}
	return ""
}

func generatedFieldDescription(definition *ast.Definition, field *ast.FieldDefinition) string {
	switch {
	case definition.Name == "BatchPayload" && field.Name == "count":
		return "The number of records affected by the completed mutation."
	case definition.Kind == ast.Object && field.Name == ir.RowVersionGraphQLName:
		return "The current record version to supply when a write requires an expected version."
	case definition.Kind == ast.Object && strings.HasSuffix(definition.Name, "CountOutput"):
		return "Counts related records visible to the caller."
	case definition.Kind == ast.Object && field.Name == "_count" && strings.HasSuffix(field.Type.Name(), "CountOutput"):
		return "Counts the visible records in each selected relation."
	case definition.Kind != ast.InputObject:
		return ""
	case strings.HasSuffix(definition.Name, "ConcurrencyExpectationInput"):
		return generatedConcurrencyExpectationDescriptions[field.Name]
	case strings.HasSuffix(definition.Name, "CompoundUniqueInput"):
		return "Specifies this field's value in the compound key."
	case strings.HasSuffix(definition.Name, "WhereUniqueInput"):
		return "Selects a record using this unique key."
	case strings.HasSuffix(definition.Name, "Filter"):
		return generatedFilterDescriptions[field.Name]
	case strings.HasSuffix(definition.Name, "CreateRelationInput"), strings.HasSuffix(definition.Name, "UpdateRelationInput"):
		return generatedRelationWriteDescriptions[field.Name]
	case strings.HasSuffix(definition.Name, "WhereInput"):
		return generatedPredicateDescriptions[field.Name]
	case strings.HasSuffix(definition.Name, "OrderByInput") && field.Type.Name() == "SortOrder":
		return "Sets the ordering direction for this field."
	case strings.HasSuffix(definition.Name, "UpdateOperationsInput"):
		return generatedUpdateDescriptions[field.Name]
	default:
		return ""
	}
}

var generatedTypeDescriptions = map[string]string{
	"UUID":         "A universally unique identifier.",
	"Decimal":      "An exact decimal value represented as a string.",
	"BigInt":       "A signed integer represented as a string in results.",
	"Date":         "A calendar date without a time or time zone.",
	"Time":         "A time of day without a calendar date.",
	"DateTime":     "A timestamp with a date, time and time zone.",
	"Bytes":        "Binary data encoded as a base64 string.",
	"JSON":         "A JSON value, including objects, arrays and primitive values.",
	"SortOrder":    "The direction in which a field is sorted.",
	"QueryMode":    "Controls whether text comparisons consider letter case.",
	"BatchPayload": "The number of records affected by a batch mutation.",
	"Query":        "Read records and run application queries.",
	"Mutation":     "Write records and run application mutations.",
	"Subscription": "Listen for events and application invalidations.",
}

var generatedInputDescriptions = []struct{ suffix, description string }{
	{"AnalyticsFilter", "Restricts results by comparison with an aggregate value."},
	{"ListRelationFilter", "Restricts records based on which related records match a predicate."},
	{"RelationFilter", "Restricts records based on whether a single related record matches a predicate."},
	{"ListFilter", "Restricts results by comparing a list or its elements."},
	{"Filter", "Restricts results by comparing a field value."},
	{"CompoundUniqueInput", "Identifies a record using all fields of a compound unique key."},
	{"WhereUniqueInput", "Selects a single record by one unique key."},
	{"WhereInput", "Restricts records using field predicates and logical combinations."},
	{"OrderByInput", "Specifies fields and directions for ordering results."},
	{"CreateRelationInput", "Specifies how to link or create related records along with a new record."},
	{"UpdateRelationInput", "Specifies changes to related records and their links."},
	{"CreateInput", "Supplies client-owned values for a new record."},
	{"UpdateOperationsInput", "Selects one operation to apply to the existing field value."},
	{"UpdateManyInput", "Specifies field changes to apply to all matching records."},
	{"UpdateInput", "Specifies field and relation changes to a record."},
	{"ConcurrencyExpectationInput", "Requires a known record version or an absent record before the write."},
}

var generatedMemberDescriptions = map[string]map[string]string{
	"SortOrder": {
		"asc":  "Sort from the lowest value to the highest.",
		"desc": "Sort from the highest value to the lowest.",
	},
	"QueryMode": {
		"sensitive":   "Compare text with case sensitivity.",
		"insensitive": "Compare text without case sensitivity.",
	},
}

var generatedPredicateDescriptions = map[string]string{
	"all": "Matches all records visible to the caller.",
	"AND": "Matches records that satisfy every listed predicate.",
	"OR":  "Matches records that satisfy at least one listed predicate.",
	"NOT": "Excludes records that satisfy any listed predicate.",
}

var generatedFilterDescriptions = map[string]string{
	"equals":           "Matches the supplied value exactly.",
	"not":              "Excludes the supplied value.",
	"in":               "Matches a value present in the supplied list.",
	"notIn":            "Matches a value absent from the supplied list.",
	"lt":               "Matches values less than the supplied value.",
	"lte":              "Matches values less than or equal to the supplied value.",
	"gt":               "Matches values greater than the supplied value.",
	"gte":              "Matches values greater than or equal to the supplied value.",
	"isNull":           "Checks whether the value is null.",
	"contains":         "Matches text containing the supplied substring.",
	"startsWith":       "Matches text beginning with the supplied prefix.",
	"endsWith":         "Matches text ending with the supplied suffix.",
	"mode":             "Controls whether text comparisons consider letter case.",
	"has":              "Matches lists containing the supplied element.",
	"hasEvery":         "Matches lists containing every supplied element.",
	"hasSome":          "Matches lists containing at least one supplied element.",
	"isEmpty":          "Checks whether the list has no elements.",
	"stringContains":   "Matches a JSON string containing the supplied substring.",
	"stringStartsWith": "Matches a JSON string beginning with the supplied prefix.",
	"stringEndsWith":   "Matches a JSON string ending with the supplied suffix.",
	"arrayContains":    "Matches a JSON array containing the supplied value.",
	"arrayStartsWith":  "Matches a JSON array beginning with the supplied value.",
	"arrayEndsWith":    "Matches a JSON array ending with the supplied value.",
	"path":             "Selects a nested JSON value before comparison.",
	"is":               "Matches records with a visible related record satisfying the predicate. Use null to match records with no visible related record.",
	"isNot":            "Matches records without a visible related record satisfying the predicate. Use null to require a visible related record.",
	"some":             "Matches records with at least one related record satisfying the predicate.",
	"every":            "Matches records whose related records all satisfy the predicate.",
	"none":             "Matches records with no related record satisfying the predicate.",
}

var generatedRelationWriteDescriptions = map[string]string{
	"connect":         "Links existing related records selected by unique key.",
	"create":          "Creates and links new related records.",
	"createMany":      "Creates and links multiple related records.",
	"connectOrCreate": "Links a matching record or creates and links a new one.",
	"disconnect":      "Removes links to related records without deleting them.",
	"set":             "Replaces the current set of links to related records.",
	"update":          "Changes fields on selected related records.",
	"updateMany":      "Changes fields on related records that match a predicate.",
	"upsert":          "Updates a matching related record or creates a new one.",
	"delete":          "Deletes selected related records.",
	"deleteMany":      "Deletes related records that match a predicate.",
}

var generatedUpdateDescriptions = map[string]string{
	"set":       "Replaces the current value with the supplied value.",
	"setNull":   "Sets the current value to null.",
	"increment": "Adds the supplied amount to the current value.",
	"decrement": "Subtracts the supplied amount from the current value.",
}

var generatedConcurrencyExpectationDescriptions = map[string]string{
	"version": "Requires a record with this version before the write.",
	"absent":  "Requires the record to be absent before the write.",
}

var generatedListPageDescriptions = map[string]string{
	"items": "Records visible to the caller in this page.",
	"next":  "The continuation token for the next page, or null when the list is exhausted.",
}

var generatedArgumentDescriptions = map[string]string{
	"where":           "Restricts the records considered by the operation.",
	"orderBy":         "Specifies the ordering of matching records.",
	"take":            "Limits the number of items returned.",
	"skip":            "Skips this many matching records before returning results.",
	"first":           "Maximum number of records to return in this page.",
	"after":           "Continues from the cursor returned by a previous page.",
	"cursor":          "Starts from the supplied unique record selector.",
	"distinct":        "Returns at most one row for each combination of these fields.",
	"expectedVersion": "Requires the record to have this version before updating it.",
	"data":            "Supplies the values to write.",
	"create":          "Supplies values for a new record when no matching record exists.",
	"update":          "Supplies changes when a matching record exists.",
	"expectation":     "Specifies the required record state before an upsert.",
	"by":              "Selects the fields used to form groups.",
	"having":          "Restricts the groups returned by the operation.",
}
