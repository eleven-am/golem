package runtime

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/eleven-am/golem/go/golem"
	compilerir "github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/policy/schematest"
	postgresprovider "github.com/eleven-am/golem/go/internal/provider/postgresql"
	sqliteprovider "github.com/eleven-am/golem/go/internal/provider/sqlite"
	"github.com/eleven-am/golem/go/internal/testenv"
	"github.com/jmoiron/sqlx"
)

type nullableUniqueActor struct{}
type nullableUniqueUser struct{}
type nullableUniqueCategory struct{}

type nullableUniqueRuntimeFixture struct {
	app        *App[string, nullableUniqueActor]
	schema     schematest.NullableUniqueFixture
	users      golem.ModelDescriptor[nullableUniqueUser]
	categories golem.ModelDescriptor[nullableUniqueCategory]
}

func TestNullableUniqueScalarUpdatesAcrossProviders(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) {
		fixture := schematest.NewNullableUnique(t)
		provider := sqliteprovider.New()
		database, _, err := provider.Open(context.Background(), "file:"+filepath.Join(t.TempDir(), "nullable-unique.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = database.Close() })
		if err := provider.ApplyInitial(context.Background(), database, fixture.SQLite); err != nil {
			t.Fatal(err)
		}
		assertNullableUniqueUpdates(t, openNullableUniqueRuntime(t, fixture, database, golem.SQLite))
	})
	for _, profile := range postgresAcceptanceProfiles() {
		t.Run("postgresql-"+profile.name, func(t *testing.T) {
			dsn := testenv.DisposablePostgreSQL(t, profile.env)
			fixture := schematest.NewNullableUnique(t)
			provider := postgresprovider.New()
			database, _, err := provider.Open(context.Background(), dsn)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = database.Close() })
			if err := provider.ApplyInitial(context.Background(), database, fixture.PostgreSQL); err != nil {
				t.Fatal(err)
			}
			assertNullableUniqueUpdates(t, openNullableUniqueRuntime(t, fixture, database, golem.PostgreSQL))
		})
	}
}

func openNullableUniqueRuntime(t *testing.T, fixture schematest.NullableUniqueFixture, database *sqlx.DB, provider golem.Provider) nullableUniqueRuntimeFixture {
	t.Helper()
	users := nullableUniqueDescriptor[nullableUniqueUser](t, fixture, fixture.User)
	categories := nullableUniqueDescriptor[nullableUniqueCategory](t, fixture, fixture.Category)
	descriptors, err := golem.GeneratedApplicationDescriptors(fixture.Bundle.GenerationDigest(), golem.GeneratedStampedPackageDescriptors(fixture.Bundle.GenerationDigest(), users.Metadata(), categories.Metadata()))
	if err != nil {
		t.Fatal(err)
	}
	userPolicy := golem.GeneratedPolicyBinding[nullableUniqueActor, nullableUniqueUser](fixture.User, func(nullableUniqueActor) (golem.FrozenPolicy, error) {
		rules := golem.NewRules[nullableUniqueUser]()
		rules.CanRead(golem.All[nullableUniqueUser]())
		rules.CanUpdate(golem.All[nullableUniqueUser]())
		return rules.Freeze(fixture.User)
	})
	categoryPolicy := golem.GeneratedPolicyBinding[nullableUniqueActor, nullableUniqueCategory](fixture.Category, func(nullableUniqueActor) (golem.FrozenPolicy, error) {
		rules := golem.NewRules[nullableUniqueCategory]()
		rules.CanRead(golem.All[nullableUniqueCategory]())
		rules.CanUpdate(golem.All[nullableUniqueCategory]())
		return rules.Freeze(fixture.Category)
	})
	bindings, err := golem.GeneratedApplicationBindings(fixture.Bundle.GenerationDigest(), golem.GeneratedStampedPackageBindings(fixture.Bundle.GenerationDigest(), []golem.PolicyBinding[nullableUniqueActor]{userPolicy, categoryPolicy}, nil))
	if err != nil {
		t.Fatal(err)
	}
	application, err := Open(context.Background(), Config[string, nullableUniqueActor]{
		Database: p8RuntimeTestDatabase(database, provider), Bundle: fixture.Bundle, Descriptors: descriptors, Bindings: bindings,
		ResolvePrincipal: func(context.Context, string) (nullableUniqueActor, error) { return nullableUniqueActor{}, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	return nullableUniqueRuntimeFixture{app: application, schema: fixture, users: users, categories: categories}
}

func nullableUniqueDescriptor[M any](t *testing.T, fixture schematest.NullableUniqueFixture, id golem.ModelID) golem.ModelDescriptor[M] {
	t.Helper()
	model, ok := fixture.Registry.Model(id)
	if !ok {
		t.Fatal("nullable unique model is absent")
	}
	var identities []golem.IdentityMetadata
	for _, identity := range model.Identities() {
		kind := golem.UniqueIdentity
		if identity.Kind() == compilerir.KeyPrimary {
			kind = golem.PrimaryIdentity
		}
		identities = append(identities, golem.GeneratedIdentityMetadata(id, identity.KeyID(), kind, identity.Fields()...))
	}
	return golem.GeneratedModelDescriptor[M](id, golem.GeneratedDescriptorShape(model.Fields(), nil, identities, nil))
}

func assertNullableUniqueUpdates(t *testing.T, fixture nullableUniqueRuntimeFixture) {
	t.Helper()
	ctx := context.Background()
	caller, err := fixture.app.ForPrincipal(ctx, "viewer")
	if err != nil {
		t.Fatal(err)
	}
	schema := fixture.schema
	userID := golem.GeneratedEqualField[nullableUniqueUser, golem.UUID](schema.UserID)
	email := golem.GeneratedNullableTextField[nullableUniqueUser, string](schema.Email)
	categoryID := golem.GeneratedEqualField[nullableUniqueCategory, golem.UUID](schema.CategoryID)
	owner := golem.GeneratedEqualField[nullableUniqueCategory, golem.UUID](schema.OwnerID)
	name := golem.GeneratedTextField[nullableUniqueCategory, string](schema.Name)
	builtin := golem.GeneratedNullableTextField[nullableUniqueCategory, string](schema.BuiltinKey)
	for _, number := range []byte{1, 2, 4} {
		input := golem.GeneratedCreateInput[nullableUniqueUser](schema.User, golem.GeneratedCreateFieldValue(schema.User, userID, golem.UUID{15: number}), golem.GeneratedCreateNullFieldValue(schema.User, email))
		if _, err := SystemCreate(ctx, fixture.app.System(), fixture.users, input); err != nil {
			t.Fatal(err)
		}
	}
	user := golem.GeneratedUniqueSelectorValue[nullableUniqueUser](schema.User, schema.UserPrimary, golem.GeneratedSelectorComponent(schema.UserID, golem.UUID{15: 1}))
	otherUser := golem.GeneratedUniqueSelectorValue[nullableUniqueUser](schema.User, schema.UserPrimary, golem.GeneratedSelectorComponent(schema.UserID, golem.UUID{15: 2}))
	transactionUser := golem.GeneratedUniqueSelectorValue[nullableUniqueUser](schema.User, schema.UserPrimary, golem.GeneratedSelectorComponent(schema.UserID, golem.UUID{15: 4}))
	taken := golem.GeneratedCreateInput[nullableUniqueUser](schema.User,
		golem.GeneratedCreateFieldValue(schema.User, userID, golem.UUID{15: 3}),
		golem.GeneratedCreateFieldValue(schema.User, email, "taken@example.test"))
	if _, err := SystemCreate(ctx, fixture.app.System(), fixture.users, taken); err != nil {
		t.Fatal(err)
	}
	t.Run("nullable unique transitions", func(t *testing.T) {
		input := golem.GeneratedUpdateInput[nullableUniqueUser](schema.User, golem.GeneratedSetFieldValue(schema.User, email, "first@example.test"))
		if _, err := CallerUpdate(ctx, caller, fixture.users, user, input); err != nil {
			t.Fatalf("NULL to value: %v; cause: %v", err, errors.Unwrap(err))
		}
		row, err := CallerFindUnique(ctx, caller, fixture.users, user, golem.Select[nullableUniqueUser](email))
		if err != nil {
			t.Fatal(err)
		}
		if value, present := golem.Value(row, email).Get(); !present || value != "first@example.test" {
			t.Fatalf("persisted email=%q present=%v", value, present)
		}
		input = golem.GeneratedUpdateInput[nullableUniqueUser](schema.User, golem.GeneratedNullFieldValue(schema.User, email))
		if _, err := SystemUpdate(ctx, fixture.app.System(), fixture.users, user, input); err != nil {
			t.Fatalf("value to NULL: %v; cause: %v", err, errors.Unwrap(err))
		}
		row, err = CallerFindUnique(ctx, caller, fixture.users, user, golem.Select[nullableUniqueUser](email))
		if err != nil {
			t.Fatal(err)
		}
		if _, present := golem.Value(row, email).Get(); present {
			t.Fatal("email did not return to NULL")
		}
	})
	t.Run("non-NULL unique collision rolls back", func(t *testing.T) {
		input := golem.GeneratedUpdateInput[nullableUniqueUser](schema.User, golem.GeneratedSetFieldValue(schema.User, email, "taken@example.test"))
		_, err := CallerUpdate(ctx, caller, fixture.users, otherUser, input)
		assertNullableUniqueConflict(t, err)
		row, err := CallerFindUnique(ctx, caller, fixture.users, otherUser, golem.Select[nullableUniqueUser](email))
		if err != nil {
			t.Fatal(err)
		}
		if _, present := golem.Value(row, email).Get(); present {
			t.Fatal("conflicting update changed NULL email")
		}
	})
	for index, title := range []string{"original", "occupied"} {
		input := golem.GeneratedCreateInput[nullableUniqueCategory](schema.Category,
			golem.GeneratedCreateFieldValue(schema.Category, categoryID, golem.UUID{15: byte(index + 10)}),
			golem.GeneratedCreateFieldValue(schema.Category, owner, golem.UUID{15: 1}),
			golem.GeneratedCreateFieldValue(schema.Category, name, title), golem.GeneratedCreateNullFieldValue(schema.Category, builtin))
		if _, err := SystemCreate(ctx, fixture.app.System(), fixture.categories, input); err != nil {
			t.Fatal(err)
		}
	}
	category := golem.GeneratedUniqueSelectorValue[nullableUniqueCategory](schema.Category, schema.CategoryPrimary, golem.GeneratedSelectorComponent(schema.CategoryID, golem.UUID{15: 10}))
	t.Run("rename with another NULL composite unique", func(t *testing.T) {
		input := golem.GeneratedUpdateInput[nullableUniqueCategory](schema.Category, golem.GeneratedSetFieldValue(schema.Category, name, "renamed"))
		if _, err := CallerUpdate(ctx, caller, fixture.categories, category, input); err != nil {
			t.Fatalf("rename with NULL builtin key: %v; cause: %v", err, errors.Unwrap(err))
		}
		row, err := CallerFindUnique(ctx, caller, fixture.categories, category, golem.Select[nullableUniqueCategory](name, builtin))
		if err != nil {
			t.Fatal(err)
		}
		if value, present := golem.Value(row, name).Get(); !present || value != "renamed" {
			t.Fatalf("persisted name=%q present=%v", value, present)
		}
		if _, present := golem.Value(row, builtin).Get(); present {
			t.Fatal("rename changed the NULL builtin key")
		}
		input = golem.GeneratedUpdateInput[nullableUniqueCategory](schema.Category, golem.GeneratedSetFieldValue(schema.Category, name, "occupied"))
		_, err = CallerUpdate(ctx, caller, fixture.categories, category, input)
		assertNullableUniqueConflict(t, err)
		row, err = CallerFindUnique(ctx, caller, fixture.categories, category, golem.Select[nullableUniqueCategory](name))
		if err != nil {
			t.Fatal(err)
		}
		if value, present := golem.Value(row, name).Get(); !present || value != "renamed" {
			t.Fatalf("collision changed name=%q present=%v", value, present)
		}
	})
	t.Run("outer transaction rolls back nullable unique update", func(t *testing.T) {
		rollback := errors.New("rollback nullable unique update")
		err := SystemTransaction(ctx, fixture.app.System(), func(tx *SystemTx[string, nullableUniqueActor]) error {
			input := golem.GeneratedUpdateInput[nullableUniqueUser](schema.User, golem.GeneratedSetFieldValue(schema.User, email, "temporary@example.test"))
			if _, err := SystemTxUpdate(ctx, tx, fixture.users, transactionUser, input); err != nil {
				return err
			}
			return rollback
		})
		if !errors.Is(err, rollback) {
			t.Fatalf("transaction error=%v", err)
		}
		row, err := CallerFindUnique(ctx, caller, fixture.users, transactionUser, golem.Select[nullableUniqueUser](email))
		if err != nil {
			t.Fatal(err)
		}
		if _, present := golem.Value(row, email).Get(); present {
			t.Fatal("outer rollback retained an email update")
		}
	})
}

func assertNullableUniqueConflict(t *testing.T, err error) {
	t.Helper()
	var failure *golem.Error
	if !errors.As(err, &failure) || failure.Code != golem.CodeConflict {
		t.Fatalf("unique collision was not CONFLICT: %v", err)
	}
}
