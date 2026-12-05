package schematest

import (
	"context"
	"testing"

	"github.com/eleven-am/golem/go/golem"
	compilerir "github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/physical"
	"github.com/eleven-am/golem/go/internal/policy/schema"
	postgresprovider "github.com/eleven-am/golem/go/internal/provider/postgresql"
	sqliteprovider "github.com/eleven-am/golem/go/internal/provider/sqlite"
)

type NullableUniqueFixture struct {
	Bundle                                golem.SchemaBundle
	Registry                              *schema.Registry
	SQLite                                physical.PhysicalSchema
	PostgreSQL                            physical.PhysicalSchema
	User, Category                        golem.ModelID
	UserID, Email                         golem.FieldID
	CategoryID, OwnerID, Name, BuiltinKey golem.FieldID
	UserPrimary, CategoryPrimary          golem.KeyID
}

func NewNullableUnique(t testing.TB) NullableUniqueFixture {
	t.Helper()
	user, category := compilerir.ModelID(id(201)), compilerir.ModelID(id(202))
	userID, email := compilerir.FieldID(id(203)), compilerir.FieldID(id(204))
	categoryID, ownerID := compilerir.FieldID(id(205)), compilerir.FieldID(id(206))
	name, builtin := compilerir.FieldID(id(207)), compilerir.FieldID(id(208))
	userPrimary, categoryPrimary := compilerir.KeyID(id(209)), compilerir.KeyID(id(210))
	model := compilerir.ModelIR{
		FormatVersion: compilerir.ModelFormatVersion,
		Schema:        compilerir.SchemaIdentityIR{ID: compilerir.SchemaID(id(211)), StableName: "nullable_unique"},
		Providers:     []compilerir.Provider{compilerir.SQLite, compilerir.PostgreSQL},
		Models: []compilerir.ModelDeclIR{
			{ID: user, LogicalName: "User", Table: compilerir.TableBindingIR{PhysicalName: "users"},
				Fields:     []compilerir.FieldIR{scalar(userID, "ID", "id", compilerir.TypeUUID, false), scalar(email, "Email", "email", compilerir.TypeString, true)},
				PrimaryKey: &compilerir.KeyIR{ID: userPrimary, Kind: compilerir.KeyPrimary, PhysicalName: "pk_users", Fields: []compilerir.FieldID{userID}},
				Uniques:    []compilerir.KeyIR{{ID: compilerir.KeyID(id(212)), Kind: compilerir.KeyUnique, PhysicalName: "uq_users_email", Fields: []compilerir.FieldID{email}}}},
			{ID: category, LogicalName: "Category", Table: compilerir.TableBindingIR{PhysicalName: "categories"},
				Fields:     []compilerir.FieldIR{scalar(categoryID, "ID", "id", compilerir.TypeUUID, false), scalar(ownerID, "UserID", "user_id", compilerir.TypeUUID, false), scalar(name, "Name", "name", compilerir.TypeString, false), scalar(builtin, "BuiltinKey", "builtin_key", compilerir.TypeString, true)},
				PrimaryKey: &compilerir.KeyIR{ID: categoryPrimary, Kind: compilerir.KeyPrimary, PhysicalName: "pk_categories", Fields: []compilerir.FieldID{categoryID}},
				Uniques: []compilerir.KeyIR{
					{ID: compilerir.KeyID(id(213)), Kind: compilerir.KeyUnique, PhysicalName: "uq_user_name", Fields: []compilerir.FieldID{ownerID, name}},
					{ID: compilerir.KeyID(id(214)), Kind: compilerir.KeyUnique, PhysicalName: "uq_user_builtin", Fields: []compilerir.FieldID{ownerID, builtin}},
				}},
		},
	}
	contract := compilerir.ContractIR{FormatVersion: compilerir.ContractFormatVersion, Models: []compilerir.ModelContractIR{
		{ModelID: user, Fields: []compilerir.FieldContractIR{{FieldID: userID}, {FieldID: email}}},
		{ModelID: category, Fields: []compilerir.FieldContractIR{{FieldID: categoryID}, {FieldID: ownerID}, {FieldID: name}, {FieldID: builtin, Modes: []compilerir.FieldMode{compilerir.ModeImmutable}}}},
	}}
	modelDocument := document(t, uint32(compilerir.ModelFormatVersion), func() ([]byte, compilerir.Fingerprint, error) {
		payload, err := compilerir.CanonicalModel(model)
		if err != nil {
			return nil, "", err
		}
		fingerprint, err := compilerir.ModelFingerprint(model)
		return payload, fingerprint, err
	})
	contractDocument := document(t, uint32(compilerir.ContractFormatVersion), func() ([]byte, compilerir.Fingerprint, error) {
		payload, err := compilerir.CanonicalContract(contract)
		if err != nil {
			return nil, "", err
		}
		fingerprint, err := compilerir.ContractFingerprint(contract)
		return payload, fingerprint, err
	})
	sqliteSchema, err := sqliteprovider.New().Lower(context.Background(), model, physical.LowerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	postgresSchema, err := postgresprovider.New().Lower(context.Background(), model, physical.LowerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	bundle := golem.GeneratedSchemaBundle(golem.SchemaDigest{3}, "schematest", "nullable-unique", modelDocument, contractDocument,
		providerDocument(t, golem.SQLite, sqliteSchema), providerDocument(t, golem.PostgreSQL, postgresSchema))
	registry, err := schema.New(bundle)
	if err != nil {
		t.Fatal(err)
	}
	return NullableUniqueFixture{
		Bundle: bundle, Registry: registry, SQLite: sqliteSchema, PostgreSQL: postgresSchema,
		User: golem.ModelID(mustFixed(t, string(user))), Category: golem.ModelID(mustFixed(t, string(category))),
		UserID: golem.FieldID(mustFixed(t, string(userID))), Email: golem.FieldID(mustFixed(t, string(email))),
		CategoryID: golem.FieldID(mustFixed(t, string(categoryID))), OwnerID: golem.FieldID(mustFixed(t, string(ownerID))),
		Name: golem.FieldID(mustFixed(t, string(name))), BuiltinKey: golem.FieldID(mustFixed(t, string(builtin))),
		UserPrimary: golem.KeyID(mustFixed(t, string(userPrimary))), CategoryPrimary: golem.KeyID(mustFixed(t, string(categoryPrimary))),
	}
}
