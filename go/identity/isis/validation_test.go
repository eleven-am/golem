package isis

import (
	"context"
	"errors"
	"testing"
)

func TestBindAndAdmitRefuseAnInvalidAdmission(t *testing.T) {
	always := func(context.Context, Identity) (bool, error) { return true, nil }

	for name, admission := range map[string]Admission{
		"no scopes":                                  {},
		"session without scopes":                     {Session: operate, Requirements: []Requirement{{Capabilities: operate, Group: operators}}},
		"empty scope":                                {Scopes: []ScopeGrant{{Capabilities: read}}},
		"duplicate scope":                            {Scopes: []ScopeGrant{{Scope: "hermes.read", Capabilities: read}, {Scope: "hermes.read", Capabilities: use}}},
		"grant without capabilities":                 {Scopes: []ScopeGrant{{Scope: "hermes.read"}}},
		"requirement without capabilities":           {Session: use, Scopes: hermesGrants, Requirements: []Requirement{{Group: operators}}},
		"requirement without a condition":            {Session: use, Scopes: hermesGrants, Requirements: []Requirement{{Capabilities: use}}},
		"owner-only requirement, no lookup":          {Session: use | operate, Scopes: hermesGrants, Requirements: []Requirement{{Capabilities: operate, OwnerOnly: true}}},
		"requirement on a capability nothing offers": {Session: read, Scopes: []ScopeGrant{{Scope: "hermes.read", Capabilities: read}}, Requirements: []Requirement{{Capabilities: operate, Group: operators}}},
		"session capability no grant supplies":       {Session: use | operate, Scopes: []ScopeGrant{{Scope: "hermes.use", Capabilities: use}}},
		"an invalid grant after a valid one":         {Session: use, Scopes: []ScopeGrant{{Scope: "hermes.read", Capabilities: read}, {Scope: ""}}, IsOwner: always},
	} {
		t.Run(name, func(t *testing.T) {
			if binding, err := Bind(nil, admission, principalOf, BindOptions{}); !errors.Is(err, ErrConfig) || binding != nil {
				t.Fatalf("Bind: expected ErrConfig and no Binding, got %v", err)
			}
			if _, err := admission.Admit(context.Background(), session(ownerSubject, operators)); !errors.Is(err, ErrConfig) {
				t.Fatalf("Admit: expected ErrConfig, got %v", err)
			}
		})
	}
}

func TestBindAcceptsAValidAdmission(t *testing.T) {
	for name, admission := range map[string]Admission{
		"hermes":                    hermesAdmission(&ownerRecords{}),
		"session within its grants": {Session: use, Scopes: []ScopeGrant{{Scope: "hermes.use", Capabilities: use}}},
		"scopes only":               {Scopes: []ScopeGrant{{Scope: "hermes.read", Capabilities: read}}},
	} {
		if _, err := Bind(nil, admission, principalOf, BindOptions{}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
}
