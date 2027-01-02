package model

import (
	"fmt"
	"go/token"
	"strings"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
)

func emitPackage(spec PackageSpec, models []ir.ModelDeclIR, modelByID map[ir.ModelID]ir.ModelDeclIR, enumByID map[ir.EnumID]ir.EnumIR, relations map[ir.RelationID]ir.RelationIR, contracts map[ir.ModelID]ir.ModelContractIR, golemPath string, stamp *FinalStamp) ([]File, []Symbol, error) {
	if err := validatePackageModels(models, contracts); err != nil {
		return nil, nil, err
	}
	if stamp == nil {
		file, symbols, err := emitModelFile(spec, BootstrapFilename, models, models, modelByID, enumByID, relations, contracts, golemPath, nil)
		return []File{file}, symbols, err
	}
	files := make([]File, 0, len(models)+1)
	var symbols []Symbol
	for _, model := range models {
		filename := "zz_golem_model_" + strings.ToLower(model.Go.Name) + "_" + string(model.ID) + ".gen.go"
		file, modelSymbols, err := emitModelFile(spec, filename, []ir.ModelDeclIR{model}, nil, modelByID, enumByID, relations, contracts, golemPath, stamp)
		if err != nil {
			return nil, nil, err
		}
		files = append(files, file)
		symbols = append(symbols, modelSymbols...)
	}
	descriptors, _, err := emitModelFile(spec, "zz_golem_model_descriptors.gen.go", nil, models, modelByID, enumByID, relations, contracts, golemPath, stamp)
	if err != nil {
		return nil, nil, err
	}
	return append(files, descriptors), symbols, nil
}

func validatePackageModels(models []ir.ModelDeclIR, contracts map[ir.ModelID]ir.ModelContractIR) error {
	namespaces := make(map[string]ir.ModelID, len(models))
	for _, model := range models {
		namespace := plural(model.LogicalName)
		if !token.IsIdentifier(namespace) || !token.IsIdentifier(model.Go.Name) {
			return fmt.Errorf("model codegen: model %s has invalid generated Go identifiers", model.ID)
		}
		if prior, exists := namespaces[namespace]; exists {
			return fmt.Errorf("model codegen: namespace %q collides for models %s and %s", namespace, prior, model.ID)
		}
		namespaces[namespace] = model.ID
		members := map[string]string{
			"Where": "read method", "OrderBy": "read method", "Take": "read method",
			"Distinct": "read method", "Select": "read method", "All": "read method", "Include": "read method", "Omit": "read method",
			"Create": "mutation input method", "Update": "mutation input method",
			"CountAll": "analytics method", "Aggregate": "analytics method", "AggregateWhere": "analytics method", "AggregateSelect": "analytics method",
			"GroupBy": "analytics method", "GroupDimensions": "analytics method", "GroupMeasures": "analytics method", "GroupWhere": "analytics method",
			"GroupHaving": "analytics method", "GroupOrderBy": "analytics method", "GroupTake": "analytics method", "GroupSkip": "analytics method",
		}
		if !modelUsesOptimisticConcurrency(model) {
			members["UpdateMany"] = "mutation input method"
		}
		if contracts[model.ID].ScopedReads {
			members["Scope"] = "scoped-read method"
		}
		if len(systemOwnedFields(model, contracts[model.ID])) != 0 {
			members["System"] = "system-field namespace method"
		}
		for _, field := range model.Fields {
			if fieldIsHidden(field.ID, contracts[model.ID]) {
				continue
			}
			if prior := members[field.GoName]; prior != "" {
				return fmt.Errorf("model codegen: namespace %s member %q collides between %s and field", namespace, field.GoName, prior)
			}
			members[field.GoName] = "field"
		}
		for _, selector := range orderedSelectors(contracts[model.ID], model) {
			name := generatedSelectorName(selector, model)
			if !token.IsIdentifier(name) {
				return fmt.Errorf("model codegen: namespace %s selector %s has invalid generated Go identifier %q", namespace, selector.KeyID, name)
			}
			if prior := members[name]; prior != "" {
				return fmt.Errorf("model codegen: namespace %s member %q collides between %s and selector %s", namespace, name, prior, selector.KeyID)
			}
			members[name] = "selector"
		}
		if contracts[model.ID].Aggregation != nil {
			for _, dimension := range contracts[model.ID].Aggregation.RelationDimensions {
				name := exportedName(dimension.Name)
				if !token.IsIdentifier(name) || members[name] != "" {
					return fmt.Errorf("model codegen: relation dimension %q collides in namespace %s", dimension.Name, namespace)
				}
				members[name] = "relation dimension"
			}
		}
	}

	return nil
}
