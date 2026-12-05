package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	publicprovider "github.com/eleven-am/golem/go/provider"
	providersqlite "github.com/eleven-am/golem/go/provider/sqlite"
	sqlitedriver "github.com/ncruces/go-sqlite3/driver"
)

func TestSQLiteProfileArgumentsRejectUnsupportedCombinations(t *testing.T) {
	for _, command := range [][]string{{"migration", "apply"}, {"doctor"}} {
		for _, input := range []struct{ provider, profile string }{{"sqlite", "invalid"}, {"postgresql", "network"}, {"postgresql", "network-wal"}} {
			t.Run(command[0]+"/"+input.provider+"/"+input.profile, func(t *testing.T) {
				directory := t.TempDir()
				database := filepath.Join(directory, "must-not-exist.db")
				args := append(append([]string(nil), command...), "--provider", input.provider, "--dsn", database, "--sqlite-profile", input.profile)
				var stdout, stderr bytes.Buffer
				if code := run(context.Background(), directory, args, &stdout, &stderr); code != 2 {
					t.Fatalf("invalid profile code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
				}
				entries, err := os.ReadDir(directory)
				if err != nil || len(entries) != 0 {
					t.Fatalf("invalid profile caused filesystem effects: entries=%v err=%v", entries, err)
				}
			})
		}
	}
}

func TestSQLiteProfileFlagsAreAcceptedBeforeModuleValidation(t *testing.T) {
	for _, profile := range []string{"local", "network", "network-wal"} {
		for _, command := range [][]string{{"migration", "apply"}, {"doctor"}} {
			t.Run(command[0]+"/"+profile, func(t *testing.T) {
				directory := t.TempDir()
				args := append(append([]string(nil), command...), "--provider", "sqlite", "--dsn", filepath.Join(directory, "missing.db"), "--sqlite-profile", profile)
				var stdout, stderr bytes.Buffer
				if code := run(context.Background(), directory, args, &stdout, &stderr); code != 1 {
					t.Fatalf("valid profile was rejected before module validation: code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
				}
			})
		}
	}
}

func TestSQLiteProfilesMigrationAndDoctor(t *testing.T) {
	module := writeSingleProviderModule(t)
	runP8Command(t, module, "migration", "new", "--name", "initial")
	runP8Command(t, module, "generate", "--app-out", "./app")
	for _, profile := range []string{"local", "network", "network-wal"} {
		t.Run(profile, func(t *testing.T) {
			database := filepath.Join(t.TempDir(), "profile.db")
			runP8Command(t, module, "migration", "apply", "--provider", "sqlite", "--dsn", database, "--sqlite-profile", profile)
			wantJournal, wantLocking := "wal", "normal"
			if profile == "network" {
				wantJournal = "delete"
			}
			if profile == "network-wal" {
				wantLocking = "exclusive"
			}
			if journal := readSQLiteProfileJournal(t, database); journal != wantJournal {
				t.Fatalf("migration profile=%s journal=%s want=%s", profile, journal, wantJournal)
			}
			originalOpen := openDoctorDatabase
			openDoctorDatabase = func(ctx context.Context, provider ir.Provider, dsn string, selected sqliteProfile) (*publicprovider.Database, error) {
				opened, err := originalOpen(ctx, provider, dsn, selected)
				if err != nil {
					return nil, err
				}
				var journal, locking string
				if err := opened.UnsafeSQLX().Get(&journal, "PRAGMA journal_mode"); err != nil {
					t.Error(err)
				}
				if err := opened.UnsafeSQLX().Get(&locking, "PRAGMA locking_mode"); err != nil {
					t.Error(err)
				}
				if journal != wantJournal || locking != wantLocking {
					t.Errorf("doctor profile=%s journal=%s locking=%s", profile, journal, locking)
				}
				return opened, nil
			}
			defer func() { openDoctorDatabase = originalOpen }()
			var stdout, stderr bytes.Buffer
			args := []string{"doctor", "--provider", "sqlite", "--dsn", database, "--sqlite-profile", profile, "--json"}
			if code := run(context.Background(), module, args, &stdout, &stderr); code != 0 {
				t.Fatalf("doctor profile=%s code=%d stdout=%s stderr=%s", profile, code, stdout.String(), stderr.String())
			}
			var output doctorOutput
			if err := json.Unmarshal(stdout.Bytes(), &output); err != nil || !output.healthy() {
				t.Fatalf("doctor profile=%s output=%+v err=%v", profile, output, err)
			}
			runP8Command(t, module, "migration", "apply", "--provider", "sqlite", "--dsn", database, "--sqlite-profile", profile)
			if profile == "network-wal" {
				assertSQLiteProfileExclusiveRefusal(t, module, database)
			}
		})
	}
}

func readSQLiteProfileJournal(t *testing.T, path string) string {
	t.Helper()
	database, err := sqlitedriver.Open("file:" + path + "?mode=rw")
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	var mode string
	if err := database.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil {
		t.Fatal(err)
	}
	return mode
}

func assertSQLiteProfileExclusiveRefusal(t *testing.T, module, path string) {
	t.Helper()
	database, err := providersqlite.Open(context.Background(), providersqlite.Config{DataSourceName: path})
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	transaction, err := database.UnsafeSQLX().BeginTxx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer transaction.Rollback()
	var rows int
	if err := transaction.Get(&rows, `SELECT COUNT(*) FROM "users"`); err != nil {
		t.Fatal(err)
	}
	for _, command := range [][]string{{"migration", "apply"}, {"doctor"}} {
		args := append(append([]string(nil), command...), "--provider", "sqlite", "--dsn", path, "--sqlite-profile", "network-wal")
		if command[0] == "doctor" {
			args = append(args, "--json")
		}
		var stdout, stderr bytes.Buffer
		if code := run(context.Background(), module, args, &stdout, &stderr); code != 1 {
			t.Fatalf("exclusive profile admitted another connection: command=%v code=%d stdout=%s stderr=%s", command, code, stdout.String(), stderr.String())
		}
		if command[0] == "doctor" {
			var output doctorOutput
			if err := json.Unmarshal(stdout.Bytes(), &output); err != nil || !containsDoctorDiagnostic(output.Diagnostics, "GOLEM_DOCTOR_PROVIDER_UNREACHABLE", "error") {
				t.Fatalf("doctor did not refuse at its provider boundary: output=%+v err=%v", output, err)
			}
		}
	}
}
