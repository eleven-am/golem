package isis

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/eleven-am/golem/go/identity/isis/capability"
	sdk "github.com/eleven-am/isis-sdk/go"
)

const (
	use capability.Set = 1 << iota
	read
	operate
)

const (
	operators    = "hermes-operators"
	ownerSubject = "owner-1"
	guestSubject = "guest-1"
)

type ownerRecords struct {
	owners []string
	err    error
	calls  int
}

func (records *ownerRecords) isOwner(_ context.Context, identity Identity) (bool, error) {
	records.calls++
	if records.err != nil {
		return false, records.err
	}
	return slices.Contains(records.owners, identity.Caller.Subject), nil
}

var hermesGrants = []ScopeGrant{
	{Scope: "hermes.read", Capabilities: read},
	{Scope: "hermes.use", Capabilities: use},
	{Scope: "hermes.operate", Capabilities: operate},
}

var hermesEntitlement = []string{"hermes.operate", "hermes.read", "hermes.use"}

func hermesAdmission(records *ownerRecords) Admission {
	return Admission{
		Session:      use | operate,
		Scopes:       hermesGrants,
		Requirements: []Requirement{{Capabilities: operate, Group: operators, OwnerOnly: true}},
		IsOwner:      records.isOwner,
	}
}

func session(subject string, groups ...string) Identity {
	return Identity{Session: true, Caller: sdk.Caller{Subject: subject, Scopes: hermesEntitlement, Groups: groups, GroupsStated: true}}
}

func token(subject string, scopes []string, groups ...string) Identity {
	return Identity{Caller: sdk.Caller{Subject: subject, Scopes: scopes, Groups: groups, GroupsStated: true}}
}

func TestAdmitGrantsHermesCapabilities(t *testing.T) {
	for _, test := range []struct {
		name         string
		identity     Identity
		capabilities capability.Set
		denied       bool
		ownerLookups int
	}{
		{name: "rule 1: an owner's session in the operator group gets use and operate", identity: session(ownerSubject, operators), capabilities: use | operate, ownerLookups: 1},
		{name: "rule 2: an operator who is not the owner gets use", identity: session(guestSubject, operators), capabilities: use, ownerLookups: 1},
		{name: "rule 2: an owner outside the operator group gets use without an owner lookup", identity: session(ownerSubject, "members"), capabilities: use},
		{name: "rule 2: an owner whose groups are unstated gets use without an owner lookup", identity: Identity{Session: true, Caller: sdk.Caller{Subject: ownerSubject, Scopes: hermesEntitlement}}, capabilities: use},
		{name: "rule 3: an owner's operate token gets operate alone", identity: token(ownerSubject, []string{"hermes.operate"}, operators), capabilities: operate, ownerLookups: 1},
		{name: "rule 3: an operate token of an operator who is not the owner is refused", identity: token(guestSubject, []string{"hermes.operate"}, operators), denied: true, ownerLookups: 1},
		{name: "rule 3: an owner's operate token outside the operator group is refused without an owner lookup", identity: token(ownerSubject, []string{"hermes.operate"}), denied: true},
		{name: "rule 4: a read token gets read", identity: token(guestSubject, []string{"hermes.read"}), capabilities: read},
		{name: "rule 4: a use token gets use", identity: token(guestSubject, []string{"hermes.use"}), capabilities: use},
		{name: "rule 4: two scopes give the union", identity: token(guestSubject, []string{"hermes.read", "hermes.use"}), capabilities: read | use},
		{name: "rule 4: a failed requirement leaves the other scopes' capabilities", identity: token(guestSubject, []string{"hermes.read", "hermes.operate"}, operators), capabilities: read, ownerLookups: 1},
		{name: "rule 4: an unmapped scope is refused", identity: token(ownerSubject, []string{"other.scope"}, operators), denied: true},
		{name: "a token is not offered the session capabilities", identity: token(ownerSubject, nil, operators), denied: true},
		{name: "a session entitled only to read is offered none of Session", identity: Identity{Session: true, Caller: sdk.Caller{Subject: guestSubject, Scopes: []string{"hermes.read"}, GroupsStated: true}}, denied: true},
		{name: "a session's entitlement bounds Session", identity: Identity{Session: true, Caller: sdk.Caller{Subject: ownerSubject, Scopes: []string{"hermes.use"}, Groups: []string{operators}, GroupsStated: true}}, capabilities: use},
	} {
		t.Run(test.name, func(t *testing.T) {
			records := &ownerRecords{owners: []string{ownerSubject}}
			decision, err := hermesAdmission(records).Admit(context.Background(), test.identity)
			if records.calls != test.ownerLookups {
				t.Fatalf("IsOwner was called %d times, want %d", records.calls, test.ownerLookups)
			}
			if test.denied {
				if !errors.Is(err, ErrDenied) {
					t.Fatalf("expected ErrDenied, got decision %+v and error %v", decision, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !decision.Authenticated || decision.Identity.Caller.Subject != test.identity.Caller.Subject || decision.Capabilities != test.capabilities {
				t.Fatalf("decision %+v, want capabilities %b", decision, test.capabilities)
			}
		})
	}
}

func TestAdmitRefusesMachinesAndCallersOutsideTheRequiredGroup(t *testing.T) {
	members := Admission{RequiredGroup: "members", Session: use, Scopes: hermesGrants}
	machines := Admission{AllowMachines: true, Scopes: []ScopeGrant{{Scope: "hermes.use", Capabilities: use}}}
	machine := Identity{Machine: true, Caller: sdk.Caller{Subject: "svc-1", Scopes: []string{"hermes.use"}}}

	for _, test := range []struct {
		name      string
		admission Admission
		identity  Identity
		denied    bool
	}{
		{name: "a member of the required group is admitted", admission: members, identity: session(guestSubject, "members")},
		{name: "a caller outside the required group is refused", admission: members, identity: session(guestSubject, "others"), denied: true},
		{name: "unstated groups fail the required group", admission: members, identity: Identity{Session: true, Caller: sdk.Caller{Subject: guestSubject}}, denied: true},
		{name: "a machine is refused by default", admission: Admission{Scopes: machines.Scopes}, identity: machine, denied: true},
		{name: "an admitted machine follows its scopes", admission: machines, identity: machine},
	} {
		t.Run(test.name, func(t *testing.T) {
			decision, err := test.admission.Admit(context.Background(), test.identity)
			if test.denied {
				if !errors.Is(err, ErrDenied) {
					t.Fatalf("expected ErrDenied, got decision %+v and error %v", decision, err)
				}
				return
			}
			if err != nil || decision.Capabilities != use {
				t.Fatalf("decision %+v, error %v", decision, err)
			}
		})
	}
}

func TestAdmitReturnsTheOwnerLookupFailure(t *testing.T) {
	failure := errors.New("database down")
	records := &ownerRecords{err: failure}

	_, err := hermesAdmission(records).Admit(context.Background(), session(ownerSubject, operators))

	if !errors.Is(err, failure) || errors.Is(err, ErrDenied) {
		t.Fatalf("expected the owner lookup failure, got %v", err)
	}
}

func TestAdmitLooksUpOwnershipOnceForSeveralOwnerOnlyRequirements(t *testing.T) {
	records := &ownerRecords{owners: []string{ownerSubject}}
	admission := Admission{
		Session:      use | read | operate,
		Scopes:       hermesGrants,
		Requirements: []Requirement{{Capabilities: operate, OwnerOnly: true}, {Capabilities: read, OwnerOnly: true}},
		IsOwner:      records.isOwner,
	}

	owner, err := admission.Admit(context.Background(), session(ownerSubject))
	if err != nil || owner.Capabilities != use|read|operate || records.calls != 1 {
		t.Fatalf("owner: decision %+v, error %v, %d owner lookups", owner, err, records.calls)
	}
	guest, err := admission.Admit(context.Background(), session(guestSubject))
	if err != nil || guest.Capabilities != use || records.calls != 2 {
		t.Fatalf("guest: decision %+v, error %v, %d owner lookups", guest, err, records.calls)
	}
}

func TestAdmitRequiresEveryRequirementOnACapability(t *testing.T) {
	admission := Admission{
		Session:      use | operate,
		Scopes:       hermesGrants,
		Requirements: []Requirement{{Capabilities: operate, Group: operators}, {Capabilities: operate, Group: "on-call"}},
	}

	for _, test := range []struct {
		name         string
		groups       []string
		capabilities capability.Set
	}{
		{name: "both groups", groups: []string{operators, "on-call"}, capabilities: use | operate},
		{name: "the first group only", groups: []string{operators}, capabilities: use},
		{name: "the second group only", groups: []string{"on-call"}, capabilities: use},
	} {
		t.Run(test.name, func(t *testing.T) {
			decision, err := admission.Admit(context.Background(), session(guestSubject, test.groups...))
			if err != nil || decision.Capabilities != test.capabilities {
				t.Fatalf("decision %+v, error %v, want capabilities %b", decision, err, test.capabilities)
			}
		})
	}
}
