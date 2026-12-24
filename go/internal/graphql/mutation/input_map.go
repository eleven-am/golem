package mutation

import (
	"github.com/eleven-am/golem/go/golem"
	compileerr "github.com/eleven-am/golem/go/internal/bindingerr"
	compilerir "github.com/eleven-am/golem/go/internal/compiler/ir"
	readir "github.com/eleven-am/golem/go/internal/read/ir"
)

// LowerValues binds the already-coerced argument map of one validated
// generated GraphQL mutation root. Presence is retained by map membership:
// omitted create fields are absent while an explicit nil becomes create-null.
func (binder *MapBinder) LowerValues(operation RootOperation, model compilerir.ModelID, arguments map[string]any, selection []readir.Selection) (Request, error) {
	if binder == nil || binder.query == nil {
		return Request{}, compileerr.Invariantf("mutation binder is absent")
	}
	request, err := binder.lowerValues(operation, model, arguments, selection)
	if err != nil {
		return Request{}, compileerr.On(err, binder.contracts[model].GraphQLName)
	}
	return request, nil
}

func (binder *MapBinder) lowerValues(operation RootOperation, model compilerir.ModelID, arguments map[string]any, selection []readir.Selection) (Request, error) {
	state := mapInputState{binder: binder}
	root := MapRootInput{Operation: operation, Model: model, Selection: append([]readir.Selection(nil), selection...)}
	required := map[string]bool{}
	_, versioned := binder.versioned[model]
	switch operation {
	case Create:
		required["data"] = true
	case Update:
		required["where"], required["data"] = true, true
		if versioned {
			required["expectedVersion"] = true
		}
	case Upsert:
		required["where"], required["create"], required["update"] = true, true, true
		if versioned {
			required["expectation"] = true
		}
	case Delete:
		required["where"] = true
		if versioned {
			required["expectedVersion"] = true
		}
	case UpdateMany:
		if versioned {
			return Request{}, compileerr.New(compileerr.KindNotAllowedHere, compileerr.NotAllowedVersionedBatch)
		}
		required["where"], required["data"] = true, true
	case DeleteMany:
		if versioned {
			return Request{}, compileerr.New(compileerr.KindNotAllowedHere, compileerr.NotAllowedVersionedBatch)
		}
		required["where"] = true
	default:
		return Request{}, compileerr.Invariantf("unsupported mutation root operation %d", operation)
	}
	for _, name := range sortedMapKeys(arguments) {
		if !required[name] {
			return Request{}, compileerr.New(compileerr.KindFieldUnavailable, compileerr.UnavailableArgument, compileerr.Path(name))
		}
	}
	for _, name := range sortedRequired(required) {
		value, present := arguments[name]
		if !present {
			return Request{}, compileerr.New(compileerr.KindRequired, compileerr.DetailNone, compileerr.Path(name))
		}
		if value == nil {
			return Request{}, compileerr.New(compileerr.KindNullNotAllowed, compileerr.DetailNone, compileerr.Path(name))
		}
	}
	root.Where = arguments["where"]
	if versioned {
		switch operation {
		case Update, Delete:
			value, ok := arguments["expectedVersion"].(int64)
			if !ok {
				return Request{}, compileerr.New(compileerr.KindInvalidValue, compileerr.ValueWrongKind, compileerr.Path("expectedVersion"), compileerr.Type("BigInt"))
			}
			if value <= 0 {
				return Request{}, compileerr.New(compileerr.KindIntegerRange, compileerr.IntegerVersion, compileerr.Path("expectedVersion"))
			}
			claim := golem.ExpectVersion(value)
			root.ExistingVersion = &claim
		case Upsert:
			claim, expectationErr := concurrencyExpectation(arguments["expectation"])
			if expectationErr != nil {
				return Request{}, compileerr.At(expectationErr, "expectation")
			}
			root.ConcurrencyExpectation = &claim
		}
	}
	var err error
	switch operation {
	case Create:
		root.Data, err = state.input(model, CreateInput, arguments["data"], nil, 1)
		err = compileerr.At(err, "data")
	case Update:
		root.Data, err = state.input(model, UpdateInput, arguments["data"], nil, 1)
		err = compileerr.At(err, "data")
	case Upsert:
		root.Create, err = state.input(model, CreateInput, arguments["create"], nil, 1)
		err = compileerr.At(err, "create")
		if err == nil {
			root.Update, err = state.input(model, UpdateInput, arguments["update"], nil, 1)
			err = compileerr.At(err, "update")
		}
	case UpdateMany:
		root.Data, err = state.input(model, UpdateManyInput, arguments["data"], nil, 1)
		err = compileerr.At(err, "data")
	}
	if err != nil {
		return Request{}, err
	}
	return binder.Lower(root)
}

func concurrencyExpectation(raw any) (golem.ConcurrencyExpectation, error) {
	object, ok := raw.(map[string]any)
	if !ok || len(object) != 1 {
		return golem.ConcurrencyExpectation{}, compileerr.New(compileerr.KindExactlyOne, compileerr.DetailNone)
	}
	if version, present := object["version"]; present {
		value, valid := version.(int64)
		if !valid {
			return golem.ConcurrencyExpectation{}, compileerr.New(compileerr.KindInvalidValue, compileerr.ValueWrongKind, compileerr.Path("version"), compileerr.Type("BigInt"))
		}
		if value <= 0 {
			return golem.ConcurrencyExpectation{}, compileerr.New(compileerr.KindIntegerRange, compileerr.IntegerVersion, compileerr.Path("version"))
		}
		return golem.ExpectExisting(value), nil
	}
	if absent, present := object["absent"]; present {
		value, valid := absent.(bool)
		if !valid || !value {
			return golem.ConcurrencyExpectation{}, compileerr.New(compileerr.KindNotAllowedHere, compileerr.NotAllowedMustBeTrue, compileerr.Path("absent"))
		}
		return golem.ExpectAbsent(), nil
	}
	return golem.ConcurrencyExpectation{}, compileerr.New(compileerr.KindFieldUnavailable, compileerr.UnavailableInput)
}

func (binder *MapBinder) CustomInput(kind InputKind, model compilerir.ModelID, raw any) (golem.FrozenMutationInput, error) {
	if binder == nil || binder.query == nil || kind < CreateInput || kind > UpdateManyInput {
		return golem.FrozenMutationInput{}, compileerr.Invariantf("custom mutation input binder or input kind is invalid")
	}
	mapped, err := (&mapInputState{binder: binder}).input(model, kind, raw, nil, 1)
	if err != nil {
		return golem.FrozenMutationInput{}, err
	}
	frozen, err := (&lowerer{limits: normalizeLimits(binder.limits)}).input(mapped, kind, mapped.Model, 1)
	if err != nil {
		return golem.FrozenMutationInput{}, err
	}
	if frozen == nil {
		return golem.FrozenMutationInput{}, compileerr.Invariantf("custom mutation frozen input is absent")
	}
	return *frozen, nil
}
