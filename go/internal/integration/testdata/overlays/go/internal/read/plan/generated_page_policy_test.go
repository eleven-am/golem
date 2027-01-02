package plan

import (
	"errors"
	"testing"

	"github.com/eleven-am/golem/go/golem"
	"github.com/eleven-am/golem/go/internal/integration/schematest"
	policyir "github.com/eleven-am/golem/go/internal/policy/ir"
	readir "github.com/eleven-am/golem/go/internal/read/ir"
)

func TestGeneratedPageOrderRequiresUnconditionalFieldRead(t *testing.T) {
	fixture := schematest.New(t)
	id, err := golem.ParseUUID("00000000-0000-0000-0000-000000000001")
	if err != nil {
		t.Fatal(err)
	}
	other, err := golem.ParseUUID("00000000-0000-0000-0000-000000000002")
	if err != nil {
		t.Fatal(err)
	}
	userID := golem.GeneratedEqualField[planUser, golem.UUID](fixture.UserID)
	userName := golem.GeneratedTextField[planUser, string](fixture.UserName)
	rules := golem.NewRules[planUser]()
	rules.CanRead(userID.Ne(id))
	rules.CannotReadFields(userID.Eq(other), userName)
	model := policyir.ModelID(fixture.User)
	policies := policyMap{model: bindPlanPolicy(t, fixture, fixture.User, rules)}
	key, err := readir.NewOrder(policyir.FieldID(fixture.UserID), readir.Ascending)
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckGeneratedPageOrder(fixture.Registry, policies, model, []readir.Order{key}); err != nil {
		t.Fatalf("readable key rejected: %v", err)
	}
	name, err := readir.NewOrder(policyir.FieldID(fixture.UserName), readir.Ascending)
	if err != nil {
		t.Fatal(err)
	}
	err = CheckGeneratedPageOrder(fixture.Registry, policies, model, []readir.Order{name, key})
	var failure *Error
	if !errors.As(err, &failure) || failure.Code != CodeField || failure.Reason != golem.ReasonFieldNotReadable || failure.Field != policyir.FieldID(fixture.UserName) {
		t.Fatalf("conditionally readable order field = %v, want a field-policy refusal", err)
	}
}
