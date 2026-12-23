package isis

import (
	"net/http"
	"testing"

	"github.com/eleven-am/golem/go/identity/isis/capability"
	sdk "github.com/eleven-am/isis-sdk/go"
	"github.com/eleven-am/isis-sdk/go/isistest"
)

func entitledSession(subject string, entitlement []string, groups ...string) sdk.Caller {
	caller := sessionCaller(subject, groups...)
	caller.Scopes = entitlement
	return caller
}

func TestGateSessionIsOfferedSessionWithinItsEntitlement(t *testing.T) {
	fake := isistest.NewServer(t)
	authenticator := openAuthenticator(t, fake, ModeGate, appOrigin)

	for _, test := range []struct {
		name         string
		entitlement  []string
		status       int
		capabilities capability.Set
	}{
		{name: "an owner operator entitled to use and operate gets both", entitlement: []string{"hermes.operate", "hermes.use"}, status: http.StatusOK, capabilities: use | operate},
		{name: "an entitlement without hermes.operate gives no operate", entitlement: []string{"hermes.use"}, status: http.StatusOK, capabilities: use},
		{name: "an entitlement to read alone offers none of Session", entitlement: []string{"hermes.read"}, status: http.StatusForbidden},
		{name: "no entitlement offers nothing", status: http.StatusForbidden},
	} {
		t.Run(test.name, func(t *testing.T) {
			records := &ownerRecords{owners: []string{ownerSubject}}
			binding := mustBind(t, authenticator, hermesAdmission(records), principalOf, BindOptions{})

			recorder, seen := serve(binding, gateRequest(fake.AssertionFor(appOrigin, entitledSession(ownerSubject, test.entitlement, operators)), false))

			if recorder.Code != test.status || seen.principal.capabilities != test.capabilities {
				t.Fatalf("status %d, capabilities %b, want status %d and %b", recorder.Code, seen.principal.capabilities, test.status, test.capabilities)
			}
		})
	}
}

func TestGateKeyAndTokenAssertionsAreOfferedTheirScopesNeverSession(t *testing.T) {
	fake := isistest.NewServer(t)
	authenticator := openAuthenticator(t, fake, ModeGate, appOrigin)

	for _, credential := range []sdk.Credential{sdk.CredentialUserKey, sdk.CredentialOAuth} {
		t.Run(string(credential), func(t *testing.T) {
			caller := entitledSession(ownerSubject, []string{"hermes.read"}, operators)
			caller.Credential = credential
			records := &ownerRecords{owners: []string{ownerSubject}}
			binding := mustBind(t, authenticator, hermesAdmission(records), principalOf, BindOptions{})

			recorder, seen := serve(binding, gateRequest(fake.AssertionFor(appOrigin, caller), false))

			if recorder.Code != http.StatusOK || seen.principal.capabilities != read {
				t.Fatalf("status %d, capabilities %b, want status 200 and only the hermes.read grant %b", recorder.Code, seen.principal.capabilities, read)
			}
		})
	}
}
