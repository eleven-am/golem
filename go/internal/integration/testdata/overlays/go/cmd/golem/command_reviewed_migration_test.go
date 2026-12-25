package main

import (
	"bytes"
	"testing"
)

func createInitialReviewedMigration(t *testing.T, module string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if code := runGolem(t, module, []string{"migration", "new", "--name", "initial"}, &stdout, &stderr); code != 0 {
		t.Fatalf("initial reviewed migration code=%d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
}
