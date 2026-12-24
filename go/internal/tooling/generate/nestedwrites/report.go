// Package nestedwrites reports how a generation changes the client nested
// write surface of GraphQL relation inputs.
package nestedwrites

import (
	"fmt"
	"slices"

	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/parser"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	graphqlschema "github.com/eleven-am/golem/go/internal/graphql/schema"
	"github.com/eleven-am/golem/go/internal/tooling/compiler/resolve"
)

// Report is the nested write section of golem generate and golem check
// output.
type Report struct {
	Baseline BaselineState `json:"baseline"`
	Changes  []Change      `json:"changes"`
	Warnings []Warning     `json:"warnings"`
}

// Change is one relation field whose client relation input lost actions or
// input types relative to the published schema. RemovedActions name the
// parent input and the action, as in "create.connectOrCreate". LevelSource
// names the declaration that decided Level. Restore is the lowest nested
// write level whose rule permits every removed action the current level
// withholds, empty when no removal is level-withheld; RestoreAt lists the
// declarations at which that level would take effect, given LevelSource. An
// action that a field mode or target shape change also removed stays absent
// at that level.
type Change struct {
	Model             string                `json:"model"`
	Field             string                `json:"field"`
	Target            string                `json:"target"`
	Level             ir.NestedWriteLevel   `json:"level"`
	LevelSource       resolve.LevelSource   `json:"levelSource"`
	RemovedActions    []string              `json:"removedActions"`
	RemovedInputTypes []string              `json:"removedInputTypes"`
	Restore           ir.NestedWriteLevel   `json:"restore,omitempty"`
	RestoreAt         []resolve.LevelSource `json:"restoreAt,omitempty"`
}

// Generation is what the report needs from one generation: the GraphQL
// document it publishes, nil when the schema declares WithoutGraphQL, its
// compilation, and the source of every relation field's nested write level.
type Generation struct {
	Schema       *graphqlschema.Document
	Compilation  ir.CompilationIR
	LevelSources map[ir.FieldID]resolve.LevelSource
}

// Build compares the relation inputs of generation's GraphQL schema with the
// baseline schema and lists the removals and missing-root warnings. A
// generation that publishes no GraphQL schema has no client relation inputs,
// so its report is empty. Changes are listed only for a BaselinePublished
// baseline. It fails when either schema cannot be parsed.
func Build(baseline Baseline, generation Generation) (Report, error) {
	report := Report{Baseline: baseline.State, Changes: []Change{}, Warnings: []Warning{}}
	document := generation.Schema
	if document == nil {
		return report, nil
	}
	compilation := generation.Compilation
	report.Warnings = missingRootWarnings(document.RelationInputs, compilation)
	if baseline.State != BaselinePublished {
		return report, nil
	}
	published, err := parseInputs(baseline.SDL)
	if err != nil {
		return Report{}, fmt.Errorf("nested write report: published GraphQL schema: %w", err)
	}
	generated, err := parseInputs(document.SDL)
	if err != nil {
		return Report{}, fmt.Errorf("nested write report: generated GraphQL schema: %w", err)
	}
	contracts := fieldContracts(compilation.Contract)
	for _, input := range document.RelationInputs {
		change := Change{Model: input.Model, Field: input.Field, Target: input.Target, Level: input.Level, LevelSource: generation.LevelSources[input.FieldID], RemovedActions: []string{}, RemovedInputTypes: []string{}}
		for _, envelope := range []struct {
			parent  ir.ParentInput
			name    string
			label   string
			offered []ir.RelationWriteAction
		}{
			{ir.ParentCreate, input.CreateInput, "create", input.CreateActions},
			{ir.ParentUpdate, input.UpdateInput, "update", input.UpdateActions},
		} {
			for _, action := range removedActions(published[envelope.name], envelope.offered) {
				change.RemovedActions = append(change.RemovedActions, envelope.label+"."+action.GraphQLName())
				change.Restore = higherLevel(change.Restore, restoringLevel(contracts[input.FieldID], envelope.parent, action))
			}
		}
		for _, name := range input.Types {
			if _, before := published[name]; before && !slices.Contains(change.RemovedInputTypes, name) {
				if _, after := generated[name]; !after {
					change.RemovedInputTypes = append(change.RemovedInputTypes, name)
				}
			}
		}
		if change.Restore != "" {
			change.RestoreAt = resolve.LevelSourcesFrom(change.LevelSource)
		}
		if len(change.RemovedActions) != 0 || len(change.RemovedInputTypes) != 0 {
			report.Changes = append(report.Changes, change)
		}
	}
	return report, nil
}

func parseInputs(sdl string) (map[string]*ast.Definition, error) {
	document, err := parser.ParseSchema(&ast.Source{Name: "schema.graphqls", Input: sdl})
	if err != nil {
		return nil, err
	}
	inputs := map[string]*ast.Definition{}
	for _, definition := range document.Definitions {
		if definition.Kind == ast.InputObject {
			inputs[definition.Name] = definition
		}
	}
	return inputs, nil
}

func removedActions(published *ast.Definition, offered []ir.RelationWriteAction) []ir.RelationWriteAction {
	if published == nil {
		return nil
	}
	var removed []ir.RelationWriteAction
	for _, field := range published.Fields {
		action, known := ir.RelationWriteActionNamed(field.Name)
		if known && !slices.Contains(offered, action) {
			removed = append(removed, action)
		}
	}
	return removed
}

func fieldContracts(contract ir.ContractIR) map[ir.FieldID]ir.FieldContractIR {
	result := map[ir.FieldID]ir.FieldContractIR{}
	for _, model := range contract.Models {
		for _, field := range model.Fields {
			result[field.FieldID] = field
		}
	}
	return result
}

func restoringLevel(field ir.FieldContractIR, parent ir.ParentInput, action ir.RelationWriteAction) ir.NestedWriteLevel {
	rule := field.RelationWriteRule()
	if rule.Allowed(ir.AudienceClient, parent).Permits(action) {
		return ""
	}
	for _, level := range []ir.NestedWriteLevel{ir.NestedConnect, ir.NestedWrite} {
		rule.Level = level
		if rule.Allowed(ir.AudienceClient, parent).Permits(action) {
			return level
		}
	}
	return ""
}

func higherLevel(left, right ir.NestedWriteLevel) ir.NestedWriteLevel {
	rank := map[ir.NestedWriteLevel]int{"": 0, ir.NestedNone: 1, ir.NestedConnect: 2, ir.NestedWrite: 3}
	if rank[right] > rank[left] {
		return right
	}
	return left
}
