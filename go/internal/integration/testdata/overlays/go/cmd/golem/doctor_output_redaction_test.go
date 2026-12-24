package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestDoctorOutputRedactionCanary(t *testing.T) {
	t.Parallel()
	const canary = "P8_DOCTOR_SECRET_HOST_USER_PASSWORD_DATABASE_SQL_ROW"
	module := writeSocialModule(t, false)
	cases := []struct {
		name     string
		provider string
		dsn      string
	}{
		{
			name:     "sqlite-rejected-source",
			provider: "sqlite",
			dsn:      filepath.Join(t.TempDir(), canary+".db") + "#" + canary,
		},
		{
			name:     "postgresql-raw-connect-failure",
			provider: "postgresql",
			dsn:      "postgresql://" + canary + ":" + canary + "@127.0.0.1:1/" + canary + "?connect_timeout=1",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			for _, format := range []struct {
				name string
				arg  []string
			}{
				{name: "human"},
				{name: "json", arg: []string{"--json"}},
			} {
				t.Run(format.name, func(t *testing.T) {
					arguments := []string{"doctor", "--provider", testCase.provider, "--dsn", testCase.dsn}
					arguments = append(arguments, format.arg...)
					var stdout, stderr bytes.Buffer
					if code := runGolem(t, module, arguments, &stdout, &stderr); code != 1 {
						t.Fatalf("doctor code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
					}
					combined := stdout.String() + stderr.String()
					for _, forbidden := range []string{canary, testCase.dsn, "127.0.0.1", "connect_timeout", "connection refused", "users", "SELECT"} {
						if strings.Contains(combined, forbidden) {
							t.Fatalf("doctor disclosed %q: stdout=%s stderr=%s", forbidden, stdout.String(), stderr.String())
						}
					}
					if format.name == "json" {
						var output doctorOutput
						if err := json.Unmarshal(stdout.Bytes(), &output); err != nil {
							t.Fatal(err)
						}
						if output.Provider != testCase.provider || output.Capabilities != "fail" || output.Schema != "unreachable" || len(output.Diagnostics) == 0 {
							t.Fatalf("closed doctor output=%#v", output)
						}
					}
				})
			}
		})
	}
}

func containsDoctorDiagnostic(values []doctorDiagnostic, code, severity string) bool {
	for _, value := range values {
		if value.Code == code && value.Severity == severity {
			return true
		}
	}
	return false
}

func secondDoctorDiagnostics(t *testing.T, encoded []byte) []doctorDiagnostic {
	t.Helper()
	var output doctorOutput
	if err := json.Unmarshal(encoded, &output); err != nil {
		t.Fatal(err)
	}
	return output.Diagnostics
}
