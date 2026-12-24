package mutation

import (
	"sort"

	"github.com/eleven-am/golem/go/golem"
	compileerr "github.com/eleven-am/golem/go/internal/bindingerr"
	compilerir "github.com/eleven-am/golem/go/internal/compiler/ir"
)

type mapInputState struct {
	binder *MapBinder
	nodes  int
}

func (state *mapInputState) input(modelID compilerir.ModelID, kind InputKind, raw any, excluded map[compilerir.FieldID]bool, depth int) (*Input, error) {
	if depth > state.binder.limits.MaxInputDepth {
		return nil, limitError("MaxInputDepth", state.binder.limits.MaxInputDepth)
	}
	model, contract, ok := state.model(modelID)
	if !ok {
		return nil, compileerr.Invariantf("mutation model %s is absent or unexposed", modelID)
	}
	object, ok := raw.(map[string]any)
	if !ok {
		return nil, compileerr.New(compileerr.KindInvalidValue, compileerr.ValueWrongShape, compileerr.Model(contract.GraphQLName))
	}
	if err := state.consume(1 + len(object)); err != nil {
		return nil, err
	}
	result := &Input{Kind: kind, Model: golem.ModelID(mustIdentity(modelID))}
	for _, name := range sortedMapKeys(object) {
		field, fieldContract, found := mutationField(model, contract, name)
		if !found || excluded[field.ID] || mutationFieldRefusal(field, fieldContract, kind) || state.runtimeOwned(modelID, field) {
			return nil, compileerr.New(compileerr.KindFieldUnavailable, compileerr.UnavailableInput, compileerr.Path(name), compileerr.Model(contract.GraphQLName))
		}
		if field.Scalar != nil {
			scalar, err := state.scalar(modelID, field, kind, object[name])
			if err != nil {
				return nil, compileerr.On(compileerr.At(err, name), contract.GraphQLName)
			}
			result.Scalars = append(result.Scalars, scalar)
			continue
		}
		if kind == UpdateManyInput {
			return nil, compileerr.New(compileerr.KindNotAllowedHere, compileerr.NotAllowedBatchRelation, compileerr.Path(name), compileerr.Model(contract.GraphQLName))
		}
		relations, err := state.relation(model, field, fieldContract, kind, object[name], depth+1)
		if err != nil {
			return nil, compileerr.On(compileerr.At(err, name), contract.GraphQLName)
		}
		result.Relations = append(result.Relations, relations...)
	}
	if kind != CreateInput {
		if !model.OffersRelationUpdates() && len(result.Relations) != 0 {
			return nil, compileerr.New(compileerr.KindNotAllowedHere, compileerr.NotAllowedVersionedRelation, compileerr.Model(contract.GraphQLName))
		}
	}
	if kind != CreateInput && len(result.Scalars) == 0 && len(result.Relations) == 0 {
		return nil, compileerr.New(compileerr.KindEmpty, compileerr.DetailNone, compileerr.Model(contract.GraphQLName))
	}
	return result, nil
}

func (state *mapInputState) scalar(model compilerir.ModelID, field compilerir.FieldIR, kind InputKind, raw any) (Scalar, error) {
	publicField := golem.FieldID(mustIdentity(field.ID))
	if kind == CreateInput {
		if raw == nil {
			if field.Scalar == nil || !field.Scalar.Nullable {
				return Scalar{}, compileerr.New(compileerr.KindNullNotAllowed, compileerr.DetailNone)
			}
			return Scalar{Field: publicField, Operation: golem.MutationFieldNull}, nil
		}
		value, err := state.binder.query.MutationValue(model, field.ID, raw)
		if err != nil {
			return Scalar{}, err
		}
		return Scalar{Field: publicField, Operation: golem.MutationFieldCreate, Value: value}, nil
	}
	envelope, ok := raw.(map[string]any)
	if !ok || len(envelope) != 1 {
		return Scalar{}, compileerr.New(compileerr.KindExactlyOne, compileerr.DetailNone)
	}
	name := sortedMapKeys(envelope)[0]
	value := envelope[name]
	operation := map[string]golem.MutationFieldOperation{
		"set": golem.MutationFieldSet, "setNull": golem.MutationFieldNull,
		"increment": golem.MutationFieldIncrement, "decrement": golem.MutationFieldDecrement,
	}[name]
	if operation == 0 {
		return Scalar{}, compileerr.New(compileerr.KindOperatorUnsupported, compileerr.OperatorNotSupported, compileerr.Path(name))
	}
	if operation == golem.MutationFieldNull {
		if field.Scalar == nil || !field.Scalar.Nullable {
			return Scalar{}, compileerr.New(compileerr.KindNullNotAllowed, compileerr.DetailNone)
		}
		flag, valid := value.(bool)
		if !valid || !flag {
			return Scalar{}, compileerr.New(compileerr.KindNotAllowedHere, compileerr.NotAllowedMustBeTrue, compileerr.Path(name))
		}
		return Scalar{Field: publicField, Operation: operation}, nil
	}
	if value == nil {
		return Scalar{}, compileerr.New(compileerr.KindNullNotAllowed, compileerr.DetailNone, compileerr.Path(name))
	}
	if (operation == golem.MutationFieldIncrement || operation == golem.MutationFieldDecrement) && !numericLogical(field.Scalar.Type.Kind) {
		return Scalar{}, compileerr.New(compileerr.KindNotAllowedHere, compileerr.NotAllowedNumericOnly, compileerr.Path(name))
	}
	exact, err := state.binder.query.MutationValue(model, field.ID, value)
	if err != nil {
		return Scalar{}, compileerr.At(err, name)
	}
	return Scalar{Field: publicField, Operation: operation, Value: exact}, nil
}

func (state *mapInputState) target(model compilerir.ModelID, raw any) (*golem.FrozenMutationTarget, error) {
	value, err := state.binder.Target(model, raw, "")
	if err != nil {
		return nil, err
	}
	return &value, nil
}

func (state *mapInputState) predicate(model compilerir.ModelID, raw any) (*golem.FrozenPredicate, error) {
	condition, err := state.binder.query.WhereAt(model, raw, "")
	if err != nil {
		return nil, err
	}
	value, err := state.binder.query.FreezePredicate(condition)
	if err != nil {
		return nil, err
	}
	return &value, nil
}

func (state *mapInputState) model(id compilerir.ModelID) (compilerir.ModelDeclIR, compilerir.ModelContractIR, bool) {
	model, modelOK := state.binder.models[id]
	contract, contractOK := state.binder.contracts[id]
	return model, contract, modelOK && contractOK && contract.Exposed
}

func (state *mapInputState) consume(nodes int) error {
	state.nodes += nodes
	if state.nodes > state.binder.limits.MaxInputNodes {
		return limitError("MaxInputNodes", state.binder.limits.MaxInputNodes)
	}
	return nil
}

func mutationField(model compilerir.ModelDeclIR, contract compilerir.ModelContractIR, name string) (compilerir.FieldIR, compilerir.FieldContractIR, bool) {
	var fieldContract compilerir.FieldContractIR
	found := false
	for _, candidate := range contract.Fields {
		if candidate.GraphQLName == name {
			fieldContract, found = candidate, true
			break
		}
	}
	if !found {
		return compilerir.FieldIR{}, compilerir.FieldContractIR{}, false
	}
	for _, field := range model.Fields {
		if field.ID == fieldContract.FieldID {
			return field, fieldContract, true
		}
	}
	return compilerir.FieldIR{}, compilerir.FieldContractIR{}, false
}

func mutationFieldRefusal(field compilerir.FieldIR, contract compilerir.FieldContractIR, kind InputKind) bool {
	if field.Relation != nil {
		return !clientRelationPermission(contract, kind).Any()
	}
	for _, mode := range contract.Modes {
		if mode == compilerir.ModeHidden || mode == compilerir.ModeInternal || mode == compilerir.ModeReadOnly || mode == compilerir.ModeSystem {
			return true
		}
		if mode == compilerir.ModeImmutable && kind != CreateInput {
			return true
		}
	}
	return field.Scalar != nil && (field.Scalar.DatabaseReadOnly || field.Scalar.Generation != nil || field.Scalar.Updated)
}

// clientRelationPermission is the owner's client rule for a relation field
// inside an input of kind.
func clientRelationPermission(contract compilerir.FieldContractIR, kind InputKind) compilerir.RelationWritePermission {
	parent := compilerir.ParentUpdate
	if kind == CreateInput {
		parent = compilerir.ParentCreate
	}
	return contract.RelationWriteRule().Allowed(compilerir.AudienceClient, parent)
}

func (state *mapInputState) runtimeOwned(model compilerir.ModelID, field compilerir.FieldIR) bool {
	concurrency, enabled := state.binder.versioned[model]
	return enabled && field.ID == concurrency
}

func limitError(name string, maximum int) error {
	return compileerr.New(compileerr.KindInputLimit, compileerr.DetailNone, compileerr.Limit(name, maximum))
}

func sortedRequired(values map[string]bool) []string {
	result := make([]string, 0, len(values))
	for key := range values {
		result = append(result, key)
	}
	sort.Strings(result)
	return result
}

func numericLogical(kind compilerir.LogicalTypeKind) bool {
	return kind == compilerir.TypeInt16 || kind == compilerir.TypeInt32 || kind == compilerir.TypeInt64 || kind == compilerir.TypeFloat32 || kind == compilerir.TypeFloat64 || kind == compilerir.TypeDecimal
}

func sortedMapKeys(value map[string]any) []string {
	result := make([]string, 0, len(value))
	for key := range value {
		result = append(result, key)
	}
	sort.Strings(result)
	return result
}

func mustIdentity[T ~string](value T) [16]byte {
	parsed, _ := fixedID(string(value))
	return parsed
}
