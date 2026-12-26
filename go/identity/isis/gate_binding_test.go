package isis

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"

	"github.com/eleven-am/isis-sdk/go/isistest"
)

type failingReplayStore struct{}

func (failingReplayStore) Remember(context.Context, string, time.Time) (bool, error) {
	return false, errors.New("replay store offline")
}

func assertionBoundRequest(fake *isistest.Server, requestMethod, requestPath, boundMethod, boundURL string) *http.Request {
	request := httptest.NewRequest(requestMethod, appOrigin+requestPath, nil)
	request.RemoteAddr = proxyAddress
	request.Header.Set("X-Isis-Assertion", fake.AssertionBoundTo(appOrigin, person(), boundMethod, boundURL))
	return request
}

func TestGateAdmitsAnAssertionBoundToTheRequestMethodAndURL(t *testing.T) {
	fake := isistest.NewServer(t)
	binding := bindForTest(t, openAuthenticator(t, fake, ModeGate, appOrigin), BindOptions{})

	recorder, seen := serve(binding, assertionBoundRequest(fake, http.MethodPost, "/graphql", http.MethodPost, appOrigin+"/graphql"))

	if recorder.Code != http.StatusOK || !seen.called || !seen.found {
		t.Fatalf("status %d, next called %v, principal found %v, want 200 and a principal", recorder.Code, seen.called, seen.found)
	}
}

func TestGateRefusesAnAssertionBoundToAnotherMethod(t *testing.T) {
	fake := isistest.NewServer(t)
	authenticator := openAuthenticator(t, fake, ModeGate, appOrigin)
	binding := bindForTest(t, authenticator, BindOptions{})

	if _, err := authenticator.Authenticate(assertionBoundRequest(fake, http.MethodPost, "/graphql", http.MethodGet, appOrigin+"/graphql")); !errors.Is(err, ErrRejected) {
		t.Fatalf("error %v, want ErrRejected", err)
	}
	recorder, seen := serve(binding, assertionBoundRequest(fake, http.MethodPost, "/graphql", http.MethodGet, appOrigin+"/graphql"))
	if recorder.Code != http.StatusUnauthorized || seen.called {
		t.Fatalf("status %d, next called %v, want 401", recorder.Code, seen.called)
	}
}

func TestGateRefusesAnAssertionBoundToAnotherPath(t *testing.T) {
	fake := isistest.NewServer(t)
	authenticator := openAuthenticator(t, fake, ModeGate, appOrigin)
	binding := bindForTest(t, authenticator, BindOptions{})

	if _, err := authenticator.Authenticate(assertionBoundRequest(fake, http.MethodGet, "/graphql", http.MethodGet, appOrigin+"/admin")); !errors.Is(err, ErrRejected) {
		t.Fatalf("error %v, want ErrRejected", err)
	}
	recorder, seen := serve(binding, assertionBoundRequest(fake, http.MethodGet, "/graphql", http.MethodGet, appOrigin+"/admin"))
	if recorder.Code != http.StatusUnauthorized || seen.called {
		t.Fatalf("status %d, next called %v, want 401", recorder.Code, seen.called)
	}
}

func TestGateAdmitsAnAssertionOnceAndRefusesItsReplay(t *testing.T) {
	fake := isistest.NewServer(t)
	binding := bindForTest(t, openAuthenticator(t, fake, ModeGate, appOrigin), BindOptions{})
	assertion := fake.AssertionBoundTo(appOrigin, person(), http.MethodGet, appOrigin+"/graphql")
	present := func() (*httptest.ResponseRecorder, observed) {
		return serve(binding, gateRequest(assertion, false))
	}

	first, firstSeen := present()
	second, secondSeen := present()

	if first.Code != http.StatusOK || !firstSeen.called {
		t.Fatalf("first presentation: status %d, next called %v, want 200", first.Code, firstSeen.called)
	}
	if second.Code != http.StatusUnauthorized || secondSeen.called {
		t.Fatalf("second presentation: status %d, next called %v, want 401", second.Code, secondSeen.called)
	}
}

func TestGateRefusesAnAssertionMintedForTheOriginRootOnAnotherPath(t *testing.T) {
	fake := isistest.NewServer(t)
	authenticator := openAuthenticator(t, fake, ModeGate, appOrigin)
	binding := bindForTest(t, authenticator, BindOptions{})

	recorder, seen := serve(binding, gateRequest(fake.AssertionFor(appOrigin, person()), false))

	if recorder.Code != http.StatusUnauthorized || seen.called {
		t.Fatalf("unbound assertion: status %d, next called %v, want 401", recorder.Code, seen.called)
	}
}

func TestGateRefusesWithUnavailableWhenTheReplayStoreCannotRecord(t *testing.T) {
	fake := isistest.NewServer(t)
	authenticator := openAuthenticator(t, fake, ModeGate, appOrigin, func(config *Config) { config.ReplayStore = failingReplayStore{} })
	binding := bindForTest(t, authenticator, BindOptions{})
	assertion := fake.AssertionBoundTo(appOrigin, person(), http.MethodGet, appOrigin+"/graphql")

	if _, err := authenticator.Authenticate(gateRequest(assertion, false)); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("error %v, want ErrUnavailable", err)
	}
	recorder, seen := serve(binding, gateRequest(fake.AssertionBoundTo(appOrigin, person(), http.MethodGet, appOrigin+"/graphql"), false))
	if recorder.Code != http.StatusServiceUnavailable || seen.called {
		t.Fatalf("status %d, next called %v, want 503", recorder.Code, seen.called)
	}
}

func TestOpenAcceptsAReplayStoreInGateMode(t *testing.T) {
	fake := isistest.NewServer(t)
	config := Config{Issuer: fake.URL(), Mode: ModeGate, Audience: appOrigin, TrustedProxies: []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")}, HTTPClient: fake.HTTPClient(), AllowInsecureIssuer: true, ReplayStore: failingReplayStore{}}

	if _, err := Open(context.Background(), config); err != nil {
		t.Fatalf("ReplayStore in ModeGate: %v, want it accepted", err)
	}
}

func TestGateBehindStripPrefixVerifiesTheOriginalRequestPath(t *testing.T) {
	fake := isistest.NewServer(t)
	binding := bindForTest(t, openAuthenticator(t, fake, ModeGate, appOrigin), BindOptions{})
	var strippedPath string
	handler := http.StripPrefix("/app", binding.Middleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { strippedPath = r.URL.Path })))

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, assertionBoundRequest(fake, http.MethodGet, "/app/x", http.MethodGet, appOrigin+"/app/x"))

	if recorder.Code != http.StatusOK || strippedPath != "/x" {
		t.Fatalf("status %d, next saw path %q, want 200 and /x", recorder.Code, strippedPath)
	}
}
