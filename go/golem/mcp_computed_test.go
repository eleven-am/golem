package golem

import (
	"errors"
	"strings"
	"testing"
)

func TestMCPComputedSelectionRejectedByRuntimeRead(t *testing.T) {
	selection := MCPComputedField[readPost, struct{}]("summary").Select(struct{}{})
	_, err := FreezeFindMany(readPostDescriptor, Select(selection))
	var failure *Error
	if !errors.As(err, &failure) || failure.Code != CodeBadUserInput || !strings.Contains(failure.Message, "MCPSelect") {
		t.Fatalf("read request error = %v", err)
	}
}
