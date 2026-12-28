package isis

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/eleven-am/isis-sdk/go/isistest"
)

func optionalGate(t *testing.T, fake *isistest.Server) *Binding[principal] {
	t.Helper()
	return bindForTest(t, openAuthenticator(t, fake, ModeGate, appOrigin), BindOptions{AllowAnonymous: true})
}

func requireUnauthorized(t *testing.T, binding *Binding[principal], request *http.Request) {
	t.Helper()
	recorder, seen := serve(binding, request)
	if recorder.Code != http.StatusUnauthorized || seen.called {
		t.Fatalf("status %d, next called %v, want 401 without calling next", recorder.Code, seen.called)
	}
}

func TestOptionalGateRefusesIdentityWithoutAssertion(t *testing.T) {
	request := gateRequest("", false)
	request.Header.Set("X-Isis-User-Id", "user-1")
	requireUnauthorized(t, optionalGate(t, isistest.NewServer(t)), request)
}

func TestOptionalGateAllowsAnonymousVaryHint(t *testing.T) {
	request := gateRequest("", false)
	request.Header.Set("X-Isis-Vary", "Cookie")
	recorder, seen := serve(optionalGate(t, isistest.NewServer(t)), request)
	if recorder.Code != http.StatusOK || !seen.found || seen.principal != (principal{}) {
		t.Fatalf("status %d, principal %+v found %v, want anonymous", recorder.Code, seen.principal, seen.found)
	}
}

func TestOptionalGateRefusesInvalidAssertion(t *testing.T) {
	requireUnauthorized(t, optionalGate(t, isistest.NewServer(t)), gateRequest("invalid", false))
}

func TestOptionalGateRefusesExpiredAssertion(t *testing.T) {
	fake := isistest.NewServer(t)
	issued := time.Now().Add(-2 * time.Minute)
	claims := sessionClaims(fake, map[string]any{"iat": issued.Unix(), "nbf": issued.Unix(), "exp": issued.Add(time.Minute).Unix()})
	requireUnauthorized(t, optionalGate(t, fake), gateRequest(fake.Sign(isistest.TypeAssertion, claims), false))
}

func TestOptionalGateRefusesMisboundAssertion(t *testing.T) {
	fake := isistest.NewServer(t)
	request := assertionBoundRequest(fake, http.MethodGet, "/graphql", http.MethodGet, appOrigin+"/other")
	requireUnauthorized(t, optionalGate(t, fake), request)
}

func TestOptionalGateRefusesReplayedAssertion(t *testing.T) {
	fake := isistest.NewServer(t)
	binding := optionalGate(t, fake)
	assertion := graphqlAssertion(fake, person())
	recorder, seen := serve(binding, gateRequest(assertion, false))
	if recorder.Code != http.StatusOK || !seen.principal.authenticated || seen.principal.subject != person().Subject {
		t.Fatalf("first request status %d, principal %+v, want authenticated", recorder.Code, seen.principal)
	}
	requireUnauthorized(t, binding, gateRequest(assertion, false))
}

func TestOptionalGateAddsVaryBeforeHandler(t *testing.T) {
	binding := optionalGate(t, isistest.NewServer(t))
	recorder := httptest.NewRecorder()
	recorder.Header().Add("Vary", "Origin")
	handler := binding.Middleware(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		if writer != recorder {
			t.Fatal("middleware replaced the upgrade writer")
		}
		if got := strings.Join(writer.Header().Values("Vary"), ", "); got != "Origin, Cookie, Authorization" {
			t.Fatalf("Vary = %q, want Origin, Cookie, Authorization", got)
		}
		writer.WriteHeader(http.StatusSwitchingProtocols)
	}))
	handler.ServeHTTP(recorder, gateRequest("", true))
	if recorder.Code != http.StatusSwitchingProtocols {
		t.Fatalf("status %d, want upgrade", recorder.Code)
	}
}

func TestOptionalGateVariesRefusals(t *testing.T) {
	recorder, _ := serve(optionalGate(t, isistest.NewServer(t)), gateRequest("invalid", false))
	if got := strings.Join(recorder.Result().Header.Values("Vary"), ", "); got != "Cookie, Authorization" {
		t.Fatalf("Vary = %q, want Cookie, Authorization", got)
	}
}

func TestOptionalGateVariesAuthenticatedResponses(t *testing.T) {
	fake := isistest.NewServer(t)
	recorder, seen := serve(optionalGate(t, fake), gateRequest(graphqlAssertion(fake, person()), false))
	if !seen.principal.authenticated {
		t.Fatal("expected an authenticated principal")
	}
	if got := strings.Join(recorder.Header().Values("Vary"), ", "); got != "Cookie, Authorization" {
		t.Fatalf("Vary = %q, want Cookie, Authorization", got)
	}
}

func TestOptionalGateReportsUnavailableReplayStore(t *testing.T) {
	fake := isistest.NewServer(t)
	auth := openAuthenticator(t, fake, ModeGate, appOrigin, func(config *Config) {
		config.ReplayStore = failingReplayStore{}
	})
	binding := bindForTest(t, auth, BindOptions{AllowAnonymous: true})
	recorder, seen := serve(binding, gateRequest(graphqlAssertion(fake, person()), false))
	if recorder.Code != http.StatusServiceUnavailable || seen.called {
		t.Fatalf("status %d, next called %v, want 503 without calling next", recorder.Code, seen.called)
	}
}
