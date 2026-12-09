package plan

import (
	"errors"
	"testing"

	"github.com/eleven-am/golem/go/golem"
	"github.com/eleven-am/golem/go/internal/integration/schematest"
	policyir "github.com/eleven-am/golem/go/internal/policy/ir"
	readbind "github.com/eleven-am/golem/go/internal/read/bind"
)

func TestValueSeekDoesNotDischargeConditionalOrderDisclosure(t *testing.T) {
	fixture := schematest.New(t)
	descriptor := golem.GeneratedModelDescriptor[planUser](fixture.User, golem.GeneratedDescriptorShape(nil, nil, nil, nil))
	id := golem.GeneratedEqualField[planUser, golem.UUID](fixture.UserID)
	name := golem.GeneratedTextField[planUser, string](fixture.UserName)
	allowed := golem.UUID{15: 1}
	rules := golem.NewRules[planUser]()
	rules.CanRead(golem.All[planUser]())
	rules.CannotReadFields(golem.All[planUser](), name)
	rules.CanReadFields(id.Eq(allowed), name)
	policies := policyMap{policyir.ModelID(fixture.User): bindPlanPolicy(t, fixture, fixture.User, rules)}
	options := []golem.ReadOption[planUser]{golem.OrderBy(name.Asc()), golem.SeekAfter(golem.SeekValue(name, "boundary"), golem.SeekValue(id, allowed)), golem.Select[planUser](id)}
	frozen, err := golem.FreezeFindMany(descriptor, options...)
	if err != nil {
		t.Fatal(err)
	}
	request, err := readbind.Request(frozen, fixture.Registry, policyir.PortableProviders())
	if err != nil {
		t.Fatal(err)
	}
	_, err = Caller(request, fixture.Registry, policies, DefaultLimits())
	var failure *Error
	if !errors.As(err, &failure) || failure.Code != CodeField || failure.Field != policyir.FieldID(fixture.UserName) {
		t.Fatalf("boundary conferred field authority: %v", err)
	}
	options = append(options, golem.Where(id.Eq(allowed)))
	frozen, err = golem.FreezeFindMany(descriptor, options...)
	if err != nil {
		t.Fatal(err)
	}
	request, err = readbind.Request(frozen, fixture.Registry, policyir.PortableProviders())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Caller(request, fixture.Registry, policies, DefaultLimits()); err != nil {
		t.Fatalf("authorized order was rejected: %v", err)
	}
}

func TestValueSeekRetainsModelTakeLimit(t *testing.T) {
	fixture := schematest.NewWithMaxTake(t, 2, 0)
	descriptor := golem.GeneratedModelDescriptor[planUser](fixture.User, golem.GeneratedDescriptorShape(nil, nil, nil, nil))
	id := golem.GeneratedEqualField[planUser, golem.UUID](fixture.UserID)
	frozen, err := golem.FreezeFindMany(descriptor, golem.SeekAfter(golem.SeekValue(id, golem.UUID{15: 1})), golem.Take[planUser](3))
	if err != nil {
		t.Fatal(err)
	}
	request, err := readbind.Request(frozen, fixture.Registry, policyir.PortableProviders())
	if err != nil {
		t.Fatal(err)
	}
	_, err = System(request, fixture.Registry, DefaultLimits())
	var failure *Error
	if !errors.As(err, &failure) || failure.Code != CodeLimit {
		t.Fatalf("seek bypassed row limit: %v", err)
	}
}
