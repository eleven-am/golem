package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEveryCommandRedactsURLsInWhatItPrints(t *testing.T) {
	t.Parallel()
	module := writeSingleProviderModule(t)
	for _, input := range []struct {
		flag, value, secret string
	}{
		{flag: "--root", value: "postgres://host/db?password=secret", secret: "password=secret"},
		{flag: "--schema", value: "postgres://host/db?password=secret", secret: "password=secret"},
		{flag: "--schema", value: "postgres://u:p@h/db", secret: "u:p"},
	} {
		for _, arguments := range [][]string{
			{"check", input.flag, input.value, "--app-out", "./app"},
			{"generate", input.flag, input.value, "--app-out", "./app"},
			{"inspect", input.flag, input.value},
			{"doctor", input.flag, input.value, "--provider", "sqlite", "--dsn", filepath.Join(t.TempDir(), "missing.db"), "--json"},
			{"migration", "plan", input.flag, input.value},
		} {
			var stdout, stderr bytes.Buffer
			code := run(context.Background(), module, arguments, &stdout, &stderr)
			if code == 0 {
				t.Fatalf("%v succeeded with a URL argument: stdout=%s", arguments, stdout.String())
			}
			if printed := stdout.String() + stderr.String(); strings.Contains(printed, input.secret) {
				t.Errorf("%v printed %q: %s", arguments, input.secret, printed)
			}
		}
	}
}

func TestPublishingCommandsPrintModuleRelativePaths(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("an unreadable file cannot be enforced for root")
	}
	module := writeSingleProviderModule(t)
	createInitialReviewedMigration(t, module)
	runP8Command(t, module, "generate", "--app-out", "./app")
	lock := filepath.Join(module, ".golem", "generation.lock")
	if err := os.Chmod(lock, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(lock, 0o600) })
	for _, arguments := range [][]string{
		{"check", "--app-out", "./app"},
		{"generate", "--app-out", "./app"},
		{"inspect", "--schema", "."},
	} {
		var stdout, stderr bytes.Buffer
		code := run(context.Background(), module, arguments, &stdout, &stderr)
		if code != 1 || !strings.Contains(stderr.String(), ".golem/generation.lock") || strings.Contains(stderr.String(), module) {
			t.Errorf("%v code=%d stderr=%s, want the lock named relative to the module", arguments, code, stderr.String())
		}
	}
}

func TestRenderErrorRedactsSecretsBeforeRelativisingModulePaths(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		module, input, want string
		forbidden           []string
	}{
		{module: "/", input: "dial postgres://u:pw@h/db failed", forbidden: []string{"u:pw", "pw@h"}},
		{module: "/", input: "open /src/schema.go: denied", want: "open src/schema.go: denied"},
		{module: "/w/app", input: "read /w/app2/x.go and /w/app/y.go", want: "read /w/app2/x.go and y.go"},
		{module: "/w/app", input: "module /w/app has no go.mod", want: "module . has no go.mod"},
		{module: "/w/app", input: "vendor /x/w/app/z.go", want: "vendor /x/w/app/z.go"},
		{module: "/w/app", input: "connect password=hunter2 host=db", want: "connect password=<redacted> host=db"},
		{module: "/w/app", input: "dial u:pw@db.internal:5432 refused", forbidden: []string{"u:pw"}},
		{module: `C:\w\app`, input: `C:\Users\me\go\pkg\mod\github.com\x\y@v1.2.3\f.go:3: undefined`, want: `C:\Users\me\go\pkg\mod\github.com\x\y@v1.2.3\f.go:3: undefined`},
		{module: "/w/app", input: "connect password='a b' host=db", want: "connect password=<redacted> host=db"},
		{module: "/w/app", input: "connect password = hunter2 host=db", want: "connect password = <redacted> host=db"},
		{module: "/w/app", input: `config {"password":"hunter2","host":"db"}`, want: `config {"password":<redacted>,"host":"db"}`},
		{module: "/w/app", input: "syntax error: unexpected token: ident", want: "syntax error: unexpected token: ident"},
		{module: "/w/app", input: "connect DB_PASSWORD=hunter2 host=db", want: "connect DB_PASSWORD=<redacted> host=db"},
		{module: "/w/app", input: "env API_TOKEN_V2=abc123 set", want: "env API_TOKEN_V2=<redacted> set"},
		{module: "/w/app", input: `config {"db_password":"hunter2","host":"db"}`, want: `config {"db_password":<redacted>,"host":"db"}`},
		{module: "/w/app", input: "invalid operation: accessToken == nil (mismatched types)", want: "invalid operation: accessToken == nil (mismatched types)"},
		{module: "/w/app", input: "connect password='a b", want: "connect password=<redacted>"},
		{module: "/w/app", input: `config {"password":"a b`, want: `config {"password":<redacted>`},
	} {
		got := renderError(test.module, test.input)
		if test.want != "" && got != test.want {
			t.Errorf("renderError(%q, %q) = %q, want %q", test.module, test.input, got, test.want)
		}
		for _, forbidden := range test.forbidden {
			if strings.Contains(got, forbidden) {
				t.Errorf("renderError(%q, %q) = %q still contains %q", test.module, test.input, got, forbidden)
			}
		}
	}
}

func TestDoctorHidesOutsidePathsExceptInEnvironmentDiagnostics(t *testing.T) {
	t.Parallel()
	output := newDoctorOutput("sqlite")
	output.moduleDir = "/w/app"
	output.addDetail(doctorDiagnostic{Code: "GOLEM_DOCTOR_SCHEMA_COMPILE_FAILED", Severity: "error", Message: "read /home/u/go/pkg/mod/x@v1/y.go and ../shared/z.go and /w/app/schema.go"})
	output.addDetail(doctorDiagnostic{Code: "GOLEM_DOCTOR_GO_ENVIRONMENT_UNUSABLE", Severity: "error", Message: "GOCACHE is unusable: /home/u/.cache/go-build is not writable"})
	if compile := output.Diagnostics[0].Message; strings.Contains(compile, "/home/u") || strings.Contains(compile, "../shared") || !strings.Contains(compile, "schema.go") {
		t.Errorf("compile diagnostic message = %q, want outside paths hidden and the module path relative", compile)
	}
	if environment := output.Diagnostics[1].Message; !strings.Contains(environment, "/home/u/.cache/go-build") {
		t.Errorf("environment diagnostic message = %q, want its absolute path kept", environment)
	}
}
