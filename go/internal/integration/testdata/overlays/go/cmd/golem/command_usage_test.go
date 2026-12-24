package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
)

type refusingWriter struct{}

func (refusingWriter) Write([]byte) (int, error) { return 0, errors.New("refused") }

func TestUsageErrorsExitTwoWithoutOutput(t *testing.T) {
	for _, arguments := range [][]string{nil, {"unknown"}, {"generate", "--schema", "."}} {
		var stdout, stderr bytes.Buffer
		if code := run(context.Background(), t.TempDir(), arguments, &stdout, &stderr); code != 2 {
			t.Fatalf("arguments=%v code=%d stderr=%s", arguments, code, stderr.String())
		}
		if stdout.Len() != 0 || !strings.Contains(stderr.String(), "usage:") {
			t.Fatalf("arguments=%v stdout=%q stderr=%q", arguments, stdout.String(), stderr.String())
		}
	}
}
