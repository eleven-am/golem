package isis

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"

	sdk "github.com/eleven-am/isis-sdk/go"
	"github.com/eleven-am/isis-sdk/go/isistest"
)

func prefixedRequest(fake *isistest.Server, requestPath, boundURL string, headers map[string]string) *http.Request {
	request := httptest.NewRequest(http.MethodGet, appOrigin+requestPath, nil)
	request.RemoteAddr = proxyAddress
	request.Header.Set("X-Isis-Assertion", fake.AssertionBoundTo(appOrigin, person(), http.MethodGet, boundURL))
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	return request
}

func openWithPrefix(t *testing.T, fake *isistest.Server, prefix string) *Binding[principal] {
	t.Helper()
	return bindForTest(t, openAuthenticator(t, fake, ModeGate, appOrigin, func(config *Config) { config.PublicPathPrefix = prefix }), BindOptions{})
}

func TestGateRefusesAnAssertionMissingARequiredClaim(t *testing.T) {
	for _, missing := range []string{"jti", "htm", "htu"} {
		t.Run(missing, func(t *testing.T) {
			fake := isistest.NewServer(t)
			authenticator := openAuthenticator(t, fake, ModeGate, appOrigin)
			binding := bindForTest(t, authenticator, BindOptions{})

			identity, err := authenticator.Authenticate(gateRequest(sessionAssertionWithout(fake, missing), false))
			if !errors.Is(err, ErrRejected) || !errors.Is(err, sdk.ErrMalformed) || identity.Caller.Subject != "" {
				t.Fatalf("identity %+v, error %v, want ErrRejected wrapping ErrMalformed and no caller", identity, err)
			}
			recorder, seen := serve(binding, gateRequest(sessionAssertionWithout(fake, missing), false))
			if recorder.Code != http.StatusUnauthorized || seen.called {
				t.Fatalf("status %d, next called %v, want 401", recorder.Code, seen.called)
			}
		})
	}
}

func sessionAssertionWithout(fake *isistest.Server, claim string) string {
	claims := sessionClaims(fake, nil)
	delete(claims, claim)
	return fake.Sign(isistest.TypeAssertion, claims)
}

func TestOpenBoundsLeewayAtMaxLeeway(t *testing.T) {
	fake := isistest.NewServer(t)
	config := func(leeway time.Duration) Config {
		return Config{Issuer: fake.URL(), Mode: ModeGate, Audience: appOrigin, TrustedProxies: []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")}, HTTPClient: fake.HTTPClient(), AllowInsecureIssuer: true, Leeway: leeway}
	}

	if _, err := Open(context.Background(), config(MaxLeeway+time.Second)); !errors.Is(err, ErrConfig) {
		t.Fatalf("Leeway %s: error %v, want ErrConfig", MaxLeeway+time.Second, err)
	}
	if _, err := Open(context.Background(), config(MaxLeeway)); err != nil {
		t.Fatalf("Leeway %s: %v, want it accepted", MaxLeeway, err)
	}
}

func TestGatePublicPathPrefixBindsTheAssertionToThePrefixedURL(t *testing.T) {
	tests := []struct {
		name    string
		path    string
		bound   string
		headers map[string]string
		status  int
	}{
		{name: "prefixed path", path: "/x", bound: appOrigin + "/api/x", status: http.StatusOK},
		{name: "wrong prefix", path: "/x", bound: appOrigin + "/other/x", status: http.StatusUnauthorized},
		{name: "unprefixed binding", path: "/x", bound: appOrigin + "/x", status: http.StatusUnauthorized},
		{name: "dot segment", path: "/../x", bound: appOrigin + "/api/x", status: http.StatusUnauthorized},
		{name: "root maps to prefix", path: "/", bound: appOrigin + "/api", status: http.StatusOK},
		{name: "forwarded prefix ignored", path: "/x", bound: appOrigin + "/api/x", headers: map[string]string{"X-Forwarded-Prefix": "/other"}, status: http.StatusOK},
		{name: "forwarded prefix cannot select the binding", path: "/x", bound: appOrigin + "/other/x", headers: map[string]string{"X-Forwarded-Prefix": "/other"}, status: http.StatusUnauthorized},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fake := isistest.NewServer(t)
			binding := openWithPrefix(t, fake, "/api")

			recorder, seen := serve(binding, prefixedRequest(fake, test.path, test.bound, test.headers))

			if recorder.Code != test.status || seen.called != (test.status == http.StatusOK) {
				t.Fatalf("status %d, next called %v, want %d", recorder.Code, seen.called, test.status)
			}
		})
	}
}

func TestOpenRefusesAPublicPathPrefixItCannotUse(t *testing.T) {
	fake := isistest.NewServer(t)
	for name, test := range map[string]struct {
		mode   Mode
		prefix string
	}{
		"resource mode":    {mode: ModeResource, prefix: "/api"},
		"no leading slash": {mode: ModeGate, prefix: "api"},
		"trailing slash":   {mode: ModeGate, prefix: "/api/"},
		"dot segment":      {mode: ModeGate, prefix: "/a/../b"},
	} {
		t.Run(name, func(t *testing.T) {
			config := Config{Issuer: fake.URL(), Mode: test.mode, Audience: appOrigin, HTTPClient: fake.HTTPClient(), AllowInsecureIssuer: true, PublicPathPrefix: test.prefix}
			if test.mode == ModeGate {
				config.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")}
			}

			if _, err := Open(context.Background(), config); !errors.Is(err, ErrConfig) {
				t.Fatalf("PublicPathPrefix %q: error %v, want ErrConfig", test.prefix, err)
			}
		})
	}
}
