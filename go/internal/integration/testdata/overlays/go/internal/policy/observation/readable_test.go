package observation_test

import (
	"testing"

	"github.com/eleven-am/golem/go/golem"
	"github.com/eleven-am/golem/go/internal/integration/schematest"
	"github.com/eleven-am/golem/go/internal/policy/evaluate"
	"github.com/eleven-am/golem/go/internal/policy/ir"
	"github.com/eleven-am/golem/go/internal/policy/observation"
	"github.com/eleven-am/golem/go/internal/policy/schema"
)

func TestReadableReachFollowsPinnedKeyThroughToOneAndToMany(t *testing.T) {
	fixture := schematest.NewGraph(t)
	registry := fixture.Registry
	path := []schema.RelationEndpoint{
		readableHop(t, registry, fixture.Comment, fixture.CommentPost, fixture.Commenting),
		readableHop(t, registry, fixture.Post, fixture.PostAuthor, fixture.Authorship),
		readableHop(t, registry, fixture.User, fixture.UserPosts, fixture.Authorship),
	}
	pinned := readableKey(t, fixture.Post, fixture.AuthorID, 1)
	scope, err := ir.NewRelation(ir.ModelID(fixture.Comment), ir.FieldID(fixture.CommentPost),
		ir.RelationID(fixture.Commenting), ir.ModelID(fixture.Post), ir.RelationToOne, ir.OperatorRelationIs, &pinned, nil)
	if err != nil {
		t.Fatal(err)
	}
	paths := [][]schema.RelationEndpoint{path}
	assertReadableReach(t, registry, paths, scope, true, readableValue(t, fixture.AuthorID, 1))
	assertReadableReach(t, registry, paths, scope, false, readableValue(t, fixture.AuthorID, 2))
	for _, wide := range []ir.Condition{
		readableLogical(t, ir.LogicalOr, scope, readableKey(t, fixture.Comment, fixture.CommentID, 3)),
		readableLogical(t, ir.LogicalNot, scope),
	} {
		reach, err := observation.ReadableReach(registry, ir.ProviderSQLite, paths, []ir.Condition{wide})
		if err != nil || reach != nil {
			t.Fatalf("cannot exclude a row under an unconstrained branch: %v, %v", reach, err)
		}
	}
}

func TestReadableReachKeepsBothCorrelationKeys(t *testing.T) {
	fixture := schematest.NewCompositeRelation(t)
	path := []schema.RelationEndpoint{readableHop(t, fixture.Registry, fixture.Tenant, fixture.TenantItems, fixture.Ownership)}
	scope := readableLogical(t, ir.LogicalAnd,
		readableKey(t, fixture.Tenant, fixture.TenantRegion, 1), readableKey(t, fixture.Tenant, fixture.TenantID, 2))
	for _, test := range []struct {
		region, id byte
		reachable  bool
	}{{1, 2, true}, {3, 2, false}, {1, 3, false}} {
		assertReadableReach(t, fixture.Registry, [][]schema.RelationEndpoint{path}, scope, test.reachable,
			readableValue(t, fixture.OwnerRegion, test.region), readableValue(t, fixture.OwnerID, test.id))
	}
}

func TestReadableReachKeepsEachPathToTheSameModel(t *testing.T) {
	fixture := schematest.NewGraph(t)
	registry := fixture.Registry
	direct := readableHop(t, registry, fixture.Comment, fixture.CommentPost, fixture.Commenting)
	paths := [][]schema.RelationEndpoint{
		{direct},
		{direct, readableHop(t, registry, fixture.Post, fixture.PostAuthor, fixture.Authorship),
			readableHop(t, registry, fixture.User, fixture.UserPosts, fixture.Authorship)},
	}
	post := readableKey(t, fixture.Comment, fixture.CommentPostID, 1)
	author := readableKey(t, fixture.Post, fixture.AuthorID, 2)
	relatedAuthor, err := ir.NewRelation(ir.ModelID(fixture.Comment), ir.FieldID(fixture.CommentPost),
		ir.RelationID(fixture.Commenting), ir.ModelID(fixture.Post), ir.RelationToOne, ir.OperatorRelationIs, &author, nil)
	if err != nil {
		t.Fatal(err)
	}
	scope := readableLogical(t, ir.LogicalAnd, post, relatedAuthor)
	for _, test := range []struct {
		post, author byte
		reachable    bool
	}{{1, 3, true}, {3, 2, true}, {3, 3, false}} {
		assertReadableReach(t, registry, paths, scope, test.reachable,
			readableValue(t, fixture.PostID, test.post), readableValue(t, fixture.AuthorID, test.author))
	}
	reach, err := observation.ReadableReach(registry, ir.ProviderSQLite, paths, []ir.Condition{post})
	if err != nil || reach != nil {
		t.Fatalf("the second route no longer has a bound: %v, %v", reach, err)
	}
}

func TestReadableReachNullableForeignKeyCannotMatchPinnedParent(t *testing.T) {
	fixture := schematest.NewIndexedFullExactScopedNullableAuthor(t)
	path := []schema.RelationEndpoint{readableHop(t, fixture.Registry, fixture.User, fixture.UserPosts, fixture.Authorship)}
	scope := readableKey(t, fixture.User, fixture.UserID, 1)
	assertReadableReach(t, fixture.Registry, [][]schema.RelationEndpoint{path}, scope, false,
		evaluate.NullField(ir.FieldID(fixture.AuthorID)))
}

func readableHop(t *testing.T, registry *schema.Registry, model golem.ModelID, field golem.FieldID, relation golem.RelationID) schema.RelationEndpoint {
	t.Helper()
	hop, ok := registry.RelationEndpoint(model, field, relation)
	if !ok {
		t.Fatal("relation endpoint missing")
	}
	return hop
}

func readableKey(t *testing.T, model golem.ModelID, field golem.FieldID, key byte) ir.Condition {
	t.Helper()
	typ, err := ir.NewTypeRef(ir.ValueUUID, false, 0, 0, ir.EnumID{}, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	operand, err := ir.OneOperand(ir.UUIDValue([16]byte{key}))
	if err != nil {
		t.Fatal(err)
	}
	condition, err := ir.NewScalar(ir.ModelID(model), ir.FieldID(field), typ, ir.OperatorEqual, ir.ComparisonSensitive, operand, nil)
	if err != nil {
		t.Fatal(err)
	}
	return condition
}

func readableLogical(t *testing.T, operation ir.LogicalOperator, conditions ...ir.Condition) ir.Condition {
	t.Helper()
	condition, err := ir.NewLogical(conditions[0].ModelID(), operation, conditions)
	if err != nil {
		t.Fatal(err)
	}
	return condition
}

func readableValue(t *testing.T, field golem.FieldID, key byte) evaluate.Field {
	t.Helper()
	value, err := evaluate.ValueField(ir.FieldID(field), ir.UUIDValue([16]byte{key}))
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func assertReadableReach(t *testing.T, registry *schema.Registry, paths [][]schema.RelationEndpoint, scope ir.Condition, want bool, fields ...evaluate.Field) {
	t.Helper()
	providers, err := ir.NewProviderSet(ir.ProviderSQLite, ir.ProviderPostgreSQL)
	if err != nil {
		t.Fatal(err)
	}
	for _, provider := range []ir.Provider{ir.ProviderSQLite, ir.ProviderPostgreSQL} {
		reach, err := observation.ReadableReach(registry, provider, paths, []ir.Condition{scope})
		if err != nil || reach == nil {
			t.Fatalf("expected a bounded route: %v, %v", reach, err)
		}
		record, err := evaluate.NewRecord(reach.ModelID(), fields...)
		if err != nil {
			t.Fatal(err)
		}
		matches, err := evaluate.Condition(*reach, record, providers)
		if err != nil || matches != want {
			t.Fatalf("reachable = %t, %v, want %t", matches, err, want)
		}
	}
}
