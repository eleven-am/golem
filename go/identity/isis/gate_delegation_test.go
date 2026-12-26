package isis

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"testing"
	"time"

	sdk "github.com/eleven-am/isis-sdk/go"
	"github.com/eleven-am/isis-sdk/go/isistest"
)

func sessionAssertion(fake *isistest.Server, extra map[string]any) string {
	return fake.Sign(isistest.TypeAssertion, sessionClaims(fake, extra))
}

func sessionClaims(fake *isistest.Server, extra map[string]any) map[string]any {
	claims := fake.StandardClaims(appOrigin, time.Minute)
	claims["htm"], claims["htu"] = http.MethodGet, appOrigin+"/graphql"
	for name, value := range map[string]any{"sub": "user-1", "subject_type": "user", "credential": "session", "client_id": "web", "scope": "hermes.use", "groups": []string{"members"}} {
		claims[name] = value
	}
	for name, value := range extra {
		claims[name] = value
	}
	return claims
}

func TestGateLiveConnectionEndsAtTheCredentialExpiryTheAssertionStates(t *testing.T) {
	fake := isistest.NewServer(t)
	binding := bindForTest(t, openAuthenticator(t, fake, ModeGate, appOrigin), BindOptions{})
	expires := time.Now().Add(2 * time.Minute)
	claims := map[string]any{"credential_exp": expires.Unix()}

	live := gateRequest(sessionAssertion(fake, claims), true)
	ordinary := gateRequest(sessionAssertion(fake, claims), false)
	liveRecorder, liveSeen := serve(binding, live)
	_, ordinarySeen := serve(binding, ordinary)

	if liveRecorder.Code != http.StatusOK || liveSeen.deadline.After(expires.Add(DefaultLeeway+time.Second)) || liveSeen.deadline.Before(expires.Add(DefaultLeeway-time.Second)) {
		t.Fatalf("status %d, socket deadline %s outlives the credential expiry %s", liveRecorder.Code, liveSeen.deadline, expires)
	}
	if ordinarySeen.deadline.Before(time.Now().Add(DefaultRequestWindow - time.Minute)) {
		t.Fatalf("deadline %s cuts an ordinary request short at the credential expiry", ordinarySeen.deadline)
	}
}

func TestGateWithoutACredentialExpiryBoundsALiveConnectionBySocketLifetimeOnly(t *testing.T) {
	fake := isistest.NewServer(t)
	binding := bindForTest(t, openAuthenticator(t, fake, ModeGate, appOrigin), BindOptions{})

	_, seen := serve(binding, gateRequest(sessionAssertion(fake, nil), true))

	if seen.deadline.Before(time.Now().Add(DefaultSocketLifetime - time.Minute)) {
		t.Fatalf("deadline %s was bounded by the one-minute assertion", seen.deadline)
	}
}

func TestGateRefusesAMalformedCredentialExpiryAsARejectedCredential(t *testing.T) {
	fake := isistest.NewServer(t)
	authenticator := openAuthenticator(t, fake, ModeGate, appOrigin)
	binding := bindForTest(t, authenticator, BindOptions{})

	for name, value := range map[string]any{"a string": "tomorrow", "null": nil, "out of range": float64(1e15)} {
		assertion := sessionAssertion(fake, map[string]any{"credential_exp": value})

		identity, err := authenticator.Authenticate(gateRequest(assertion, false))
		if !errors.Is(err, ErrRejected) || !errors.Is(err, sdk.ErrMalformed) || identity.Caller.Subject != "" {
			t.Fatalf("%s: identity %+v, error %v, want ErrRejected wrapping ErrMalformed and no caller", name, identity, err)
		}
		recorder, seen := serve(binding, gateRequest(assertion, false))
		if recorder.Code != http.StatusUnauthorized || seen.called {
			t.Fatalf("%s: status %d, next called %v, want 401", name, recorder.Code, seen.called)
		}
	}
}

func TestGateRefusalsFromTheSDKAreRejectedCredentialsWithNoCaller(t *testing.T) {
	fake := isistest.NewServer(t)
	authenticator := openAuthenticator(t, fake, ModeGate, appOrigin)

	untrusted := gateRequest(graphqlAssertion(fake, person()), false)
	untrusted.RemoteAddr = "203.0.113.5:4000"
	foreign := gateRequest(graphqlAssertion(fake, person()), false)
	foreign.Header.Set("Origin", "https://evil.example.com")

	for name, test := range map[string]struct {
		request *http.Request
		cause   error
	}{
		"untrusted peer": {untrusted, sdk.ErrUntrustedSource},
		"foreign origin": {foreign, sdk.ErrCrossOrigin},
	} {
		identity, err := authenticator.Authenticate(test.request)
		if !errors.Is(err, ErrRejected) || !errors.Is(err, test.cause) || identity.Caller.Subject != "" {
			t.Fatalf("%s: identity %+v, error %v, want ErrRejected wrapping %v and no caller", name, identity, err, test.cause)
		}
	}
}

func TestGateReadsTheNetworkPeerNeverForwardingHeaders(t *testing.T) {
	fake := isistest.NewServer(t)
	authenticator := openAuthenticator(t, fake, ModeGate, appOrigin)
	request := gateRequest(graphqlAssertion(fake, person()), false)
	request.RemoteAddr = "203.0.113.5:4000"
	request.Header.Set("X-Forwarded-For", "192.0.2.10")

	if _, err := authenticator.Authenticate(request); !errors.Is(err, sdk.ErrUntrustedSource) {
		t.Fatalf("error %v, want ErrUntrustedSource", err)
	}
}

func TestGateWithoutAnAssertionIsNoCredentialFromAnyPeer(t *testing.T) {
	fake := isistest.NewServer(t)
	authenticator := openAuthenticator(t, fake, ModeGate, appOrigin)
	request := gateRequest("", false)
	request.RemoteAddr = "203.0.113.5:4000"

	if _, err := authenticator.Authenticate(request); !errors.Is(err, ErrNoCredential) {
		t.Fatalf("error %v, want ErrNoCredential", err)
	}
}

func TestOpenRefusesGateChecksTheSDKRejects(t *testing.T) {
	fake := isistest.NewServer(t)
	for name, adjust := range map[string]func(*Config){
		"an IPv4-mapped trusted proxy": func(config *Config) {
			config.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("::ffff:192.0.2.0/120")}
		},
		"an origin that is no URL": func(config *Config) { config.Origin = "app.example.com" },
	} {
		config := Config{Issuer: fake.URL(), Mode: ModeGate, Audience: appOrigin, TrustedProxies: []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")}, HTTPClient: fake.HTTPClient(), AllowInsecureIssuer: true}
		adjust(&config)
		if _, err := Open(context.Background(), config); !errors.Is(err, ErrConfig) {
			t.Fatalf("%s: error %v, want ErrConfig", name, err)
		}
	}
}

func TestIdentityHasGroupFollowsTheSDKCaller(t *testing.T) {
	identity := Identity{Caller: sdk.Caller{Groups: []string{"operators"}, GroupsStated: true}}

	if !identity.HasGroup("operators") || identity.HasGroup("members") || (Identity{}).HasGroup("operators") {
		t.Fatalf("HasGroup disagrees with Caller.HasGroup for %+v", identity.Caller)
	}
}

func TestAConfiguredOriginIsCanonicalisedByTheSDK(t *testing.T) {
	config, err := Config{Issuer: "https://isis.example", Mode: ModeGate, Audience: appOrigin, Origin: "HTTPS://App.Example.com:443/", TrustedProxies: []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")}}.normalized()

	if err != nil || config.Origin != sdk.CanonicalOrigin("https://app.example.com") || config.Origin != appOrigin {
		t.Fatalf("origin %q, error %v, want %q", config.Origin, err, appOrigin)
	}
}
