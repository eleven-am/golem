package bind

import (
	"fmt"
	"slices"

	compileerr "github.com/eleven-am/golem/go/internal/bindingerr"
	"github.com/eleven-am/golem/go/internal/pagecontract"
	policyir "github.com/eleven-am/golem/go/internal/policy/ir"
	readir "github.com/eleven-am/golem/go/internal/read/ir"
)

// GeneratedPage describes the validated selection, lookahead and continuation
// supplied to a generated list root.
type GeneratedPage struct {
	Request readir.Request
	First   int
	After   string
}

// BindGeneratedPage builds a bounded, forward-only read with a complete key
// suffix. The caller must validate the continuation and authorize the order.
func (b *Binder) BindGeneratedPage(input QueryInput) (GeneratedPage, error) {
	if input.Operation != readir.FindMany {
		return GeneratedPage{}, compileerr.Invariantf("generated page requires findMany")
	}
	model, contract, err := b.model(input.Model)
	if err != nil {
		return GeneratedPage{}, err
	}
	if model.PrimaryKey == nil || len(model.PrimaryKey.Fields) == 0 {
		return GeneratedPage{}, compileerr.Invariantf("generated page requires a primary key")
	}
	defaultSize, modelMaximum := contract.Limits.GeneratedListPageSizes()
	maximum := int(modelMaximum)
	if b.limits.MaxPageSize > 0 {
		maximum = min(maximum, b.limits.MaxPageSize-1)
	}
	first := min(int(defaultSize), maximum)
	var after string
	arguments := make(map[string]any, 3)
	for _, name := range sortedKeys(input.Arguments) {
		value := input.Arguments[name]
		switch name {
		case "where", "orderBy":
			if value != nil {
				arguments[name] = value
			}
		case "first":
			if value != nil {
				first, err = exactInt(value)
				if err != nil {
					return GeneratedPage{}, compileerr.At(err, name)
				}
			}
		case "after":
			if value != nil {
				var ok bool
				after, ok = value.(string)
				if !ok || after == "" {
					return GeneratedPage{}, pagecontract.ErrInvalidKeyset
				}
			}
		default:
			return GeneratedPage{}, compileerr.New(compileerr.KindFieldUnavailable, compileerr.UnavailableArgument, compileerr.Path(name))
		}
	}
	if first < 1 || first > maximum {
		return GeneratedPage{}, compileerr.New(compileerr.KindIntegerRange, compileerr.IntegerPositive, compileerr.Path("first"), compileerr.Model(contract.GraphQLName), compileerr.Bounds(1, maximum))
	}
	primary := make([]policyir.FieldID, 0, len(model.PrimaryKey.Fields))
	for _, field := range model.PrimaryKey.Fields {
		id, err := policyFieldID(field)
		if err != nil {
			return GeneratedPage{}, err
		}
		primary = append(primary, id)
	}
	if len(input.Selections) == 0 {
		anchor, err := readir.NewScalarSelection(primary[0])
		if err != nil {
			return GeneratedPage{}, compileerr.Invariant(err)
		}
		input.Selections = []readir.Selection{anchor}
	}
	arguments["take"] = first + 1
	input.Arguments = arguments
	plain, err := b.Query(input)
	if err != nil {
		return GeneratedPage{}, err
	}

	orders, err := generatedPageOrder(plain.OrderBy(), primary)
	if err != nil {
		return GeneratedPage{}, compileerr.On(compileerr.New(compileerr.KindInvalidValue, compileerr.DetailNone, compileerr.Path("orderBy")), contract.GraphQLName)
	}
	seekable := make(map[policyir.FieldID]bool, len(model.Fields))
	for _, field := range model.Fields {
		if field.Scalar != nil && field.Scalar.Type.SupportsSeek() {
			id, err := policyFieldID(field.ID)
			if err != nil {
				return GeneratedPage{}, err
			}
			seekable[id] = true
		}
	}
	for _, order := range orders {
		if !seekable[order.FieldID()] {
			return GeneratedPage{}, compileerr.On(compileerr.New(compileerr.KindInvalidValue, compileerr.DetailNone, compileerr.Path("orderBy")), contract.GraphQLName)
		}
	}
	selections := plain.Selection()
	readable := make(map[policyir.FieldID]bool, len(selections))
	for _, selection := range selections {
		if selection.Kind() == readir.SelectScalar {
			readable[selection.FieldID()] = true
		}
	}
	for _, order := range orders {
		field := order.FieldID()
		if readable[field] {
			continue
		}
		anchor, err := readir.NewScalarSelection(field)
		if err != nil {
			return GeneratedPage{}, compileerr.Invariant(err)
		}
		selections = append(selections, anchor)
	}
	request := generatedPageReadInput(plain, orders, selections)
	bound, err := readir.NewRequest(request)
	if err != nil {
		return GeneratedPage{}, compileerr.Invariant(err)
	}
	return GeneratedPage{Request: bound, First: first, After: after}, nil
}

func generatedPageReadInput(plain readir.Request, orders []readir.Order, selections []readir.Selection) readir.RequestInput {
	request := readir.RequestInput{
		Operation: readir.FindMany, Model: plain.ModelID(), OrderBy: orders,
		Selection: selections, Projection: plain.ProjectionMode(),
	}
	if where, ok := plain.Where(); ok {
		request.Where = &where
	}
	if take, ok := plain.Take(); ok {
		request.Take = &take
	}
	return request
}

func generatedPageOrder(order []readir.Order, primary []policyir.FieldID) ([]readir.Order, error) {
	if len(primary) == 0 {
		return nil, fmt.Errorf("a generated page requires a primary key")
	}
	seen := make(map[policyir.FieldID]bool, len(order))
	keyIndex := 0
	for _, term := range order {
		field := term.FieldID()
		if seen[field] {
			return nil, fmt.Errorf("order field is repeated")
		}
		seen[field] = true
		if slices.Contains(primary, field) {
			if keyIndex >= len(primary) || field != primary[keyIndex] {
				return nil, fmt.Errorf("primary key fields must form an ordered suffix")
			}
			keyIndex++
		} else if keyIndex != 0 {
			return nil, fmt.Errorf("primary key fields must follow other order fields")
		}
	}
	result := slices.Clone(order)
	for _, field := range primary[keyIndex:] {
		term, err := readir.NewOrder(field, readir.Ascending)
		if err != nil {
			return nil, err
		}
		result = append(result, term)
	}
	return result, nil
}
