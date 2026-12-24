package batch

import (
	"context"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/integration/schematest"
	"github.com/eleven-am/golem/go/internal/integration/testproviders"
	mutationdecode "github.com/eleven-am/golem/go/internal/mutation/decode"
	policyir "github.com/eleven-am/golem/go/internal/policy/ir"
	"github.com/jmoiron/sqlx"
)

func dependentsUUIDText(number int) string {
	return fmt.Sprintf("00000000-0000-0000-0000-%012x", number)
}

func openCompositeCascadeSQLite(t *testing.T) (context.Context, *sqlx.DB, schematest.CompositeRelationFixture) {
	t.Helper()
	fixture := schematest.NewCompositeRelationCascadeIndexed(t)
	ctx := context.Background()
	database, err := testproviders.SQLite().Open(ctx, filepath.Join(t.TempDir(), "dependents.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := testproviders.SQLite().ApplyInitial(ctx, database, fixture.SQLite); err != nil {
		t.Fatal(err)
	}
	return ctx, database, fixture
}

func compositeTenantRows(t *testing.T, fixture schematest.CompositeRelationFixture, numbers ...uint32) []mutationdecode.Row {
	t.Helper()
	rows := make([]mutationdecode.Row, len(numbers))
	for index, number := range numbers {
		row, err := mutationdecode.NewRow(fixture.Registry, policyir.ModelID(fixture.Tenant), []mutationdecode.Cell{
			mutationdecode.Value(policyir.FieldID(fixture.TenantRegion), identityDepthUUID(number)),
			mutationdecode.Value(policyir.FieldID(fixture.TenantID), identityDepthUUID(number+10)),
		})
		if err != nil {
			t.Fatal(err)
		}
		rows[index] = row
	}
	return rows
}

func renderCompositeDependents(t *testing.T, fixture schematest.CompositeRelationFixture, parents []mutationdecode.Row, maxRows uint32) Statement {
	t.Helper()
	statements, err := RenderDependents(DependentsRequest{
		Registry: fixture.Registry, Provider: policyir.ProviderSQLite, Parent: policyir.ModelID(fixture.Tenant),
		Parents: parents, Effect: fixture.Registry.DeleteEffects(fixture.Tenant)[0], MaxRows: maxRows, MaxParameters: 999,
	})
	if err != nil || len(statements) != 1 {
		t.Fatalf("render dependents: statements=%d err=%v", len(statements), err)
	}
	return statements[0]
}

func TestRenderDependentsSearchesForeignKeyIndexUnderSkewedStatisticsSQLite(t *testing.T) {
	for _, owners := range []int{3, 40} {
		t.Run(fmt.Sprintf("owners=%d", owners), func(t *testing.T) {
			ctx, database, fixture := openCompositeCascadeSQLite(t)
			seed := []string{
				fmt.Sprintf(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<%d) INSERT INTO "tenants" ("region","id") SELECT printf('00000000-0000-0000-0000-%%012x',1), printf('00000000-0000-0000-0000-%%012x',i) FROM n`, owners+20),
				fmt.Sprintf(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<4000) INSERT INTO "items" ("region","id","owner_region","owner_id") SELECT printf('00000000-0000-0000-0000-%%012x',1), printf('00000000-0000-0000-0000-%%012x',i), printf('00000000-0000-0000-0000-%%012x',1), printf('00000000-0000-0000-0000-%%012x',i%%%d+1) FROM n`, owners),
				"ANALYZE",
			}
			for _, statement := range seed {
				if _, err := database.ExecContext(ctx, statement); err != nil {
					t.Fatal(err)
				}
			}
			statement := renderCompositeDependents(t, fixture, compositeTenantRows(t, fixture, 1, 2), 4)
			arguments := make([]any, len(statement.Bindings()))
			for index, binding := range statement.Bindings() {
				arguments[index] = binding.Value()
			}
			plan := explainSQLitePlan(t, ctx, database, statement.SQL(), arguments)
			if !strings.Contains(plan, "SEARCH golem_cd USING INDEX idx_items_owner") || strings.Contains(plan, "SCAN golem_cd") {
				t.Fatalf("child was not searched through its foreign-key index:\n%s\n%s", statement.SQL(), plan)
			}
		})
	}
}

func TestRenderDependentsReturnsEachChildOnceSQLite(t *testing.T) {
	ctx, database, fixture := openCompositeCascadeSQLite(t)
	for _, number := range []int{1, 2, 3} {
		if _, err := database.ExecContext(ctx, `INSERT INTO "tenants" ("region","id") VALUES (?,?)`, dependentsUUIDText(number), dependentsUUIDText(number+10)); err != nil {
			t.Fatal(err)
		}
	}
	owners := map[int]int{1: 1, 2: 2, 3: 1, 4: 2, 5: 3, 6: 1, 7: 2, 8: 3}
	for child := 1; child <= 8; child++ {
		owner := owners[child]
		if _, err := database.ExecContext(ctx, `INSERT INTO "items" ("region","id","owner_region","owner_id") VALUES (?,?,?,?)`, dependentsUUIDText(owner), dependentsUUIDText(child), dependentsUUIDText(owner), dependentsUUIDText(owner+10)); err != nil {
			t.Fatal(err)
		}
	}
	fetch := func(maxRows uint32) []string {
		statement := renderCompositeDependents(t, fixture, compositeTenantRows(t, fixture, 1, 2, 1), maxRows)
		arguments := make([]any, len(statement.Bindings()))
		for index, binding := range statement.Bindings() {
			arguments[index] = binding.Value()
		}
		rows, err := database.QueryxContext(ctx, statement.SQL(), arguments...)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var identifiers []string
		for rows.Next() {
			cells, err := rows.SliceScan()
			if err != nil {
				t.Fatal(err)
			}
			identifiers = append(identifiers, fmt.Sprint(cells[1]))
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return identifiers
	}
	expected := func(children ...int) []string {
		identifiers := make([]string, len(children))
		for index, child := range children {
			identifiers[index] = dependentsUUIDText(child)
		}
		return identifiers
	}
	if got, want := fetch(10), expected(1, 2, 3, 4, 6, 7); !reflect.DeepEqual(got, want) {
		t.Fatalf("children of two parents, one listed twice: got %v want %v", got, want)
	}
	if got, want := fetch(4), expected(1, 2, 3, 4, 6); !reflect.DeepEqual(got, want) {
		t.Fatalf("sentinel window: got %v want %v", got, want)
	}
}
