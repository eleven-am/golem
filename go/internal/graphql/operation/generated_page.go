package operation

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"

	"github.com/eleven-am/golem/go/golem"
	compileerr "github.com/eleven-am/golem/go/internal/bindingerr"
	compilerir "github.com/eleven-am/golem/go/internal/compiler/ir"
	graphqlbind "github.com/eleven-am/golem/go/internal/graphql/bind"
	selectset "github.com/eleven-am/golem/go/internal/graphql/select"
	"github.com/eleven-am/golem/go/internal/pagecontract"
	policyir "github.com/eleven-am/golem/go/internal/policy/ir"
	readir "github.com/eleven-am/golem/go/internal/read/ir"
	"github.com/vektah/gqlparser/v2/ast"
)

// GeneratedPage describes the response envelope and the continuation of an
// already bound generated list.
type GeneratedPage struct {
	first  int
	keyset pagecontract.KeysetRequest
	fields []generatedPageField
}

type generatedPageField struct {
	name  string
	key   string
	slots []selectset.Slot
}

func (c *Compiler) compileGeneratedPage(root rootField, selection selectset.Request, variables map[string]any) (ReadRoot, error) {
	fields, err := expandRoots(root.selections, selection.Fragments, variables, map[string]bool{})
	if err != nil {
		return ReadRoot{}, err
	}
	var groups []ast.SelectionSet
	for _, field := range fields {
		if field.field.Name == "items" {
			groups = append(groups, field.selections)
		}
	}
	projected, slots, err := selectset.CompileModelGroups(selection, groups)
	if err != nil {
		return ReadRoot{}, err
	}
	arguments, err := values(root.field, variables)
	if err != nil {
		return ReadRoot{}, err
	}
	page, err := c.binder.BindGeneratedPage(graphqlbind.QueryInput{
		Operation: readir.FindMany, Model: selection.Model, Arguments: arguments, Selections: projected,
	})
	if err != nil {
		return ReadRoot{}, err
	}
	keyset, err := makeGeneratedKeyset(root.field.Name, c.keysetRevision, page)
	if err != nil {
		return ReadRoot{}, err
	}
	request := page.Request
	if page.After != "" {
		position, err := pagecontract.DecodeKeyset(keyset, page.After)
		if err != nil {
			return ReadRoot{}, err
		}
		request, err = c.binder.SeekGeneratedPage(selection.Model, page, position)
		if err != nil {
			return ReadRoot{}, err
		}
	}
	envelope := &GeneratedPage{first: page.First, keyset: keyset}
	group := 0
	for _, field := range fields {
		result := generatedPageField{name: field.field.Name, key: field.responseName}
		if result.name == "items" {
			result.slots = slots[group]
			group++
		}
		envelope.fields = append(envelope.fields, result)
	}
	frozen, err := c.freezeRequest(request)
	if err != nil {
		return ReadRoot{}, err
	}
	return ReadRoot{ResponseName: root.responseName, Model: selection.Model, Operation: readir.FindMany, Request: request, Frozen: frozen, Page: envelope}, nil
}

func makeGeneratedKeyset(name, schemaRevision string, page graphqlbind.GeneratedPage) (pagecontract.KeysetRequest, error) {
	type orderKey struct {
		Field     policyir.FieldID
		Direction readir.SortDirection
	}
	var ordering []orderKey
	for _, term := range page.Request.OrderBy() {
		ordering = append(ordering, orderKey{term.FieldID(), term.Direction()})
	}
	order, err := json.Marshal(ordering)
	if err != nil {
		return pagecontract.KeysetRequest{}, err
	}
	var filter []byte
	if where, ok := page.Request.Where(); ok {
		filter, err = policyir.CanonicalCondition(where)
		if err != nil {
			return pagecontract.KeysetRequest{}, err
		}
	}
	canonical, err := json.Marshal(struct {
		Where []byte
		First int
	}{filter, page.First})
	revision := fmt.Sprintf("scalar-v1:%s:%x", schemaRevision, sha256.Sum256(order))
	return pagecontract.KeysetRequest{Operation: name, Revision: revision, Arguments: canonical}, err
}

// EncodeGeneratedPage materializes the selected envelope around the authorized
// rows and uses the last visible row's full order tuple for continuation.
func (c *Compiler) EncodeGeneratedPage(ctx context.Context, root ReadRoot, rows []golem.RuntimeModelRow, resolve ComputedResolver) (any, []ComputedFieldFailure, error) {
	page := root.Page
	model, contract, available := c.model(root.Model)
	if page == nil || !available {
		return nil, nil, compileerr.Invariantf("generated list page metadata is unavailable")
	}
	capped := len(rows) > page.first
	rows = rows[:min(len(rows), page.first)]
	result := make(map[string]any, len(page.fields))
	var failures []ComputedFieldFailure
	var next any
	if capped {
		token, err := c.generatedPageToken(model, root, rows[len(rows)-1])
		if err != nil {
			return nil, nil, err
		}
		next = token
	}
	for _, field := range page.fields {
		switch field.name {
		case "items":
			paths := make([][]any, len(rows))
			for index := range rows {
				paths[index] = []any{root.ResponseName, field.key, index}
			}
			items, omitted, err := c.encodeComputedRowsPartial(ctx, root.Model, rows, field.slots, resolve, paths)
			if err != nil {
				return nil, nil, err
			}
			result[field.key] = items
			failures = append(failures, omitted...)
		case "next":
			result[field.key] = next
		case "__typename":
			result[field.key] = contract.GraphQLName + "ListPage"
		default:
			return nil, nil, compileerr.Invariantf("generated list page field %s is unavailable", field.name)
		}
	}
	return result, failures, nil
}

func (c *Compiler) generatedPageToken(model compilerir.ModelDeclIR, root ReadRoot, row golem.RuntimeModelRow) (string, error) {
	types := make(map[golem.FieldID]compilerir.LogicalTypeIR, len(model.Fields))
	for _, field := range model.Fields {
		if field.Scalar != nil {
			id, err := publicFieldID(field.ID)
			if err != nil {
				return "", err
			}
			types[id] = field.Scalar.Type
		}
	}
	var position []any
	for _, term := range root.Request.OrderBy() {
		id := golem.FieldID(term.FieldID())
		logical, ok := types[id]
		if !ok {
			return "", fmt.Errorf("generated page ordering field is not scalar")
		}
		value, err := c.encodeCell(golem.RuntimeTransportField(row, id), logical)
		if err != nil {
			return "", err
		}
		position = append(position, value)
	}
	encoded, err := json.Marshal(position)
	if err != nil {
		return "", err
	}
	return pagecontract.EncodeKeyset(root.Page.keyset, encoded)
}
