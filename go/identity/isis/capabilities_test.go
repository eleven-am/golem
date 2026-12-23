package isis

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/eleven-am/golem/go/identity/isis/capability"
	sdk "github.com/eleven-am/isis-sdk/go"
	"github.com/eleven-am/isis-sdk/go/isistest"
)

func sessionCaller(subject string, groups ...string) sdk.Caller {
	return sdk.Caller{Subject: subject, Kind: sdk.SubjectUser, Credential: sdk.CredentialSession, ClientID: "web", Scopes: hermesEntitlement, Groups: groups, GroupsStated: true}
}

func tokenRequest(fake *isistest.Server, subject string, scopes []string, groups ...string) *http.Request {
	caller := sdk.Caller{Subject: subject, Kind: sdk.SubjectUser, Credential: sdk.CredentialOAuth, ClientID: "cli", Scopes: scopes, Groups: groups}
	request := httptest.NewRequest(http.MethodPost, resourceURI+"/graphql", nil)
	request.Header.Set("Authorization", "Bearer "+fake.AccessToken(isistest.AccessToken{Resource: resourceURI, Caller: caller}))
	return request
}

func TestGateSessionOfAnOwnerInTheOperatorGroupKeepsOperate(t *testing.T) {
	fake := isistest.NewServer(t)
	records := &ownerRecords{owners: []string{ownerSubject}}
	binding := mustBind(t, openAuthenticator(t, fake, ModeGate, appOrigin), hermesAdmission(records), principalOf, BindOptions{})

	recorder, seen := serve(binding, gateRequest(fake.AssertionFor(appOrigin, sessionCaller(ownerSubject, operators)), false))

	if recorder.Code != http.StatusOK || !seen.found {
		t.Fatalf("status %d, principal found %v", recorder.Code, seen.found)
	}
	if seen.principal.capabilities != use|operate {
		t.Fatalf("an owner's browser session in the operator group holds %b, want use and operate %b", seen.principal.capabilities, use|operate)
	}
}

func TestGateSessionsWithoutOwnershipOrTheOperatorGroupGetUseOnly(t *testing.T) {
	fake := isistest.NewServer(t)
	authenticator := openAuthenticator(t, fake, ModeGate, appOrigin)

	for _, test := range []struct {
		name         string
		caller       sdk.Caller
		ownerLookups int
	}{
		{name: "an operator who is not the owner", caller: sessionCaller(guestSubject, operators), ownerLookups: 1},
		{name: "an owner outside the operator group", caller: sessionCaller(ownerSubject, "members")},
		{name: "an owner whose groups are unstated", caller: sdk.Caller{Subject: ownerSubject, Kind: sdk.SubjectUser, Credential: sdk.CredentialSession, ClientID: "web", Scopes: hermesEntitlement}},
	} {
		t.Run(test.name, func(t *testing.T) {
			records := &ownerRecords{owners: []string{ownerSubject}}
			binding := mustBind(t, authenticator, hermesAdmission(records), principalOf, BindOptions{})

			recorder, seen := serve(binding, gateRequest(fake.AssertionFor(appOrigin, test.caller), false))

			if recorder.Code != http.StatusOK || seen.principal.capabilities != use {
				t.Fatalf("status %d, capabilities %b, want use only", recorder.Code, seen.principal.capabilities)
			}
			if records.calls != test.ownerLookups {
				t.Fatalf("IsOwner was called %d times, want %d", records.calls, test.ownerLookups)
			}
		})
	}
}

func TestResourceTokensGetTheCapabilitiesOfTheirScopes(t *testing.T) {
	fake := isistest.NewServer(t)
	authenticator := openAuthenticator(t, fake, ModeResource, resourceURI)

	for _, test := range []struct {
		name         string
		subject      string
		scopes       []string
		status       int
		capabilities capability.Set
		challenge    string
	}{
		{name: "an owner's operate token gets operate alone", subject: ownerSubject, scopes: []string{"hermes.operate"}, status: http.StatusOK, capabilities: operate},
		{name: "an operate token of a caller who is not the owner is forbidden", subject: guestSubject, scopes: []string{"hermes.operate"}, status: http.StatusForbidden},
		{name: "a read token gets read", subject: guestSubject, scopes: []string{"hermes.read"}, status: http.StatusOK, capabilities: read},
		{name: "a use token gets use", subject: guestSubject, scopes: []string{"hermes.use"}, status: http.StatusOK, capabilities: use},
		{name: "two scopes give the union", subject: guestSubject, scopes: []string{"hermes.read", "hermes.use"}, status: http.StatusOK, capabilities: read | use},
		{name: "an unmapped scope is forbidden with the granted scopes", subject: ownerSubject, scopes: []string{"other.scope"}, status: http.StatusForbidden, challenge: `Bearer error="insufficient_scope", scope="hermes.read hermes.use hermes.operate", resource_metadata="https://api.example.com/.well-known/oauth-protected-resource/v1"`},
	} {
		t.Run(test.name, func(t *testing.T) {
			records := &ownerRecords{owners: []string{ownerSubject}}
			binding := mustBind(t, authenticator, hermesAdmission(records), principalOf, BindOptions{})

			recorder, seen := serve(binding, tokenRequest(fake, test.subject, test.scopes, operators))

			if recorder.Code != test.status || seen.called != (test.status == http.StatusOK) {
				t.Fatalf("status %d, next called %v, want status %d", recorder.Code, seen.called, test.status)
			}
			if seen.principal.capabilities != test.capabilities {
				t.Fatalf("capabilities %b, want %b", seen.principal.capabilities, test.capabilities)
			}
			if challenge := recorder.Header().Get("WWW-Authenticate"); challenge != test.challenge {
				t.Fatalf("challenge %q, want %q", challenge, test.challenge)
			}
		})
	}
}

func TestOwnerLookupFailuresMapToForbiddenAndInternalError(t *testing.T) {
	fake := isistest.NewServer(t)
	authenticator := openAuthenticator(t, fake, ModeGate, appOrigin)
	failure := errors.New("database down")

	for _, test := range []struct {
		name     string
		err      error
		status   int
		reported bool
	}{
		{name: "a failure wrapping ErrDenied is forbidden", err: fmt.Errorf("%w: suspended", ErrDenied), status: http.StatusForbidden},
		{name: "any other failure is an internal error", err: failure, status: http.StatusInternalServerError, reported: true},
		{name: "a failure wrapping ErrRejected is not a rejected credential", err: errors.Join(ErrRejected, failure), status: http.StatusInternalServerError, reported: true},
		{name: "a failure wrapping ErrUnavailable is not an unreachable issuer", err: errors.Join(ErrUnavailable, failure), status: http.StatusInternalServerError, reported: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var reported []error
			options := BindOptions{ReportError: func(_ *http.Request, err error) { reported = append(reported, err) }}
			binding := mustBind(t, authenticator, hermesAdmission(&ownerRecords{err: test.err}), principalOf, options)

			recorder, seen := serve(binding, gateRequest(fake.AssertionFor(appOrigin, sessionCaller(ownerSubject, operators)), false))

			if recorder.Code != test.status || seen.called {
				t.Fatalf("status %d, next called %v, want status %d", recorder.Code, seen.called, test.status)
			}
			if test.reported && (len(reported) != 1 || !errors.Is(reported[0], failure)) {
				t.Fatalf("the failure should be reported once, got %v", reported)
			}
			if !test.reported && len(reported) != 0 {
				t.Fatalf("a refusal should not be reported, got %v", reported)
			}
		})
	}
}

func TestResourceDenialsThatMoreScopesCannotCureCarryNoChallenge(t *testing.T) {
	fake := isistest.NewServer(t)
	authenticator := openAuthenticator(t, fake, ModeResource, resourceURI)
	admission := Admission{RequiredGroup: operators, Scopes: []ScopeGrant{{Scope: "hermes.read", Capabilities: read}}}
	binding := mustBind(t, authenticator, admission, principalOf, BindOptions{})
	machine := sdk.Caller{Subject: "svc", Kind: sdk.SubjectService, Credential: sdk.CredentialOAuth, ClientID: "svc", Scopes: []string{"hermes.read"}, Groups: []string{operators}}
	machineRequest := httptest.NewRequest(http.MethodPost, resourceURI+"/graphql", nil)
	machineRequest.Header.Set("Authorization", "Bearer "+fake.AccessToken(isistest.AccessToken{Resource: resourceURI, Caller: machine}))

	for name, request := range map[string]*http.Request{
		"a machine without AllowMachines": machineRequest,
		"a caller outside RequiredGroup":  tokenRequest(fake, guestSubject, []string{"hermes.read"}),
	} {
		recorder, seen := serve(binding, request)
		if challenges := recorder.Header().Values("WWW-Authenticate"); recorder.Code != http.StatusForbidden || seen.called || len(challenges) != 0 {
			t.Fatalf("%s: status %d, next called %v, challenges %q, want 403 without a challenge", name, recorder.Code, seen.called, challenges)
		}
	}
}
