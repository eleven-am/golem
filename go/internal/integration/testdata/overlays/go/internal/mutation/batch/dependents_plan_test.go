package batch

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/golem"
	compilerir "github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/integration/schematest"
	"github.com/eleven-am/golem/go/internal/integration/testproviders"
	mutationdecode "github.com/eleven-am/golem/go/internal/mutation/decode"
	"github.com/eleven-am/golem/go/internal/physical"
	policyir "github.com/eleven-am/golem/go/internal/policy/ir"
	"github.com/eleven-am/golem/go/internal/policy/schema"
	"github.com/eleven-am/golem/go/provider/postgresql/testenv"
	"github.com/jmoiron/sqlx"
)

type dependentsPlanCase struct {
	name       string
	registry   *schema.Registry
	sqlite     physical.PhysicalSchema
	postgresql physical.PhysicalSchema
	parent     golem.ModelID
	parentRows func(testing.TB) []mutationdecode.Row
	childAlias string
	childTable string
	index      string
}

func dependentsPlanCases(t *testing.T) []dependentsPlanCase {
	single := schematest.NewSubscribedRowVersionedOnDelete(t, compilerir.ActionCascade)
	composite := schematest.NewCompositeRelationCascadeIndexed(t)
	return []dependentsPlanCase{
		{
			name: "single column foreign key", registry: single.Registry, sqlite: single.SQLite, postgresql: single.PostgreSQL, parent: single.User,
			parentRows: func(t testing.TB) []mutationdecode.Row {
				name, _ := policyir.StringValue("owner")
				var rows []mutationdecode.Row
				for number := uint32(1); number <= 2; number++ {
					row, err := mutationdecode.NewRow(single.Registry, policyir.ModelID(single.User), []mutationdecode.Cell{
						mutationdecode.Value(policyir.FieldID(single.UserID), identityDepthUUID(number)),
						mutationdecode.Value(policyir.FieldID(single.UserName), name),
					})
					if err != nil {
						t.Fatal(err)
					}
					rows = append(rows, row)
				}
				return rows
			},
			childAlias: "golem_cd", childTable: "posts", index: "idx_posts_author",
		},
		{
			name: "composite foreign key", registry: composite.Registry, sqlite: composite.SQLite, postgresql: composite.PostgreSQL, parent: composite.Tenant,
			parentRows: func(t testing.TB) []mutationdecode.Row {
				var rows []mutationdecode.Row
				for number := uint32(1); number <= 2; number++ {
					row, err := mutationdecode.NewRow(composite.Registry, policyir.ModelID(composite.Tenant), []mutationdecode.Cell{
						mutationdecode.Value(policyir.FieldID(composite.TenantRegion), identityDepthUUID(number)),
						mutationdecode.Value(policyir.FieldID(composite.TenantID), identityDepthUUID(number+10)),
					})
					if err != nil {
						t.Fatal(err)
					}
					rows = append(rows, row)
				}
				return rows
			},
			childAlias: "golem_cd", childTable: "items", index: "idx_items_owner",
		},
	}
}

func renderDependentsPlanStatement(t *testing.T, test dependentsPlanCase, provider policyir.Provider) (string, []any) {
	t.Helper()
	effects := test.registry.DeleteEffects(test.parent)
	if len(effects) != 1 {
		t.Fatalf("expected one cascade endpoint, got %d", len(effects))
	}
	statements, err := RenderDependents(DependentsRequest{
		Registry: test.registry, Provider: provider, Parent: policyir.ModelID(test.parent),
		Parents: test.parentRows(t), Effect: effects[0], MaxRows: 4, MaxParameters: 999,
	})
	if err != nil || len(statements) != 1 {
		t.Fatalf("render dependents: statements=%d err=%v", len(statements), err)
	}
	bindings := statements[0].Bindings()
	arguments := make([]any, len(bindings))
	for index, binding := range bindings {
		arguments[index] = binding.Value()
	}
	return statements[0].SQL(), arguments
}

func TestRenderDependentsSearchesForeignKeyIndexSQLite(t *testing.T) {
	for _, test := range dependentsPlanCases(t) {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			database, err := testproviders.SQLite().Open(ctx, filepath.Join(t.TempDir(), "plan.db"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = database.Close() })
			if err := testproviders.SQLite().ApplyInitial(ctx, database, test.sqlite); err != nil {
				t.Fatal(err)
			}
			text, arguments := renderDependentsPlanStatement(t, test, policyir.ProviderSQLite)
			joined := explainSQLitePlan(t, ctx, database, text, arguments)
			if !strings.Contains(joined, "SEARCH "+test.childAlias+" USING INDEX "+test.index) {
				t.Fatalf("child was not searched through %s:\n%s\n%s", test.index, text, joined)
			}
			if strings.Contains(joined, "SCAN "+test.childAlias) {
				t.Fatalf("child was scanned:\n%s\n%s", text, joined)
			}
		})
	}
}

func TestRenderDependentsUsesForeignKeyIndexPostgreSQL(t *testing.T) {
	for _, test := range dependentsPlanCases(t) {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			database, err := testproviders.PostgreSQL().Open(ctx, testenv.DisposablePostgreSQL(t, testenv.PostgreSQLDSNVariable))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = database.Close() })
			if err := testproviders.PostgreSQL().ApplyInitial(ctx, database, test.postgresql); err != nil {
				t.Fatal(err)
			}
			text, arguments := renderDependentsPlanStatement(t, test, policyir.ProviderPostgreSQL)
			plan := explainPostgreSQLWithoutSequentialScans(t, ctx, database, text, arguments)
			if !strings.Contains(plan, "Index") || !strings.Contains(plan, test.index) {
				t.Fatalf("child was not read through %s:\n%s\n%s", test.index, text, plan)
			}
			if strings.Contains(plan, "Seq Scan on "+test.childTable) {
				t.Fatalf("child was scanned sequentially:\n%s\n%s", text, plan)
			}
		})
	}
}

func explainPostgreSQLWithoutSequentialScans(t *testing.T, ctx context.Context, database *sqlx.DB, text string, arguments []any) string {
	t.Helper()
	transaction, err := database.BeginTxx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = transaction.Rollback() }()
	if _, err := transaction.ExecContext(ctx, "SET LOCAL enable_seqscan = off"); err != nil {
		t.Fatal(err)
	}
	var lines []string
	if err := transaction.SelectContext(ctx, &lines, "EXPLAIN "+text, arguments...); err != nil {
		t.Fatal(err)
	}
	return strings.Join(lines, "\n")
}

func explainSQLitePlan(t *testing.T, ctx context.Context, database *sqlx.DB, text string, arguments []any) string {
	t.Helper()
	rows, err := database.QueryxContext(ctx, "EXPLAIN QUERY PLAN "+text, arguments...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var identifier, parent, unused int
		var detail string
		if err := rows.Scan(&identifier, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return strings.Join(plan, "\n")
}
