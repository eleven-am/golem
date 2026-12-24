package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMigrationPlanNoChangesIsDeterministicAndReadOnly(t *testing.T) {
	module := writeSocialModule(t, false)
	createInitialReviewedMigration(t, module)
	for name, content := range map[string]string{
		"runtime.db-wal": "wal-canary", "runtime.db-shm": "shm-canary", ".golem-generation.lock": "lock-canary", ".plan-temp-canary": "temp-canary",
	} {
		if err := os.WriteFile(filepath.Join(module, name), []byte(content), 0o640); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("schema.go", filepath.Join(module, "schema-link-canary")); err != nil {
		t.Fatal(err)
	}
	before, err := snapshotMigrationPlanTree(module)
	if err != nil {
		t.Fatal(err)
	}
	first := runMigrationPlanBytes(t, module, []string{"--json"})
	second := runMigrationPlanBytes(t, module, []string{"--json"})
	if !bytes.Equal(first, second) || !bytes.Contains(first, []byte(`"status":"NO_CHANGES"`)) {
		t.Fatalf("no-change plan is not deterministic: %s / %s", first, second)
	}
	text := runMigrationPlanBytes(t, module, nil)
	if !bytes.Contains(text, []byte("No files or databases were modified.")) {
		t.Fatalf("no-change text omitted the explicit read-only outcome:\n%s", text)
	}
	var stderr bytes.Buffer
	if code := run(context.Background(), module, []string{"migration", "plan"}, refusingWriter{}, &stderr); code != 1 {
		t.Fatalf("refused output exit=%d stderr=%s", code, stderr.String())
	}
	stderr.Reset()
	if code := run(context.Background(), module, []string{"migration", "plan"}, shortWriter{}, &stderr); code != 1 || !strings.Contains(stderr.String(), "output could not be written") {
		t.Fatalf("short output exit=%d stderr=%s", code, stderr.String())
	}
	stderr.Reset()
	if code := run(context.Background(), module, []string{"migration", "plan"}, panicWriter{}, &stderr); code != 1 {
		t.Fatalf("panicked output exit=%d stderr=%s", code, stderr.String())
	}
	if err := verifyMigrationPlanTree(module, before); err != nil {
		t.Fatal("success/refusal/panic changed bytes, modes, symlinks, WAL/SHM, locks, or temp nodes")
	}
}

func TestMigrationPlanNeverPrintsSQLValuesDSNsPhysicalNamesOrAbsolutePaths(t *testing.T) {
	module, migrationID := createReviewedBackfill(t)
	t.Setenv("GOLEM_POSTGRES_DSN", "postgres://plan-secret-canary")
	encoded := runMigrationPlanBytes(t, module, []string{"--migration", migrationID, "--json"})
	for _, forbidden := range []string{module, "postgres://plan-secret-canary", "unknown", `UPDATE `, `users`, `social_cli`} {
		if bytes.Contains(encoded, []byte(forbidden)) {
			t.Fatalf("plan disclosed forbidden value %q in %s", forbidden, encoded)
		}
	}
	outside := filepath.Join(t.TempDir(), "outside-plan-secret-canary.sql")
	redacted := redactMigrationPlanError(module, errors.New("read "+outside+": postgres://user:secret@host/private"))
	if strings.Contains(redacted.Error(), outside) || strings.Contains(redacted.Error(), "user:secret") {
		t.Fatalf("adversarial error path was not redacted: %s", redacted)
	}
	var stdout, stderr bytes.Buffer
	if code := run(context.Background(), module, []string{"migration", "plan", "--migrations", outside}, &stdout, &stderr); code != 1 || strings.Contains(stderr.String(), outside) {
		t.Fatalf("invalid root disclosed argument code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
}

func TestMigrationPlanRejectsTamperPendingDraftUnknownKindAndInvalidFlags(t *testing.T) {
	t.Parallel()
	module := writeSocialModule(t, false)
	for _, args := range [][]string{
		{"--migration", "0001_initial", "--schema", "."},
		{"--migration", "0001_initial", "--root", "DefineSchema"},
		{"--migration="}, {"--provider="}, {"--provider", "mysql"}, {"--dsn", "secret"}, {"--approve", "operation"}, {"--show-sql"}, {"--format", "yaml"},
	} {
		var stdout, stderr bytes.Buffer
		if code := runMigrationPlan(context.Background(), module, args, &stdout, &stderr); code != 2 || stdout.Len() != 0 {
			t.Fatalf("invalid flags accepted args=%v code=%d stdout=%s stderr=%s", args, code, stdout.String(), stderr.String())
		}
	}
	createInitialReviewedMigration(t, module)
	rewriteManifestWithUnknownOperation(t, module, "sqlite")
	var unknownOut, unknownErr bytes.Buffer
	if code := runGolem(t, module, []string{"migration", "plan", "--migration", "0001_initial", "--provider", "postgresql", "--json"}, &unknownOut, &unknownErr); code != 1 || unknownOut.Len() != 0 {
		t.Fatalf("unknown sibling operation rendered code=%d stdout=%s stderr=%s", code, unknownOut.String(), unknownErr.String())
	}

	backfillModule := writePostgreSQLWideningModule(t)
	createInitialReviewedMigration(t, backfillModule)
	schemaPath := filepath.Join(backfillModule, "schema.go")
	content, err := os.ReadFile(schemaPath)
	if err != nil {
		t.Fatal(err)
	}
	content = addRequiredSlugField(t, content)
	if err := os.WriteFile(schemaPath, content, 0o644); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := runGolem(t, backfillModule, []string{"migration", "new", "--name", "required_slug"}, &stdout, &stderr); code != 0 {
		t.Fatalf("create pending code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	var pending migrationNewOutput
	if err := json.Unmarshal(stdout.Bytes(), &pending); err != nil || !pending.Pending {
		t.Fatalf("pending=%#v err=%v", pending, err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := runGolem(t, backfillModule, []string{"migration", "plan", "--migration", string(pending.MigrationID)}, &stdout, &stderr); code != 1 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "not immutable reviewed history") {
		t.Fatalf("pending draft rendered code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}

	invalid := writeSocialModule(t, true)
	invalidBefore, err := snapshotMigrationPlanTree(invalid)
	if err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := runGolem(t, invalid, []string{"migration", "plan", "--json"}, &stdout, &stderr); code != 1 || !bytes.Contains(stdout.Bytes(), []byte(`"formatVersion": 1`)) || !bytes.Contains(stdout.Bytes(), []byte(`"diagnostics"`)) || strings.Contains(stdout.String(), invalid) {
		t.Fatalf("closed diagnostic path code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if err := verifyMigrationPlanTree(invalid, invalidBefore); err != nil {
		t.Fatal("prospective build error changed the module tree")
	}
	for _, diagnosticCase := range []struct {
		args   []string
		canary string
	}{
		{[]string{"--root", "SuperSecretRootCanary"}, "SuperSecretRootCanary"},
		{[]string{"--schema", filepath.Join(t.TempDir(), "absolute-loader-secret-canary")}, "absolute-loader-secret-canary"},
	} {
		stdout.Reset()
		stderr.Reset()
		if code := runGolem(t, invalid, append([]string{"migration", "plan", "--json"}, diagnosticCase.args...), &stdout, &stderr); code != 1 || !bytes.Contains(stdout.Bytes(), []byte(`"diagnostics"`)) || strings.Contains(stdout.String(), diagnosticCase.canary) || strings.Contains(stderr.String(), diagnosticCase.canary) {
			t.Fatalf("diagnostic canary leaked args=%v code=%d stdout=%s stderr=%s", diagnosticCase.args, code, stdout.String(), stderr.String())
		}
	}
}

func TestMigrationPlanRefusesScratchSpaceInsideTheModule(t *testing.T) {
	module := writeSocialModule(t, false)
	temporary := filepath.Join(module, "tmp")
	if err := os.Mkdir(temporary, 0o755); err != nil {
		t.Fatal(err)
	}
	before, err := snapshotMigrationPlanTree(module)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", temporary)
	var stdout, stderr bytes.Buffer
	if code := run(context.Background(), module, []string{"migration", "plan"}, &stdout, &stderr); code != 1 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "must be outside") {
		t.Fatalf("module-contained TMPDIR accepted code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if err := verifyMigrationPlanTree(module, before); err != nil {
		t.Fatal("contained TMPDIR refusal changed the module tree")
	}
}

func TestMigrationPlanActiveWorkspaceIsCopiedAndReadOnly(t *testing.T) {
	module := writeSocialModule(t, false)
	goModPath := filepath.Join(module, "go.mod")
	goMod, err := os.ReadFile(goModPath)
	if err != nil {
		t.Fatal(err)
	}
	replaceLine := "replace github.com/eleven-am/golem/go => " + filepath.ToSlash(commandModuleRoot) + "\n"
	goMod = bytes.Replace(goMod, []byte(replaceLine), nil, 1)
	if err := os.WriteFile(goModPath, goMod, 0o644); err != nil {
		t.Fatal(err)
	}
	workspaceRoot := t.TempDir()
	workspacePath := filepath.Join(workspaceRoot, "go.work")
	workspace := "go 1.26.0\n\nuse (\n\t" + filepath.ToSlash(module) + "\n\t" + filepath.ToSlash(commandModuleRoot) + "\n)\n"
	if err := os.WriteFile(workspacePath, []byte(workspace), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOWORK", workspacePath)
	for _, sum := range []string{"", "example.invalid/unused v0.0.0 h1:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=\n"} {
		sumPath := workspacePath + ".sum"
		if sum == "" {
			_ = os.Remove(sumPath)
		} else if err := os.WriteFile(sumPath, []byte(sum), 0o640); err != nil {
			t.Fatal(err)
		}
		moduleBefore, err := snapshotMigrationPlanTree(module)
		if err != nil {
			t.Fatal(err)
		}
		workspaceBefore, err := snapshotMigrationPlanTree(workspaceRoot)
		if err != nil {
			t.Fatal(err)
		}
		var stdout, stderr bytes.Buffer
		code := run(context.Background(), module, []string{"migration", "plan", "--json"}, &stdout, &stderr)
		if code != 0 && code != 1 {
			t.Fatalf("active-workspace plan returned usage status code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
		}
		if err := verifyMigrationPlanTree(module, moduleBefore); err != nil {
			t.Fatal("active-workspace plan changed the module")
		}
		if err := verifyMigrationPlanTree(workspaceRoot, workspaceBefore); err != nil {
			t.Fatal("active-workspace plan changed go.work or go.work.sum")
		}
	}
}

type panicWriter struct{}

func (panicWriter) Write([]byte) (int, error) { panic("output canary") }

type shortWriter struct{}

func (shortWriter) Write(value []byte) (int, error) {
	if len(value) == 0 {
		return 0, nil
	}
	return len(value) - 1, nil
}

func TestRedactMigrationPlanErrorHidesEveryAbsolutePathAndKeepsModuleRelativeOnes(t *testing.T) {
	module := "/Users/roy/proj"
	for _, test := range []struct {
		input     string
		forbidden []string
		kept      []string
	}{
		{input: "read [/Users/roy/private/canary.sql]: denied", forbidden: []string{"/Users", "canary"}},
		{input: "paths /a/one,/Users/roy/private/canary.sql", forbidden: []string{"/a/one", "/Users", "canary"}},
		{input: "paths migrations/one,/Users/roy/private/canary.sql", forbidden: []string{"/Users", "canary"}, kept: []string{"migrations/one"}},
		{input: "file:/Users/roy/private/canary.sql not found", forbidden: []string{"/Users", "canary"}},
		{input: "open (/etc/passwd) failed", forbidden: []string{"/etc"}},
		{input: "flag --out=/etc/passwd", forbidden: []string{"/etc"}},
		{input: `open "/etc/passwd" and '/etc/shadow'`, forbidden: []string{"/etc"}},
		{input: "open {/etc/passwd}; then |/etc/shadow|", forbidden: []string{"/etc"}},
		{input: `read C:\Users\roy\canary.sql and D:/private/canary.sql`, forbidden: []string{`C:\Users`, "D:/private", "canary"}},
		{input: "read ../../outside/canary.sql and ~/private/canary.sql", forbidden: []string{"outside", "private", "canary"}},
		{input: "dial postgres://user:secret@host/private", forbidden: []string{"user:secret", "host/private"}},
		{input: "read " + module + "/migrations/0001_initial/migration.sql: denied", forbidden: []string{module}, kept: []string{"migrations/0001_initial/migration.sql"}},
		{input: "schema/app.golem:3:4: unknown field in " + module, forbidden: []string{module}, kept: []string{"schema/app.golem:3:4"}},
	} {
		got := redactMigrationPlanError(module, errors.New(test.input)).Error()
		for _, forbidden := range test.forbidden {
			if strings.Contains(got, forbidden) {
				t.Errorf("redact(%q)=%q still contains %q", test.input, got, forbidden)
			}
		}
		for _, kept := range test.kept {
			if !strings.Contains(got, kept) {
				t.Errorf("redact(%q)=%q lost the module-relative %q", test.input, got, kept)
			}
		}
	}
}
