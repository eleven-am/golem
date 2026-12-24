package schematest

import (
	"testing"

	"github.com/eleven-am/golem/go/internal/integration/testproviders"

	"github.com/eleven-am/golem/go/golem"
	compilerir "github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/physical"
	"github.com/eleven-am/golem/go/internal/policy/schema"
)

type CompositeRelationFixture struct {
	Bundle                                              golem.SchemaBundle
	Registry                                            *schema.Registry
	SQLite, PostgreSQL                                  physical.PhysicalSchema
	Tenant                                              golem.ModelID
	Item                                                golem.ModelID
	TenantRegion, TenantID, TenantItems                 golem.FieldID
	ItemRegion, ItemID, OwnerRegion, OwnerID, ItemOwner golem.FieldID
	Ownership                                           golem.RelationID
	TenantKey, ItemKey                                  golem.KeyID
}

func NewCompositeRelation(t testing.TB) CompositeRelationFixture {
	return newCompositeRelation(t, "public", false, false, false)
}

func NewCompositeRelationReversedItemKey(t testing.TB, postgresNamespace physical.PhysicalName) CompositeRelationFixture {
	return newCompositeRelation(t, postgresNamespace, true, false, false)
}

func NewCompositeRelationPostgreSQLNamespace(t testing.TB, namespace physical.PhysicalName) CompositeRelationFixture {
	return newCompositeRelation(t, namespace, false, false, false)
}

// NewCompositeRelationCascadeIndexed is the composite relation with an
// ON DELETE CASCADE foreign key, a composite index on its child columns, and a
// single-column child primary key distinct from that index.
func NewCompositeRelationCascadeIndexed(t testing.TB) CompositeRelationFixture {
	return newCompositeRelation(t, "public", false, true, false)
}

// NewCompositeRelationTextKeyed is the cascade-indexed composite relation whose
// parent key and child foreign key columns are text instead of UUID.
func NewCompositeRelationTextKeyed(t testing.TB) CompositeRelationFixture {
	return newCompositeRelation(t, "public", false, true, true)
}

func newCompositeRelation(t testing.TB, postgresNamespace physical.PhysicalName, reversedItemKey, cascadeIndexed, textKeys bool) CompositeRelationFixture {
	t.Helper()
	tenant, item := compilerir.ModelID(id(161)), compilerir.ModelID(id(162))
	tenantRegion, tenantID, tenantItems := compilerir.FieldID(id(171)), compilerir.FieldID(id(172)), compilerir.FieldID(id(173))
	itemRegion, itemID, ownerRegion, ownerID, itemOwner := compilerir.FieldID(id(181)), compilerir.FieldID(id(182)), compilerir.FieldID(id(183)), compilerir.FieldID(id(184)), compilerir.FieldID(id(185))
	ownership := compilerir.RelationID(id(191))
	tenantKey, itemKey := compilerir.KeyID(id(201)), compilerir.KeyID(id(202))
	itemKeyFields := []compilerir.FieldID{itemRegion, itemID}
	if reversedItemKey {
		itemKeyFields = []compilerir.FieldID{itemID, itemRegion}
	}
	if cascadeIndexed {
		itemKeyFields = []compilerir.FieldID{itemID}
	}
	keyType := compilerir.TypeUUID
	if textKeys {
		keyType = compilerir.TypeString
	}
	model := compilerir.ModelIR{FormatVersion: compilerir.ModelFormatVersion, Providers: []compilerir.Provider{compilerir.SQLite, compilerir.PostgreSQL}, Models: []compilerir.ModelDeclIR{
		{ID: tenant, LogicalName: "Tenant", Table: compilerir.TableBindingIR{PhysicalName: "tenants"}, Fields: []compilerir.FieldIR{
			scalar(tenantRegion, "Region", "region", keyType, false), scalar(tenantID, "ID", "id", keyType, false),
			relation(tenantItems, "Items", ownership, compilerir.RelationInverse, compilerir.RelationHasMany),
		}, PrimaryKey: &compilerir.KeyIR{ID: tenantKey, Kind: compilerir.KeyPrimary, PhysicalName: "pk_tenants", Fields: []compilerir.FieldID{tenantRegion, tenantID}}},
		{ID: item, LogicalName: "Item", Table: compilerir.TableBindingIR{PhysicalName: "items"}, Fields: []compilerir.FieldIR{
			scalar(itemRegion, "Region", "region", compilerir.TypeUUID, false), scalar(itemID, "ID", "id", compilerir.TypeUUID, false),
			scalar(ownerRegion, "OwnerRegion", "owner_region", keyType, false), scalar(ownerID, "OwnerID", "owner_id", keyType, false),
			relation(itemOwner, "Owner", ownership, compilerir.RelationSource, compilerir.RelationBelongsTo),
		}, PrimaryKey: &compilerir.KeyIR{ID: itemKey, Kind: compilerir.KeyPrimary, PhysicalName: "pk_items", Fields: itemKeyFields}},
	}, Relations: []compilerir.RelationIR{{
		ID: ownership, SourceModel: item, TargetModel: tenant, SourceField: itemOwner, InverseField: &tenantItems, Cardinality: compilerir.RelationMany,
		LocalFields: []compilerir.FieldID{ownerRegion, ownerID}, RemoteFields: []compilerir.FieldID{tenantRegion, tenantID},
	}}}
	if cascadeIndexed {
		model.Relations[0].ForeignKey = &compilerir.ForeignKeyIR{ID: compilerir.ForeignKeyID(id(211)), PhysicalName: "fk_items_owner", OnUpdate: compilerir.ActionRestrict, OnDelete: compilerir.ActionCascade, Match: compilerir.MatchSimple, Deferrable: compilerir.NotDeferrable}
		regionKey, idKey := ownerRegion, ownerID
		model.Models[1].Indexes = []compilerir.IndexIR{{ID: compilerir.IndexID(id(210)), ModelID: item, PhysicalName: "idx_items_owner", Method: compilerir.IndexBTree, Keys: []compilerir.IndexKeyIR{
			{Column: &regionKey, Direction: compilerir.SortAsc, Nulls: compilerir.NullsDefault}, {Column: &idKey, Direction: compilerir.SortAsc, Nulls: compilerir.NullsDefault},
		}}}
	}
	contract := compilerir.ContractIR{FormatVersion: compilerir.ContractFormatVersion, Models: []compilerir.ModelContractIR{
		{ModelID: tenant, Fields: fieldContracts(tenantRegion, tenantID, tenantItems)},
		{ModelID: item, Fields: fieldContracts(itemRegion, itemID, ownerRegion, ownerID, itemOwner)},
	}}
	modelDocument := document(t, uint32(compilerir.ModelFormatVersion), func() ([]byte, compilerir.Fingerprint, error) {
		payload, err := compilerir.CanonicalModel(model)
		if err != nil {
			return nil, "", err
		}
		fingerprint, err := compilerir.ModelFingerprint(model)
		return payload, fingerprint, err
	})
	restoreNestedWrites(model, &contract)
	contractDocument := document(t, uint32(compilerir.ContractFormatVersion), func() ([]byte, compilerir.Fingerprint, error) {
		payload, err := compilerir.CanonicalContract(contract)
		if err != nil {
			return nil, "", err
		}
		fingerprint, err := compilerir.ContractFingerprint(contract)
		return payload, fingerprint, err
	})
	sqliteSchema := compositeRelationPhysical(compilerir.SQLite, tenant, item, tenantRegion, tenantID, itemRegion, itemID, ownerRegion, ownerID, tenantKey, itemKey, itemKeyFields)
	postgresSchema := compositeRelationPhysical(compilerir.PostgreSQL, tenant, item, tenantRegion, tenantID, itemRegion, itemID, ownerRegion, ownerID, tenantKey, itemKey, itemKeyFields)
	postgresSchema.Namespace.Name = postgresNamespace
	if textKeys {
		textual := map[compilerir.FieldID]bool{tenantRegion: true, tenantID: true, ownerRegion: true, ownerID: true}
		for _, lowered := range []*physical.PhysicalSchema{&sqliteSchema, &postgresSchema} {
			for _, table := range lowered.Tables {
				for index := range table.Columns {
					if textual[table.Columns[index].ID] {
						storage, err := physical.ExpectedStorage(lowered.Provider.Provider, compilerir.LogicalTypeIR{Kind: compilerir.TypeString})
						if err != nil {
							t.Fatal(err)
						}
						table.Columns[index].Storage = storage
					}
				}
			}
		}
	}
	if cascadeIndexed {
		for _, lowered := range []*physical.PhysicalSchema{&sqliteSchema, &postgresSchema} {
			lowered.Tables[1].ForeignKeys = []physical.PhysicalForeignKey{{ID: compilerir.ForeignKeyID(id(211)), Name: "fk_items_owner", Columns: []compilerir.FieldID{ownerRegion, ownerID}, ReferencedTable: tenant, ReferencedColumns: []compilerir.FieldID{tenantRegion, tenantID}, OnUpdate: compilerir.ActionRestrict, OnDelete: compilerir.ActionCascade, Deferrable: compilerir.NotDeferrable}}
			regionKey, idKey := ownerRegion, ownerID
			lowered.Tables[1].Indexes = []physical.PhysicalIndex{{ID: compilerir.IndexID(id(210)), Name: "idx_items_owner", Method: physical.IndexBTree, Keys: []physical.IndexKey{
				{Column: &regionKey, Direction: compilerir.SortAsc, Nulls: compilerir.NullsDefault}, {Column: &idKey, Direction: compilerir.SortAsc, Nulls: compilerir.NullsDefault},
			}, CreationMode: physical.IndexTransactional}}
		}
	}
	bundle := golem.GeneratedSchemaBundle(golem.SchemaDigest{3}, "schematest", "p4-composite-relation", modelDocument, contractDocument,
		providerDocument(t, golem.SQLite, sqliteSchema), providerDocument(t, golem.PostgreSQL, postgresSchema))
	registry, err := schema.New(bundle)
	if err != nil {
		t.Fatalf("bootstrap composite relation schema: %v", err)
	}
	return CompositeRelationFixture{
		Bundle: bundle, Registry: registry, SQLite: sqliteSchema, PostgreSQL: postgresSchema,
		Tenant: golem.ModelID(mustFixed(t, string(tenant))), Item: golem.ModelID(mustFixed(t, string(item))),
		TenantRegion: golem.FieldID(mustFixed(t, string(tenantRegion))), TenantID: golem.FieldID(mustFixed(t, string(tenantID))), TenantItems: golem.FieldID(mustFixed(t, string(tenantItems))),
		ItemRegion: golem.FieldID(mustFixed(t, string(itemRegion))), ItemID: golem.FieldID(mustFixed(t, string(itemID))),
		OwnerRegion: golem.FieldID(mustFixed(t, string(ownerRegion))), OwnerID: golem.FieldID(mustFixed(t, string(ownerID))), ItemOwner: golem.FieldID(mustFixed(t, string(itemOwner))),
		Ownership: golem.RelationID(mustFixed(t, string(ownership))), TenantKey: golem.KeyID(mustFixed(t, string(tenantKey))), ItemKey: golem.KeyID(mustFixed(t, string(itemKey))),
	}
}

func compositeRelationPhysical(provider compilerir.Provider, tenant, item compilerir.ModelID, tenantRegion, tenantID, itemRegion, itemID, ownerRegion, ownerID compilerir.FieldID, tenantKey, itemKey compilerir.KeyID, itemKeyFields []compilerir.FieldID) physical.PhysicalSchema {
	manifest, namespace, uuid := testproviders.PostgreSQL().Manifest(), physical.PhysicalName("public"), physical.StoragePostgreSQLUUID
	if provider == compilerir.SQLite {
		manifest, namespace, uuid = testproviders.SQLite().Manifest(), "main", physical.StorageSQLiteText
	}
	column := func(field compilerir.FieldID, name string, ordinal uint32) physical.PhysicalColumn {
		return physical.PhysicalColumn{ID: field, Name: physical.PhysicalName(name), Ordinal: ordinal, Storage: physical.StorageType{Kind: uuid}, Default: physical.PhysicalDefault{Kind: physical.DefaultNone}}
	}
	return physical.PhysicalSchema{Version: physical.SchemaFormatVersion, CanonicalVersion: physical.CanonicalFormatVersion, Provider: manifest, Namespace: physical.Namespace{Name: namespace}, Tables: []physical.PhysicalTable{
		{ID: tenant, Name: "tenants", Columns: []physical.PhysicalColumn{column(tenantRegion, "region", 0), column(tenantID, "id", 1)}, PrimaryKey: &physical.PhysicalKey{ID: tenantKey, Name: "pk_tenants", Columns: []compilerir.FieldID{tenantRegion, tenantID}}},
		{ID: item, Name: "items", Columns: []physical.PhysicalColumn{column(itemRegion, "region", 0), column(itemID, "id", 1), column(ownerRegion, "owner_region", 2), column(ownerID, "owner_id", 3)}, PrimaryKey: &physical.PhysicalKey{ID: itemKey, Name: "pk_items", Columns: itemKeyFields}},
	}}
}
