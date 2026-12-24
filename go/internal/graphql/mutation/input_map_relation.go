package mutation

import (
	"github.com/eleven-am/golem/go/golem"
	compileerr "github.com/eleven-am/golem/go/internal/bindingerr"
	compilerir "github.com/eleven-am/golem/go/internal/compiler/ir"
)

func (state *mapInputState) relation(parent compilerir.ModelDeclIR, field compilerir.FieldIR, fieldContract compilerir.FieldContractIR, kind InputKind, raw any, depth int) ([]Relation, error) {
	if field.Relation == nil {
		return nil, compileerr.Invariantf("mutation field %s is not relational", field.ID)
	}
	edge, ok := state.binder.relations[field.Relation.RelationID]
	if !ok {
		return nil, compileerr.Invariantf("mutation relation %s is absent", field.Relation.RelationID)
	}
	targetID := edge.TargetModel
	back := edge.InverseField
	if field.Relation.Role == compilerir.RelationInverse {
		targetID = edge.SourceModel
		value := edge.SourceField
		back = &value
	}
	excluded := map[compilerir.FieldID]bool{}
	if back != nil {
		excluded[*back] = true
	}
	if field.Relation.Role == compilerir.RelationInverse {
		for _, local := range edge.LocalFields {
			excluded[local] = true
		}
	}
	envelope, ok := raw.(map[string]any)
	if !ok {
		return nil, compileerr.New(compileerr.KindInvalidValue, compileerr.ValueWrongShape)
	}
	if len(envelope) == 0 {
		return nil, compileerr.New(compileerr.KindEmpty, compileerr.DetailNone)
	}
	many := field.Relation.Kind == compilerir.RelationHasMany
	for _, name := range sortedMapKeys(envelope) {
		if _, known := compilerir.RelationWriteActionNamed(name); !known {
			return nil, compileerr.New(compileerr.KindOperatorUnsupported, compileerr.OperatorNotSupported, compileerr.Path(name))
		}
	}
	permission := clientRelationPermission(fieldContract, kind)
	var result []Relation
	for _, writeAction := range compilerir.RelationWriteActions() {
		name, action := writeAction.GraphQLName(), golem.MutationRelationAction(writeAction)
		value, present := envelope[name]
		if !present {
			continue
		}
		if !permission.Permits(writeAction) {
			return nil, compileerr.New(compileerr.KindFieldUnavailable, compileerr.UnavailableInput, compileerr.Path(name))
		}
		if kind == CreateInput && action > golem.MutationRelationConnectOrCreate {
			return nil, compileerr.New(compileerr.KindNotAllowedHere, compileerr.NotAllowedNestedInCreate, compileerr.Path(name))
		}
		_, targetVersioned := state.binder.versioned[targetID]
		writesExistingTarget := action == golem.MutationRelationUpdate || action == golem.MutationRelationUpdateMany || action == golem.MutationRelationUpsert || action == golem.MutationRelationDelete || action == golem.MutationRelationDeleteMany
		writesVersionedInverseOwner := field.Relation.Role == compilerir.RelationInverse && (action == golem.MutationRelationConnect || action == golem.MutationRelationConnectOrCreate || action == golem.MutationRelationDisconnect || action == golem.MutationRelationSet)
		if targetVersioned && (writesExistingTarget || writesVersionedInverseOwner) {
			return nil, compileerr.New(compileerr.KindNotAllowedHere, compileerr.NotAllowedNestedNeedsExpectation, compileerr.Path(name))
		}
		if !many && (action == golem.MutationRelationCreateMany || action == golem.MutationRelationSet || action == golem.MutationRelationUpdateMany || action == golem.MutationRelationDeleteMany) {
			return nil, compileerr.New(compileerr.KindNotAllowedHere, compileerr.NotAllowedNestedToOne, compileerr.Path(name))
		}
		entries, err := state.relationEntries(targetID, action, many, value, excluded, depth)
		if err != nil {
			return nil, compileerr.At(err, name)
		}
		result = append(result, Relation{
			Field: golem.FieldID(mustIdentity(field.ID)), Relation: golem.RelationID(mustIdentity(edge.ID)),
			TargetModel: golem.ModelID(mustIdentity(targetID)), Action: action, Entries: entries,
		})
	}
	return result, nil
}

func (state *mapInputState) relationEntries(target compilerir.ModelID, action golem.MutationRelationAction, many bool, raw any, excluded map[compilerir.FieldID]bool, depth int) ([]RelationEntry, error) {
	if raw == nil {
		return nil, compileerr.New(compileerr.KindNullNotAllowed, compileerr.DetailNone)
	}
	if !many && (action == golem.MutationRelationDisconnect || action == golem.MutationRelationDelete) {
		flag, ok := raw.(bool)
		if !ok || !flag {
			return nil, compileerr.New(compileerr.KindNotAllowedHere, compileerr.NotAllowedMustBeTrue)
		}
		return []RelationEntry{{}}, nil
	}
	items := []any{raw}
	if many {
		var ok bool
		items, ok = raw.([]any)
		if !ok {
			return nil, compileerr.New(compileerr.KindInvalidValue, compileerr.ValueWrongShape)
		}
		if len(items) > state.binder.limits.MaxListItems {
			return nil, limitError("MaxListItems", state.binder.limits.MaxListItems)
		}
		if action == golem.MutationRelationSet && len(items) == 0 {
			return []RelationEntry{}, nil
		}
		if len(items) == 0 {
			return nil, compileerr.New(compileerr.KindEmpty, compileerr.DetailNone)
		}
	}
	if err := state.consume(len(items)); err != nil {
		return nil, err
	}
	entries := make([]RelationEntry, len(items))
	for index, item := range items {
		entry, err := state.relationEntry(target, action, many, item, excluded, depth)
		if err != nil {
			if !many {
				return nil, err
			}
			return nil, compileerr.At(err, compileerr.Index("", index))
		}
		entries[index] = entry
	}
	return entries, nil
}

func (state *mapInputState) relationEntry(target compilerir.ModelID, action golem.MutationRelationAction, many bool, raw any, excluded map[compilerir.FieldID]bool, depth int) (RelationEntry, error) {
	object := func(required ...string) (map[string]any, error) {
		value, ok := raw.(map[string]any)
		if !ok {
			return nil, compileerr.New(compileerr.KindInvalidValue, compileerr.ValueWrongShape)
		}
		for _, name := range required {
			if item, present := value[name]; !present || item == nil {
				return nil, compileerr.New(compileerr.KindRequired, compileerr.DetailNone, compileerr.Path(name))
			}
		}
		if len(value) != len(required) {
			return nil, compileerr.New(compileerr.KindInvalidValue, compileerr.ValueWrongShape)
		}
		return value, nil
	}
	switch action {
	case golem.MutationRelationCreate, golem.MutationRelationCreateMany:
		input, err := state.input(target, CreateInput, raw, excluded, depth)
		if err != nil {
			return RelationEntry{}, err
		}
		return RelationEntry{Create: input}, nil
	case golem.MutationRelationConnect, golem.MutationRelationDisconnect, golem.MutationRelationSet, golem.MutationRelationDelete:
		targetValue, err := state.target(target, raw)
		if err != nil {
			return RelationEntry{}, err
		}
		return RelationEntry{Target: targetValue}, nil
	case golem.MutationRelationConnectOrCreate:
		value, err := object("where", "create")
		if err != nil {
			return RelationEntry{}, err
		}
		targetValue, err := state.target(target, value["where"])
		if err != nil {
			return RelationEntry{}, compileerr.At(err, "where")
		}
		create, err := state.input(target, CreateInput, value["create"], excluded, depth)
		if err != nil {
			return RelationEntry{}, compileerr.At(err, "create")
		}
		return RelationEntry{Target: targetValue, Create: create}, nil
	case golem.MutationRelationUpdate:
		if many {
			value, err := object("where", "data")
			if err != nil {
				return RelationEntry{}, err
			}
			targetValue, err := state.target(target, value["where"])
			if err != nil {
				return RelationEntry{}, compileerr.At(err, "where")
			}
			update, err := state.input(target, UpdateInput, value["data"], excluded, depth)
			if err != nil {
				return RelationEntry{}, compileerr.At(err, "data")
			}
			return RelationEntry{Target: targetValue, Update: update}, nil
		}
		update, err := state.input(target, UpdateInput, raw, excluded, depth)
		if err != nil {
			return RelationEntry{}, err
		}
		return RelationEntry{Update: update}, nil
	case golem.MutationRelationUpdateMany:
		value, err := object("where", "data")
		if err != nil {
			return RelationEntry{}, err
		}
		predicate, err := state.predicate(target, value["where"])
		if err != nil {
			return RelationEntry{}, compileerr.At(err, "where")
		}
		update, err := state.input(target, UpdateManyInput, value["data"], nil, depth)
		if err != nil {
			return RelationEntry{}, compileerr.At(err, "data")
		}
		return RelationEntry{Predicate: predicate, Update: update}, nil
	case golem.MutationRelationUpsert:
		required := []string{"create", "update"}
		if many {
			required = []string{"where", "create", "update"}
		}
		value, err := object(required...)
		if err != nil {
			return RelationEntry{}, err
		}
		var targetValue *golem.FrozenMutationTarget
		if where, present := value["where"]; present {
			targetValue, err = state.target(target, where)
			if err != nil {
				return RelationEntry{}, compileerr.At(err, "where")
			}
		}
		create, err := state.input(target, CreateInput, value["create"], excluded, depth)
		if err != nil {
			return RelationEntry{}, compileerr.At(err, "create")
		}
		update, err := state.input(target, UpdateInput, value["update"], excluded, depth)
		if err != nil {
			return RelationEntry{}, compileerr.At(err, "update")
		}
		return RelationEntry{Target: targetValue, Create: create, Update: update}, nil
	case golem.MutationRelationDeleteMany:
		predicate, err := state.predicate(target, raw)
		if err != nil {
			return RelationEntry{}, err
		}
		return RelationEntry{Predicate: predicate}, nil
	default:
		return RelationEntry{}, compileerr.Invariantf("unsupported nested mutation action %d", action)
	}
}
