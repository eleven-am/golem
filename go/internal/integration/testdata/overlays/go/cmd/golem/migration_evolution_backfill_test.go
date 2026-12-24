package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
)

func TestMigrationBackfillsCheckedRequiredScalars(t *testing.T) {
	for _, provider := range []ir.Provider{ir.SQLite, ir.PostgreSQL} {
		for _, field := range []string{"AnchorOn", "AnchorAmount"} {
			for _, invalid := range []bool{false, true} {
				name := string(provider) + "/" + field
				if invalid {
					name += "/rollback"
				}
				t.Run(name, func(t *testing.T) {
					initial := defaultEvolutionSchema()
					initial.providers = "golem.SQLite"
					if provider == ir.PostgreSQL {
						initial.providers = "golem.PostgreSQL"
					}
					value := newEvolution(t, initial)
					ledger := value.ledger(provider)
					added := value.schema
					added.noteFields = append(append([]string(nil), added.noteFields...), field)
					value.write(added)
					code, stdout, stderr := value.newMigration("required_anchor", nil)
					if code != 0 {
						t.Fatalf("checked scalar draft code=%d stdout=%s stderr=%s", code, stdout, stderr)
					}
					column, expression, expected := "anchor_on", "'2026-12-09'", "2026-12-09"
					if field == "AnchorAmount" {
						column, expression, expected = "anchor_amount", "length(body) * 125", "500"
						if provider == ir.PostgreSQL {
							expression, expected = "length(body) * 1.25", "5.00"
						}
					}
					if invalid {
						expression = "'not-a-date'"
						if field == "AnchorAmount" {
							expression = "1000000000000"
						}
					}
					table := `"notes"`
					if provider == ir.PostgreSQL {
						table = `"public"."notes"`
					}
					reviewed := filepath.Join(value.module, "reviewed.sql")
					statement := "UPDATE " + table + " SET \"" + column + "\" = " + expression + " WHERE \"" + column + "\" IS NULL;\n"
					if err := os.WriteFile(reviewed, []byte(statement), 0o644); err != nil {
						t.Fatal(err)
					}
					if code, stdout, stderr := value.run("migration", "backfill", "attach", "--migration", "0002_required_anchor", "--field", "Note."+field, "--file", reviewed); code != 0 {
						t.Fatalf("checked scalar attach code=%d stdout=%s stderr=%s", code, stdout, stderr)
					}
					code, stdout, stderr = value.apply(provider)
					if invalid {
						if code == 0 {
							t.Fatalf("invalid backfill accepted: %s", stdout)
						}
						columns := "SELECT count(*) FROM pragma_table_info('notes') WHERE name = '" + column + "'"
						if provider == ir.PostgreSQL {
							columns = "SELECT count(*) FROM information_schema.columns WHERE table_schema='public' AND table_name='notes' AND column_name='" + column + "'"
						}
						if got := value.query(provider, columns); got != "0" {
							t.Fatalf("failed backfill retained its staged column: %s", got)
						}
						if got := value.query(provider, "SELECT body FROM "+table); got != "kept" {
							t.Fatalf("failed backfill changed existing data: %s", got)
						}
						if got := value.ledger(provider); !reflect.DeepEqual(got, ledger) {
							t.Fatalf("failed backfill changed the ledger: %#v, want %#v", got, ledger)
						}
						return
					}
					if code != 0 {
						t.Fatalf("checked scalar apply code=%d stdout=%s stderr=%s", code, stdout, stderr)
					}
					if got := value.query(provider, "SELECT CAST(\""+column+"\" AS TEXT) FROM "+table); got != expected {
						t.Fatalf("backfilled %s=%s, want %s", field, got, expected)
					}
					value.assertSchemaCurrent(provider)
				})
			}
		}
	}
}

func TestRequiredBackfillStillRejectsUnrelatedApprovals(t *testing.T) {
	initial := defaultEvolutionSchema()
	initial.providers = "golem.SQLite"
	value := newEvolution(t, initial)
	before := treeSnapshot(t, filepath.Join(value.module, "migrations"))
	added := value.schema
	added.noteFields = append(append([]string(nil), added.noteFields...), "AnchorOn")
	added.titleType = "varchar(40)"
	value.write(added)
	if code, stdout, stderr := value.newMigration("unrelated_narrowing", nil); code != 1 || !strings.Contains(stderr, "unrelated approval") {
		t.Fatalf("unrelated narrowing accepted code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
	if after := treeSnapshot(t, filepath.Join(value.module, "migrations")); !reflect.DeepEqual(before, after) {
		t.Fatal("refused unrelated operation changed reviewed history")
	}
}
