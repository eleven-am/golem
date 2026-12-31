// Package mcpcontract describes reviewed fixed-tool transport options.
package mcpcontract

import (
	"fmt"
	"mime"
	"regexp"
	"strings"
	"unicode"
)

// ReceiptLookup identifies an eligible read tool and its receipt argument.
type ReceiptLookup struct {
	Tool     string `json:"tool"`
	Argument string `json:"argument"`
}

var applicationCode = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)

// ValidatePublicError checks an application-owned code and its static message.
func ValidatePublicError(code, message string) error {
	switch code {
	case "BAD_REQUEST", "BAD_USER_INPUT", "COMMITTED_RESULT_UNAVAILABLE", "CONFLICT", "DEADLINE_EXCEEDED",
		"FORBIDDEN", "GRAPHQL_VALIDATION_FAILED", "INPUT_LIMIT_EXCEEDED", "INTERNAL_SERVER_ERROR", "LIMIT_EXCEEDED",
		"NOT_FOUND", "QUERY_LIMIT_EXCEEDED", "SERVICE_UNAVAILABLE", "UNAUTHENTICATED":
		return fmt.Errorf("MCP public error code %q is reserved", code)
	}
	if !applicationCode.MatchString(code) || strings.HasPrefix(code, "MCP_") || strings.HasPrefix(code, "P9_") {
		return fmt.Errorf("invalid MCP public application error code %q", code)
	}
	if strings.TrimSpace(message) != message || message == "" || len(message) > 512 || strings.ContainsFunc(message, unicode.IsControl) {
		return fmt.Errorf("MCP public error %q requires a nonblank single-line message of at most 512 bytes", code)
	}
	return nil
}

// ValidateResourceMIME checks the exact media type accepted by a fixed read.
func ValidateResourceMIME(value string) error {
	mediaType, params, err := mime.ParseMediaType(value)
	if err != nil || mediaType != value || len(params) != 0 || !strings.Contains(value, "/") || strings.Contains(value, "*") {
		return fmt.Errorf("MCP embedded resource requires a concrete lowercase MIME type without parameters")
	}
	return nil
}
