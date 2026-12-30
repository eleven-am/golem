package catalog

import (
	"fmt"
	"strings"

	graphqlschema "github.com/eleven-am/golem/go/internal/graphql/schema"
	"github.com/vektah/gqlparser/v2/ast"
)

func (encoder *schemaEncoder) checkDescription(description, name, coordinate string, position *ast.Position) error {
	if !encoder.requireDocumentation || graphqlschema.MeaningfulDescription(description, name) {
		return nil
	}
	if position != nil {
		return fmt.Errorf("%s:%d: %s requires a meaningful description", position.Src.Name, position.Line, coordinate)
	}
	return fmt.Errorf("%s requires a meaningful GraphQL description", coordinate)
}

func describeShape(shape JSONSchema, description string) {
	description = strings.TrimSpace(description)
	if description == "" {
		return
	}
	if previous, _ := shape["description"].(string); previous != "" && previous != description {
		description += "\n\n" + previous
	}
	shape["description"] = description
}

func (encoder *schemaEncoder) describeVariables(field *ast.Field, parent string) error {
	for _, argument := range field.Arguments {
		definition := field.Definition.Arguments.ForName(argument.Name)
		coordinate := parent + "." + field.Name + "(" + argument.Name + ")"
		if err := encoder.describeValue(argument.Value, definition.Type, definition.Description, argument.Name, coordinate); err != nil {
			return err
		}
	}
	return nil
}

func (encoder *schemaEncoder) describeValue(value *ast.Value, typ *ast.Type, description, name, coordinate string) error {
	switch value.Kind {
	case ast.Variable:
		if err := encoder.checkDescription(description, name, coordinate, value.Position); err != nil {
			return err
		}
		encoder.recordVariable(value.Raw, description)
	case ast.ListValue:
		if typ.Elem == nil {
			return nil // An opaque scalar has no documented element declaration.
		}
		for _, child := range value.Children {
			if err := encoder.describeValue(child.Value, typ.Elem, description, name, coordinate); err != nil {
				return err
			}
		}
	case ast.ObjectValue:
		definition := encoder.schema.Types[typ.Name()]
		for _, child := range value.Children {
			member := definition.Fields.ForName(child.Name)
			if member == nil {
				continue // A custom scalar can also accept an object literal.
			}
			if err := encoder.describeValue(child.Value, member.Type, member.Description, member.Name, definition.Name+"."+member.Name); err != nil {
				return err
			}
		}
	}
	return nil
}

func (encoder *schemaEncoder) describeDirectiveVariables(directives ast.DirectiveList) {
	for _, directive := range directives {
		condition := directive.Arguments.ForName("if").Value
		if condition.Kind != ast.Variable {
			continue
		}
		description := "Includes the conditional selection when true."
		if directive.Name == "skip" {
			description = "Skips the conditional selection when true."
		}
		encoder.recordVariable(condition.Raw, description)
	}
}

func (encoder *schemaEncoder) recordVariable(name, description string) {
	description = strings.TrimSpace(description)
	if description == "" {
		return
	}
	if previous, found := encoder.variableDescriptions[name]; !found {
		encoder.variableDescriptions[name] = description
	} else if previous != description {
		encoder.variableDescriptions[name] = ""
	}
}
