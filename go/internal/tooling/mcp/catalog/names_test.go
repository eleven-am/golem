package catalog

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestNormalizeToolName(t *testing.T) {
	for _, test := range []struct {
		operation string
		want      string
	}{
		{"currentPerson", "current_person"},
		{"getURL", "get_url"},
		{"URLValue", "url_value"},
		{"HTTP2Status", "http2_status"},
		{"readIPv6Address", "read_i_pv6_address"},
		{"parseJSONAPIResponse", "parse_jsonapi_response"},
		{"findV2Records", "find_v2_records"},
		{"get_URLValue", "get_url_value"},
		{"ready_to_ship", "ready_to_ship"},
	} {
		t.Run(test.operation, func(t *testing.T) {
			got, err := NormalizeToolName(test.operation)
			if err != nil || got != test.want {
				t.Fatalf("NormalizeToolName(%q) = %q, %v, want %q", test.operation, got, err, test.want)
			}
		})
	}
	for _, name := range []string{"", "2FA", "search-items", "Résumé", "find items", strings.Repeat("xA", 43)} {
		if got, err := NormalizeToolName(name); got != "" || err == nil {
			t.Errorf("NormalizeToolName(%q) = %q, %v, want error", name, got, err)
		}
	}
}

func TestResolveToolNamePreservesExplicitOverride(t *testing.T) {
	for _, name := range []string{"Search", "mail.Search-v2", "123", strings.Repeat("Z", 128)} {
		if got, err := ResolveToolName("searchMail", name); got != name || err != nil {
			t.Errorf("ResolveToolName for %q = %q, %v", name, got, err)
		}
	}
	if got, err := ResolveToolName("searchMail", ""); got != "search_mail" || err != nil {
		t.Fatalf("empty override = %q, %v", got, err)
	}
	for _, name := range []string{" search", "search ", "search/mail", "résumé", strings.Repeat("x", 129)} {
		if got, err := ResolveToolName("searchMail", name); got != "" || err == nil {
			t.Errorf("invalid override %q = %q, %v", name, got, err)
		}
	}
}

func TestRegisterToolNamesSortsAndKeepsCaseDistinct(t *testing.T) {
	candidates := []NameCandidate{
		{Operation: "findNote", Source: "generated model Note"},
		{Operation: "confirmNote", NameOverride: "Confirm_Note", Source: "custom mutation"},
		{Operation: "confirmNote", Source: "GraphQL document"},
	}
	want := []NamedTool{
		{Name: "Confirm_Note", NameCandidate: candidates[1]},
		{Name: "confirm_note", NameCandidate: candidates[2]},
		{Name: "find_note", NameCandidate: candidates[0]},
	}
	for range 2 {
		got, err := RegisterToolNames(candidates)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("RegisterToolNames = %#v, %v, want %#v", got, err, want)
		}
		slices.Reverse(candidates)
	}
}

func TestRegisterToolNamesRejectsCrossSourceCollisions(t *testing.T) {
	candidates := []NameCandidate{
		{Operation: "GetURL", Source: "document"},
		{Operation: "unrelatedResolver", NameOverride: "get_url", Source: "custom"},
		{Operation: "getURL", Source: "model"},
		{Operation: "outgoing", NameOverride: "bad name", Source: "invalid"},
	}
	got, err := RegisterToolNames(candidates)
	if got != nil || err == nil {
		t.Fatalf("registry = %#v, %v, want atomic failure", got, err)
	}
	var collision *NameCollision
	if !errors.As(err, &collision) || collision.Name != "get_url" {
		t.Fatalf("expected structural get_url collision, got %v", err)
	}
	want := []NameCandidate{candidates[1], candidates[0], candidates[2]}
	if !reflect.DeepEqual(collision.Candidates, want) || !strings.Contains(err.Error(), `operation "outgoing" from "invalid"`) {
		t.Fatalf("unexpected collision diagnostics: %v", err)
	}
	slices.Reverse(candidates)
	if reverse, reverseErr := RegisterToolNames(candidates); reverse != nil || reverseErr == nil || reverseErr.Error() != err.Error() {
		t.Fatalf("reversing candidates changed failure: %v, %v", reverse, reverseErr)
	}
}
