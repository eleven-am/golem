package sql

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/golem"
	"github.com/eleven-am/golem/go/internal/integration/schematest"
	"github.com/eleven-am/golem/go/internal/integration/testproviders"
	policybind "github.com/eleven-am/golem/go/internal/policy/bind"
	policyir "github.com/eleven-am/golem/go/internal/policy/ir"
	"github.com/eleven-am/golem/go/internal/policy/normalize"
	readbind "github.com/eleven-am/golem/go/internal/read/bind"
	readplan "github.com/eleven-am/golem/go/internal/read/plan"
	"github.com/jmoiron/sqlx"
)

func valueSeekIdentity(t testing.TB, ordinal int) golem.UUID {
	t.Helper()
	value, err := golem.ParseUUID(fmt.Sprintf("00000000-0000-4000-8000-%012d", ordinal))
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func valueSeekDatabase(t testing.TB, fixture schematest.Fixture, provider policyir.Provider) *sqlx.DB {
	t.Helper()
	if provider == policyir.ProviderPostgreSQL {
		return openBatchSeekPostgreSQL(t, fixture)
	}
	return openBatchSeekSQLite(t, fixture)
}

func valueSeekStatement[M any](t testing.TB, fixture schematest.Fixture, database *sqlx.DB, provider policyir.Provider, descriptor golem.ModelDescriptor[M], policies renderPolicySet, options ...golem.ReadOption[M]) Statement {
	t.Helper()
	frozen, err := golem.FreezeFindMany(descriptor, options...)
	if err != nil {
		t.Fatal(err)
	}
	request, err := readbind.Request(frozen, fixture.Registry, policyir.PortableProviders())
	if err != nil {
		t.Fatal(err)
	}
	planned, err := readplan.System(request, fixture.Registry, readplan.DefaultLimits())
	if policies != nil {
		planned, err = readplan.Caller(request, fixture.Registry, policies, readplan.DefaultLimits())
	}
	if err != nil {
		t.Fatal(err)
	}
	factory := testproviders.PostgreSQL()
	if provider == policyir.ProviderSQLite {
		factory = testproviders.SQLite()
	}
	proof, err := factory.PolicyCapabilityProof(context.Background(), database, [32]byte(fixture.Registry.ModelFingerprint()))
	if err != nil {
		t.Fatal(err)
	}
	statement, err := Render(planned, fixture.Registry, provider, proof)
	if err != nil {
		t.Fatal(err)
	}
	return statement
}

func valueSeekIDs(t testing.TB, database *sqlx.DB, statement Statement) []string {
	t.Helper()
	rows, err := database.Queryx(statement.SQL(), statement.Args()...)
	if err != nil {
		t.Fatalf("execute %s args=%#v: %v", statement.SQL(), statement.Args(), err)
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	var identities []string
	for rows.Next() {
		var identity string
		destinations := make([]any, len(columns))
		destinations[0] = &identity
		for index := 1; index < len(destinations); index++ {
			destinations[index] = new(any)
		}
		if err := rows.Scan(destinations...); err != nil {
			t.Fatal(err)
		}
		identities = append(identities, identity)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return identities
}

func assertValueSeekIDs(t testing.TB, database *sqlx.DB, statement Statement, ordinals ...int) {
	t.Helper()
	var expected []string
	for _, ordinal := range ordinals {
		expected = append(expected, valueSeekIdentity(t, ordinal).String())
	}
	if actual := valueSeekIDs(t, database, statement); !reflect.DeepEqual(actual, expected) {
		t.Fatalf("page=%v want=%v", actual, expected)
	}
}

func TestValueSeekAfterDeletedAnchorKeepsStrictOrderLimitAndPolicy(t *testing.T) {
	for _, provider := range []policyir.Provider{policyir.ProviderSQLite, policyir.ProviderPostgreSQL} {
		t.Run(fmt.Sprint(provider), func(t *testing.T) {
			fixture := schematest.New(t)
			database := valueSeekDatabase(t, fixture, provider)
			for index, name := range []string{"a", "b", "b", "c", "c", "z"} {
				if _, err := database.Exec(database.Rebind(`INSERT INTO "users" ("id","name") VALUES (?,?)`), valueSeekIdentity(t, index+1).String(), name); err != nil {
					t.Fatal(err)
				}
			}
			descriptor := golem.GeneratedModelDescriptor[renderUser](fixture.User, golem.GeneratedDescriptorShape(nil, nil, nil, nil))
			id := golem.GeneratedEqualField[renderUser, golem.UUID](fixture.UserID)
			name := golem.GeneratedTextField[renderUser, string](fixture.UserName)
			first := valueSeekStatement(t, fixture, database, provider, descriptor, nil, golem.OrderBy(name.Asc()), golem.Take[renderUser](2), golem.Select[renderUser](id))
			assertValueSeekIDs(t, database, first, 1, 2)
			if _, err := database.Exec(database.Rebind(`DELETE FROM "users" WHERE "id"=?`), valueSeekIdentity(t, 2).String()); err != nil {
				t.Fatal(err)
			}
			options := []golem.ReadOption[renderUser]{golem.OrderBy(name.Asc()), golem.SeekAfter(golem.SeekValue(name, "b"), golem.SeekValue(id, valueSeekIdentity(t, 2))), golem.Take[renderUser](2), golem.Select[renderUser](id)}
			afterDeleted := valueSeekStatement(t, fixture, database, provider, descriptor, nil, options...)
			assertValueSeekIDs(t, database, afterDeleted, 3, 4)
			rules := golem.NewRules[renderUser]()
			rules.CanRead(name.StartsWith("c"))
			frozenPolicy, err := rules.Freeze(fixture.User)
			if err != nil {
				t.Fatal(err)
			}
			boundPolicy, err := policybind.Policy(frozenPolicy, fixture.Registry, policyir.PortableProviders())
			if err != nil {
				t.Fatal(err)
			}
			boundPolicy, err = normalize.Policy(boundPolicy)
			if err != nil {
				t.Fatal(err)
			}
			policies := renderPolicySet{policyir.ModelID(fixture.User): boundPolicy}
			options = append(options, golem.Where(name.Contains("c")))
			scoped := valueSeekStatement(t, fixture, database, provider, descriptor, policies, options...)
			assertValueSeekIDs(t, database, scoped, 4, 5)
		})
	}
}

func TestValueSeekNullableMixedDirectionAndUUIDTies(t *testing.T) {
	for _, provider := range []policyir.Provider{policyir.ProviderSQLite, policyir.ProviderPostgreSQL} {
		t.Run(fmt.Sprint(provider), func(t *testing.T) {
			fixture := schematest.NewMutationExactValues(t)
			database := valueSeekDatabase(t, fixture, provider)
			if _, err := database.Exec(database.Rebind(`INSERT INTO "users" ("id","name") VALUES (?,?)`), valueSeekIdentity(t, 99).String(), "owner"); err != nil {
				t.Fatal(err)
			}
			for index, row := range []struct {
				nullable any
				title    string
			}{{nil, "a"}, {nil, "b"}, {"a", "z"}, {"a", "y"}, {"b", "x"}, {"b", "x"}} {
				if _, err := database.Exec(database.Rebind(`INSERT INTO "posts" ("id","author_id","title","big_int","decimal_value","nullable_text") VALUES (?,?,?,?,?,?)`), valueSeekIdentity(t, index+1).String(), valueSeekIdentity(t, 99).String(), row.title, int64(0), "0.0000000000000", row.nullable); err != nil {
					t.Fatal(err)
				}
			}
			descriptor := golem.GeneratedModelDescriptor[renderPost](fixture.Post, golem.GeneratedDescriptorShape(nil, nil, nil, nil))
			id := golem.GeneratedEqualField[renderPost, golem.UUID](fixture.PostID)
			title := golem.GeneratedTextField[renderPost, string](fixture.PostTitle)
			nullable := golem.GeneratedNullableTextField[renderPost, string](fixture.PostNullableText)
			for _, scenario := range []struct {
				name     string
				order    golem.ReadOption[renderPost]
				boundary golem.ReadOption[renderPost]
				expected []int
			}{
				{"ascending null", golem.OrderBy(nullable.Asc(), title.Desc()), golem.SeekAfter(golem.SeekNull(nullable), golem.SeekValue(title, "a"), golem.SeekValue(id, valueSeekIdentity(t, 1))), []int{3, 4, 5, 6}},
				{"ascending present", golem.OrderBy(nullable.Asc(), title.Desc()), golem.SeekAfter(golem.SeekValue(nullable, "a"), golem.SeekValue(title, "z"), golem.SeekValue(id, valueSeekIdentity(t, 3))), []int{4, 5, 6}},
				{"descending present", golem.OrderBy(nullable.Desc(), title.Asc(), id.Desc()), golem.SeekAfter(golem.SeekValue(nullable, "a"), golem.SeekValue(title, "y"), golem.SeekValue(id, valueSeekIdentity(t, 4))), []int{3, 1, 2}},
				{"descending null", golem.OrderBy(nullable.Desc(), title.Asc(), id.Desc()), golem.SeekAfter(golem.SeekNull(nullable), golem.SeekValue(title, "a"), golem.SeekValue(id, valueSeekIdentity(t, 1))), []int{2}},
				{"uuid descending tie", golem.OrderBy(nullable.Desc(), title.Asc(), id.Desc()), golem.SeekAfter(golem.SeekValue(nullable, "b"), golem.SeekValue(title, "x"), golem.SeekValue(id, valueSeekIdentity(t, 6))), []int{5, 4, 3, 1, 2}},
			} {
				t.Run(scenario.name, func(t *testing.T) {
					statement := valueSeekStatement(t, fixture, database, provider, descriptor, nil, scenario.order, scenario.boundary, golem.Take[renderPost](10), golem.Select[renderPost](id))
					assertValueSeekIDs(t, database, statement, scenario.expected...)
				})
			}
		})
	}
}

func TestValueSeekValidatesSchemaAndCompleteEffectiveOrder(t *testing.T) {
	fixture := schematest.New(t)
	descriptor := golem.GeneratedModelDescriptor[renderUser](fixture.User, golem.GeneratedDescriptorShape(nil, nil, nil, nil))
	id := golem.GeneratedEqualField[renderUser, golem.UUID](fixture.UserID)
	name := golem.GeneratedTextField[renderUser, string](fixture.UserName)
	for _, scenario := range []struct {
		name           string
		options        []golem.ReadOption[renderUser]
		bindingFailure bool
	}{
		{"nonnullable null", []golem.ReadOption[renderUser]{golem.SeekAfter(golem.SeekNull(id))}, true},
		{"wrong value type", []golem.ReadOption[renderUser]{golem.SeekAfter(golem.SeekValue(golem.GeneratedEqualField[renderUser, int64](fixture.UserID), int64(7)))}, true},
		{"missing automatic primary key", []golem.ReadOption[renderUser]{golem.OrderBy(name.Asc()), golem.SeekAfter(golem.SeekValue(name, "b"))}, false},
		{"extra unordered field", []golem.ReadOption[renderUser]{golem.OrderBy(id.Asc()), golem.SeekAfter(golem.SeekValue(name, "b"), golem.SeekValue(id, valueSeekIdentity(t, 1)))}, false},
		{"wrong ordered field", []golem.ReadOption[renderUser]{golem.OrderBy(name.Asc()), golem.SeekAfter(golem.SeekValue(id, valueSeekIdentity(t, 1)))}, false},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			frozen, err := golem.FreezeFindMany(descriptor, scenario.options...)
			if err != nil {
				t.Fatal(err)
			}
			request, err := readbind.Request(frozen, fixture.Registry, policyir.PortableProviders())
			if scenario.bindingFailure {
				if err == nil {
					t.Fatal("invalid typed boundary bound")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := readplan.System(request, fixture.Registry, readplan.DefaultLimits()); err == nil {
				t.Fatal("incomplete effective order was accepted")
			}
		})
	}
	frozen, err := golem.FreezeFindMany(descriptor, golem.SeekAfter(golem.SeekValue(id, valueSeekIdentity(t, 1))))
	if err != nil {
		t.Fatal(err)
	}
	request, err := readbind.Request(frozen, fixture.Registry, policyir.PortableProviders())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := readplan.System(request, fixture.Registry, readplan.DefaultLimits()); err != nil {
		t.Fatalf("implicit primary-key order rejected: %v", err)
	}
}

func TestValueSeekNestedReadsKeepCorrelationAndBindOffsets(t *testing.T) {
	for _, provider := range []policyir.Provider{policyir.ProviderSQLite, policyir.ProviderPostgreSQL} {
		t.Run(fmt.Sprint(provider), func(t *testing.T) {
			fixture := schematest.NewIndexed(t)
			database := valueSeekDatabase(t, fixture, provider)
			for _, ordinal := range []int{90, 99} {
				if _, err := database.Exec(database.Rebind(`INSERT INTO "users" ("id","name") VALUES (?,?)`), valueSeekIdentity(t, ordinal).String(), "owner"); err != nil {
					t.Fatal(err)
				}
			}
			for index, row := range []struct {
				owner int
				title string
			}{{90, "a"}, {90, "b"}, {90, "c"}, {99, "b"}, {99, "c"}} {
				if _, err := database.Exec(database.Rebind(`INSERT INTO "posts" ("id","author_id","title") VALUES (?,?,?)`), valueSeekIdentity(t, index+1).String(), valueSeekIdentity(t, row.owner).String(), row.title); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := database.Exec(database.Rebind(`DELETE FROM "posts" WHERE "id"=?`), valueSeekIdentity(t, 2).String()); err != nil {
				t.Fatal(err)
			}
			descriptor := golem.GeneratedModelDescriptor[renderUser](fixture.User, golem.GeneratedDescriptorShape(nil, nil, nil, nil))
			id := golem.GeneratedEqualField[renderUser, golem.UUID](fixture.UserID)
			name := golem.GeneratedTextField[renderUser, string](fixture.UserName)
			postID := golem.GeneratedEqualField[renderPost, golem.UUID](fixture.PostID)
			title := golem.GeneratedTextField[renderPost, string](fixture.PostTitle)
			posts := golem.GeneratedToMany[renderUser, renderPost](fixture.UserPosts, fixture.Authorship, fixture.Post)
			frozen, err := golem.FreezeFindMany(descriptor,
				golem.Where(name.StartsWith("own")),
				golem.SeekAfter(golem.SeekValue(id, valueSeekIdentity(t, 89))),
				golem.Select[renderUser](id, posts.Args(golem.Where(golem.Or(title.Contains("b"), title.Contains("c"))), golem.OrderBy(title.Asc()), golem.SeekAfter(golem.SeekValue(title, "b"), golem.SeekValue(postID, valueSeekIdentity(t, 2))), golem.Take[renderPost](1), golem.Select[renderPost](postID))),
			)
			if err != nil {
				t.Fatal(err)
			}
			request, err := readbind.Request(frozen, fixture.Registry, policyir.PortableProviders())
			if err != nil {
				t.Fatal(err)
			}
			planned, err := readplan.System(request, fixture.Registry, readplan.DefaultLimits())
			if err != nil {
				t.Fatal(err)
			}
			factory := testproviders.PostgreSQL()
			if provider == policyir.ProviderSQLite {
				factory = testproviders.SQLite()
			}
			proof, err := factory.PolicyCapabilityProof(context.Background(), database, [32]byte(fixture.Registry.ModelFingerprint()))
			if err != nil {
				t.Fatal(err)
			}
			statement, err := Render(planned, fixture.Registry, provider, proof)
			if err != nil {
				t.Fatal(err)
			}
			if len(statement.CorrelatedColumns()) != 1 {
				t.Fatal("indexed relation did not use correlated read")
			}
			rows, err := database.Queryx(statement.SQL(), statement.Args()...)
			if err != nil {
				t.Fatalf("execute %s args=%#v: %v", statement.SQL(), statement.Args(), err)
			}
			var actual []string
			for rows.Next() {
				var owner string
				var payload []byte
				destinations := make([]any, len(statement.Columns())+len(statement.CorrelatedColumns()))
				for index := range destinations {
					destinations[index] = new(any)
				}
				destinations[0] = &owner
				destinations[len(statement.Columns())] = &payload
				if err := rows.Scan(destinations...); err != nil {
					rows.Close()
					t.Fatal(err)
				}
				var children []map[string]any
				if err := json.Unmarshal(payload, &children); err != nil {
					rows.Close()
					t.Fatal(err)
				}
				if len(children) != 1 {
					rows.Close()
					t.Fatalf("owner=%s children=%s", owner, payload)
				}
				actual = append(actual, fmt.Sprint(children[0]["golem_c0"]))
			}
			if err := rows.Err(); err != nil {
				rows.Close()
				t.Fatal(err)
			}
			rows.Close()
			expected := []string{valueSeekIdentity(t, 3).String(), valueSeekIdentity(t, 4).String()}
			if !reflect.DeepEqual(actual, expected) {
				t.Fatalf("correlated pages=%v want=%v", actual, expected)
			}
			endpoint, present := fixture.Registry.RelationEndpoint(fixture.User, fixture.UserPosts, fixture.Authorship)
			if !present {
				t.Fatal("relation endpoint absent")
			}
			keys := [][]policyir.Value{{policyir.UUIDValue(valueSeekIdentity(t, 90).Bytes())}, {policyir.UUIDValue(valueSeekIdentity(t, 99).Bytes())}}
			batch, err := RenderBatch(planned.Relations()[0].Child(), endpoint, keys, fixture.Registry, provider, proof)
			if err != nil {
				t.Fatal(err)
			}
			assertValueSeekIDs(t, database, batch.statement, 3, 4)
		})
	}
}

func valueSeekBusyPage(t testing.TB, provider policyir.Provider, descending bool) (*sqlx.DB, Statement) {
	t.Helper()
	const population = 8192
	const remaining = 4
	fixture := schematest.New(t)
	database := valueSeekDatabase(t, fixture, provider)
	seed := `INSERT INTO "users" ("id","name") SELECT printf('00000000-0000-4000-8000-%012d', value), 'busy' FROM generate_series(1, ?1)`
	index := `CREATE INDEX "users_name_seek" ON "users" ("name" COLLATE BINARY,"id")`
	if provider == policyir.ProviderPostgreSQL {
		seed = `INSERT INTO "users" ("id","name") SELECT ('00000000-0000-4000-8000-' || lpad(value::text,12,'0'))::uuid, 'busy' FROM generate_series(1,$1) AS value`
		index = `CREATE INDEX "users_name_seek" ON "users" ("name" COLLATE "C","id")`
	}
	if _, err := database.Exec(seed, population); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(index); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`ANALYZE "users"`); err != nil {
		t.Fatal(err)
	}
	descriptor := golem.GeneratedModelDescriptor[renderUser](fixture.User, golem.GeneratedDescriptorShape(nil, nil, nil, nil))
	id := golem.GeneratedEqualField[renderUser, golem.UUID](fixture.UserID)
	name := golem.GeneratedTextField[renderUser, string](fixture.UserName)
	order := golem.OrderBy(name.Asc())
	boundary := population - remaining
	expected := []int{boundary + 1, boundary + 2, boundary + 3}
	if descending {
		order = golem.OrderBy(name.Desc(), id.Desc())
		boundary = remaining + 1
		expected = []int{boundary - 1, boundary - 2, boundary - 3}
	}
	statement := valueSeekStatement(t, fixture, database, provider, descriptor, nil,
		order,
		golem.SeekAfter(golem.SeekValue(name, "busy"), golem.SeekValue(id, valueSeekIdentity(t, boundary))),
		golem.Take[renderUser](3), golem.Select[renderUser](id),
	)
	assertValueSeekIDs(t, database, statement, expected...)
	return database, statement
}

func TestSQLiteValueSeekBoundsIndexWorkAcrossBusyEqualSortKey(t *testing.T) {
	for _, descending := range []bool{false, true} {
		t.Run(fmt.Sprintf("descending=%t", descending), func(t *testing.T) {
			database, statement := valueSeekBusyPage(t, policyir.ProviderSQLite, descending)
			bound := "(name,id)>(?,?)"
			scalarBound := "id>?"
			if descending {
				bound = "(name,id)<(?,?)"
				scalarBound = "id<?"
			}
			rows, err := database.Queryx("EXPLAIN QUERY PLAN "+statement.SQL(), statement.Args()...)
			if err != nil {
				t.Fatalf("explain %s: %v", statement.SQL(), err)
			}
			defer rows.Close()
			var lines []string
			uuidBoundary := false
			for rows.Next() {
				var step batchSeekPlanStep
				var unused int
				if err := rows.Scan(&step.id, &step.parent, &unused, &step.detail); err != nil {
					t.Fatal(err)
				}
				lines = append(lines, step.detail)
				if strings.HasPrefix(step.detail, "SCAN golem_r0") {
					t.Fatalf("seek scans the busy prefix: %s\n%s", strings.Join(lines, "\n"), statement.SQL())
				}
				if strings.HasPrefix(step.detail, "SEARCH golem_r0 USING ") && strings.Contains(step.detail, "INDEX users_name_seek") && (strings.Contains(step.detail, bound) || strings.Contains(step.detail, scalarBound)) {
					uuidBoundary = true
				}
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			if !uuidBoundary {
				t.Fatalf("seek never bounds the UUID range within the equal-key index: %s\n%s", strings.Join(lines, "\n"), statement.SQL())
			}
			t.Logf("busy-key index plan:\n%s", strings.Join(lines, "\n"))
		})
	}
}

func TestPostgreSQLValueSeekBoundsIndexWorkAcrossBusyEqualSortKey(t *testing.T) {
	for _, descending := range []bool{false, true} {
		t.Run(fmt.Sprintf("descending=%t", descending), func(t *testing.T) {
			database, statement := valueSeekBusyPage(t, policyir.ProviderPostgreSQL, descending)
			var raw string
			if err := database.Get(&raw, "EXPLAIN (ANALYZE, COSTS OFF, TIMING OFF, FORMAT JSON) "+statement.SQL(), statement.Args()...); err != nil {
				t.Fatalf("explain %s: %v", statement.SQL(), err)
			}
			var plans []struct {
				Plan batchSeekPGNode `json:"Plan"`
			}
			if err := json.Unmarshal([]byte(raw), &plans); err != nil || len(plans) != 1 {
				t.Fatalf("plan %s: %v", raw, err)
			}
			inspected := 0.0
			indexed := false
			plans[0].Plan.walk(func(node batchSeekPGNode) {
				if node.RelationName == "users" {
					inspected += (node.ActualRows + node.RowsRemovedByFilter + node.RowsRemovedByIndexRecheck) * node.ActualLoops
				}
				if node.IndexName == "users_name_seek" && strings.Contains(node.IndexCondition, "id") {
					indexed = true
				}
			})
			if !indexed || inspected == 0 || inspected > 4 {
				t.Fatalf("seek inspected %v user rows for 3 results with 4 remaining, indexed=%t:\n%s\n%s", inspected, indexed, raw, statement.SQL())
			}
			t.Logf("busy-key actual plan:\n%s", raw)
		})
	}
}

func TestSQLiteValueSeekKeepsBinaryOrderingWithNoCaseColumn(t *testing.T) {
	fixture := schematest.New(t)
	database, err := testproviders.SQLite().Open(context.Background(), filepath.Join(t.TempDir(), "seek-nocase.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	if _, err := database.Exec(`CREATE TABLE "users" ("id" TEXT NOT NULL PRIMARY KEY,"name" TEXT NOT NULL COLLATE NOCASE)`); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Exec(`CREATE INDEX "users_name_seek" ON "users" ("name" COLLATE BINARY,"id")`); err != nil {
		t.Fatal(err)
	}
	for index, name := range []string{"A", "a", "B", "b", "Z", "z"} {
		if _, err := database.Exec(`INSERT INTO "users" ("id","name") VALUES (?,?)`, valueSeekIdentity(t, index+1).String(), name); err != nil {
			t.Fatal(err)
		}
	}
	descriptor := golem.GeneratedModelDescriptor[renderUser](fixture.User, golem.GeneratedDescriptorShape(nil, nil, nil, nil))
	id := golem.GeneratedEqualField[renderUser, golem.UUID](fixture.UserID)
	name := golem.GeneratedTextField[renderUser, string](fixture.UserName)
	ascending := valueSeekStatement(t, fixture, database, policyir.ProviderSQLite, descriptor, nil,
		golem.OrderBy(name.Asc()), golem.SeekAfter(golem.SeekValue(name, "Z"), golem.SeekValue(id, valueSeekIdentity(t, 5))), golem.Take[renderUser](10), golem.Select[renderUser](id),
	)
	assertValueSeekIDs(t, database, ascending, 2, 4, 6)
	descending := valueSeekStatement(t, fixture, database, policyir.ProviderSQLite, descriptor, nil,
		golem.OrderBy(name.Desc(), id.Desc()), golem.SeekAfter(golem.SeekValue(name, "a"), golem.SeekValue(id, valueSeekIdentity(t, 2))), golem.Take[renderUser](10), golem.Select[renderUser](id),
	)
	assertValueSeekIDs(t, database, descending, 5, 3, 1)
}
