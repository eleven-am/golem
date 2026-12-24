package isis

import (
	"context"
	"net/http"
	"testing"
	"time"

	sdk "github.com/eleven-am/isis-sdk/go"
	"github.com/eleven-am/isis-sdk/go/isistest"
)

const serviceOwner = "user-owner"

func ownedService() sdk.Caller {
	return sdk.Caller{
		Subject:    "svc-deploy",
		Kind:       sdk.SubjectService,
		Credential: sdk.CredentialOAuth,
		ClientID:   "deploy",
		Scopes:     []string{"hermes.operate"},
		Service:    &sdk.Service{Name: "Deploy", Slug: "deploy", OwnerID: serviceOwner},
		Actor:      "user-delegate",
	}
}

func TestIdentityCarriesTheVerifiedSDKCaller(t *testing.T) {
	fake := isistest.NewServer(t)
	authenticator := openAuthenticator(t, fake, ModeResource, resourceURI)
	authenticated := time.Now().Add(-time.Minute).Truncate(time.Second)
	token := fake.AccessToken(isistest.AccessToken{Resource: resourceURI, Caller: ownedService(), AuthTime: authenticated, ACR: "phr"})

	identity, err := authenticator.Authenticate(bearer(token))
	if err != nil {
		t.Fatal(err)
	}
	caller := identity.Caller
	if caller.Service == nil || caller.Service.Slug != "deploy" || caller.Service.OwnerID != serviceOwner {
		t.Fatalf("service %+v, want the slug and owner isis stated", caller.Service)
	}
	if caller.Actor != "user-delegate" || caller.ACR != "phr" || !caller.AuthTime.Equal(authenticated) || identity.AuditID() != fake.URL()+"#svc-deploy" {
		t.Fatalf("caller %+v, want the actor, ACR, auth time and subject isis stated", caller)
	}
}

func TestOwnerOnlyAdmitsAServiceAccountThroughItsOwner(t *testing.T) {
	fake := isistest.NewServer(t)
	authenticator := openAuthenticator(t, fake, ModeResource, resourceURI)
	admission := Admission{
		AllowMachines: true,
		Scopes:        hermesGrants,
		Requirements:  []Requirement{{Capabilities: operate, OwnerOnly: true}},
		IsOwner: func(_ context.Context, identity Identity) (bool, error) {
			return identity.Caller.Service != nil && identity.Caller.Service.OwnerID == serviceOwner, nil
		},
	}
	binding := mustBind(t, authenticator, admission, principalOf, BindOptions{})
	token := fake.AccessToken(isistest.AccessToken{Resource: resourceURI, Caller: ownedService()})

	recorder, seen := serve(binding, bearer(token))
	if recorder.Code != http.StatusOK || seen.principal.capabilities != operate {
		t.Fatalf("status %d, principal %+v, want operate for a service its owner runs", recorder.Code, seen.principal)
	}
}

func TestIdentityPictureIsThePersonsPictureAndEmptyForAMachine(t *testing.T) {
	fake := isistest.NewServer(t)
	gate := openAuthenticator(t, fake, ModeGate, appOrigin)
	resource := openAuthenticator(t, fake, ModeResource, resourceURI)
	const picture = "https://issuer.example/pictures/1"
	withPicture := person()
	withPicture.Person.Picture = picture
	withoutPicture := person()

	for _, test := range []struct {
		name         string
		authenticate func() (Identity, error)
		want         string
	}{
		{name: "a session carrying a picture claim", authenticate: func() (Identity, error) {
			return gate.Authenticate(gateRequest(fake.AssertionFor(appOrigin, withPicture), false))
		}, want: picture},
		{name: "a session without a picture claim", authenticate: func() (Identity, error) {
			return gate.Authenticate(gateRequest(fake.AssertionFor(appOrigin, withoutPicture), false))
		}},
		{name: "a resource token carrying a picture claim", authenticate: func() (Identity, error) {
			return resource.Authenticate(bearer(fake.AccessToken(isistest.AccessToken{Resource: resourceURI, Caller: withPicture})))
		}, want: picture},
		{name: "a machine caller", authenticate: func() (Identity, error) {
			return resource.Authenticate(bearer(fake.AccessToken(isistest.AccessToken{Resource: resourceURI, Caller: ownedService()})))
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			identity, err := test.authenticate()
			if err != nil {
				t.Fatal(err)
			}
			if identity.Picture != test.want {
				t.Fatalf("picture %q, want %q", identity.Picture, test.want)
			}
		})
	}
}
