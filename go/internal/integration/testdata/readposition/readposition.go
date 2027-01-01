package readposition

import "github.com/eleven-am/golem/go/golem"

// Freeze exercises retained runtime position inputs without app-facing read options.
func Freeze[M any](descriptor golem.ModelDescriptor[M], cursor *golem.UniqueSelectorValue[M], skip *int, options ...golem.ReadOption[M]) (golem.FrozenReadRequest, error) {
	base, err := golem.FreezeFindMany(descriptor, options...)
	if err != nil {
		return golem.FrozenReadRequest{}, err
	}
	input := golem.RuntimeReadRequestInput{
		Operation: base.Operation(), Model: base.ModelID(), Skip: skip,
		Distinct: base.Distinct(), Projection: base.ProjectionMode(), Omit: base.Omitted(),
	}
	if where, ok := base.Where(); ok {
		input.Where = &where
	}
	if take, ok := base.Take(); ok {
		input.Take = &take
	}
	for _, order := range base.OrderBy() {
		input.OrderBy = append(input.OrderBy, golem.RuntimeReadOrderInput{Field: order.FieldID(), Direction: order.Direction()})
	}
	for _, selection := range base.Selection() {
		member := golem.RuntimeReadSelectionInput{
			Kind: golem.RuntimeReadScalar, Field: selection.FieldID(), Relation: selection.RelationID(),
			Target: selection.TargetModelID(), Occurrence: selection.OccurrenceID(),
		}
		if selection.IsRelation() {
			member.Kind = golem.RuntimeReadRelation
		} else if selection.IsRelationCount() {
			member.Kind = golem.RuntimeReadRelationCount
		}
		if request, ok := selection.Request(); ok {
			member.Request = &request
		}
		input.Selection = append(input.Selection, member)
	}
	if cursor != nil {
		unique, err := golem.FreezeFindUnique(descriptor, *cursor)
		if err != nil {
			return golem.FrozenReadRequest{}, err
		}
		selector, _ := unique.Selector()
		where, _ := unique.Where()
		input.Cursor = &golem.RuntimeReadCursorInput{
			Selector: golem.RuntimeReadSelectorInput{Model: selector.ModelID(), Key: selector.KeyID(), Fields: selector.Fields()},
			Where:    where,
		}
	}
	return golem.RuntimeFreezeReadRequest(input)
}
