package isis

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"testing"
	"time"

	"github.com/eleven-am/golem/go/identity/isis/capability"
	sdk "github.com/eleven-am/isis-sdk/go"
	"github.com/eleven-am/isis-sdk/go/isistest"
)

const (
	appOrigin    = "https://app.example.com"
	resourceURI  = "https://api.example.com/v1"
	proxyAddress = "192.0.2.10:4000"
)

type principal struct {
	subject       string
	authenticated bool
	capabilities  capability.Set
}

func principalOf(_ context.Context, decision Decision) (principal, error) {
	return principal{subject: decision.Identity.Caller.Subject, authenticated: decision.Authenticated, capabilities: decision.Capabilities}, nil
}

func mustBind(t *testing.T, authenticator *Authenticator, admission Admission, resolve Resolver[principal], options BindOptions) *Binding[principal] {
	t.Helper()
	binding, err := Bind(authenticator, admission, resolve, options)
	if err != nil {
		t.Fatal(err)
	}
	return binding
}

func openAuthenticator(t *testing.T, fake *isistest.Server, mode Mode, audience string, adjust ...func(*Config)) *Authenticator {
	t.Helper()
	config := Config{
		Issuer:              fake.URL(),
		Mode:                mode,
		Audience:            audience,
		TrustedProxies:      []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("2001:db8::/32")},
		HTTPClient:          fake.HTTPClient(),
		AllowInsecureIssuer: true,
	}
	for _, change := range adjust {
		change(&config)
	}
	authenticator, err := Open(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	return authenticator
}

func person() sdk.Caller {
	return sdk.Caller{Subject: "user-1", Kind: sdk.SubjectUser, Credential: sdk.CredentialSession, ClientID: "web", Scopes: hermesEntitlement, Groups: []string{"members"}, GroupsStated: true, Person: &sdk.Person{Email: "ada@example.com", EmailVerified: true, Name: "Ada"}}
}

func bindForTest(t *testing.T, authenticator *Authenticator, options BindOptions) *Binding[principal] {
	t.Helper()
	admission := Admission{Session: use, Scopes: []ScopeGrant{{Scope: "api.read", Capabilities: read}, {Scope: "hermes.use", Capabilities: use}}}
	return mustBind(t, authenticator, admission, principalOf, options)
}

type observed struct {
	called    bool
	principal principal
	found     bool
	deadline  time.Time
}

func serve(binding *Binding[principal], request *http.Request) (*httptest.ResponseRecorder, observed) {
	var seen observed
	handler := binding.Middleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		seen.called = true
		seen.principal, seen.found = binding.PrincipalFromContext(r.Context())
		seen.deadline, _ = r.Context().Deadline()
	}))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	return recorder, seen
}

func graphqlAssertion(fake *isistest.Server, caller sdk.Caller) string {
	return fake.AssertionBoundTo(appOrigin, caller, http.MethodGet, appOrigin+"/graphql")
}

func gateRequest(assertion string, upgrade bool) *http.Request {
	request := httptest.NewRequest(http.MethodGet, appOrigin+"/graphql", nil)
	request.RemoteAddr = proxyAddress
	if assertion != "" {
		request.Header.Set("X-Isis-Assertion", assertion)
	}
	if upgrade {
		request.Header.Set("Connection", "Upgrade")
		request.Header.Set("Upgrade", "websocket")
	}
	return request
}

func TestGateRequestResolvesPrincipalWithRequestWindowDeadline(t *testing.T) {
	fake := isistest.NewServer(t)
	binding := bindForTest(t, openAuthenticator(t, fake, ModeGate, appOrigin), BindOptions{})

	before := time.Now()
	recorder, seen := serve(binding, gateRequest(graphqlAssertion(fake, person()), false))

	if recorder.Code != http.StatusOK || !seen.found {
		t.Fatalf("status %d, principal found %v", recorder.Code, seen.found)
	}
	if seen.principal != (principal{subject: "user-1", authenticated: true, capabilities: use}) {
		t.Fatalf("principal %+v", seen.principal)
	}
	if seen.deadline.Before(before.Add(DefaultRequestWindow)) || seen.deadline.After(time.Now().Add(DefaultRequestWindow)) {
		t.Fatalf("deadline %s is not the request window", seen.deadline)
	}
}

func TestGateLiveConnectionsOutliveTheOneMinuteAssertion(t *testing.T) {
	fake := isistest.NewServer(t)
	socketLifetime, requestWindow := 7*time.Minute, 20*time.Minute
	binding := bindForTest(t, openAuthenticator(t, fake, ModeGate, appOrigin, func(config *Config) {
		config.SocketLifetime, config.RequestWindow = socketLifetime, requestWindow
	}), BindOptions{})
	stream := gateRequest(fake.AssertionBoundTo(appOrigin, person(), http.MethodPost, appOrigin+"/graphql"), false)
	stream.Method = http.MethodPost
	stream.Header.Set("Accept", "text/event-stream, application/json;q=0.5")

	for name, request := range map[string]*http.Request{"websocket": gateRequest(graphqlAssertion(fake, person()), true), "event stream": stream} {
		before := time.Now()
		_, seen := serve(binding, request)
		if !seen.found {
			t.Fatalf("%s: an admitted live connection must carry its principal", name)
		}
		if seen.deadline.Before(before.Add(socketLifetime)) || seen.deadline.After(time.Now().Add(socketLifetime)) {
			t.Fatalf("%s: deadline %s is not the socket lifetime; the assertion lasts only a minute", name, seen.deadline)
		}
	}
}

func TestGateAcceptsTheConfiguredOriginInAnySpelling(t *testing.T) {
	fake := isistest.NewServer(t)
	binding := bindForTest(t, openAuthenticator(t, fake, ModeGate, appOrigin+"/"), BindOptions{})

	for _, origin := range []string{appOrigin, "https://App.Example.com", appOrigin + ":443"} {
		request := gateRequest(graphqlAssertion(fake, person()), false)
		request.Header.Set("Origin", origin)
		if recorder, seen := serve(binding, request); recorder.Code != http.StatusOK || !seen.found {
			t.Fatalf("origin %q: status %d, principal found %v", origin, recorder.Code, seen.found)
		}
	}
}

func TestGateTrustsMappedAndIPv6ProxyAddresses(t *testing.T) {
	fake := isistest.NewServer(t)
	binding := bindForTest(t, openAuthenticator(t, fake, ModeGate, appOrigin), BindOptions{})

	for _, address := range []string{"[::ffff:192.0.2.10]:4000", "[2001:db8::7]:4000"} {
		request := gateRequest(graphqlAssertion(fake, person()), false)
		request.RemoteAddr = address
		if recorder, seen := serve(binding, request); recorder.Code != http.StatusOK || !seen.found {
			t.Fatalf("peer %s: status %d, principal found %v", address, recorder.Code, seen.found)
		}
	}
}

func TestDeniedCallerGetsForbiddenButADeniedUpgradeReachesGolem(t *testing.T) {
	fake := isistest.NewServer(t)
	authenticator := openAuthenticator(t, fake, ModeGate, appOrigin)
	binding := mustBind(t, authenticator, Admission{RequiredGroup: "admins", Session: use, Scopes: hermesGrants}, principalOf, BindOptions{})
	var seen observed
	handler := binding.Middleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		seen.called = true
		_, seen.found = binding.PrincipalFromContext(r.Context())
	}))

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, gateRequest(graphqlAssertion(fake, person()), false))
	if recorder.Code != http.StatusForbidden || seen.called {
		t.Fatalf("ordinary request: status %d, next called %v", recorder.Code, seen.called)
	}
	handler.ServeHTTP(httptest.NewRecorder(), gateRequest(graphqlAssertion(fake, person()), true))
	if !seen.called || seen.found {
		t.Fatalf("upgrade: next called %v, principal found %v", seen.called, seen.found)
	}
}

func TestPrincipalsDoNotLeakBetweenBindings(t *testing.T) {
	fake := isistest.NewServer(t)
	authenticator := openAuthenticator(t, fake, ModeGate, appOrigin)
	first, second := bindForTest(t, authenticator, BindOptions{}), bindForTest(t, authenticator, BindOptions{})
	var foundInSecond bool
	handler := first.Middleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, foundInSecond = second.PrincipalFromContext(r.Context())
	}))

	handler.ServeHTTP(httptest.NewRecorder(), gateRequest(graphqlAssertion(fake, person()), false))
	if foundInSecond {
		t.Fatal("a principal resolved by one Binding must not be visible through another")
	}
}

func TestGateRejectsUntrustedPeerAndForeignOrigin(t *testing.T) {
	fake := isistest.NewServer(t)
	binding := bindForTest(t, openAuthenticator(t, fake, ModeGate, appOrigin), BindOptions{})

	untrusted := gateRequest(graphqlAssertion(fake, person()), false)
	untrusted.RemoteAddr = "203.0.113.5:4000"
	foreign := gateRequest(graphqlAssertion(fake, person()), false)
	foreign.Header.Set("Origin", "https://evil.example.com")

	for name, request := range map[string]*http.Request{"untrusted peer": untrusted, "foreign origin": foreign} {
		recorder, seen := serve(binding, request)
		if recorder.Code != http.StatusUnauthorized || seen.called {
			t.Fatalf("%s: status %d, next called %v", name, recorder.Code, seen.called)
		}
	}
}

func TestGateAcceptsTokensAndPersonalKeysFromAForeignOrigin(t *testing.T) {
	fake := isistest.NewServer(t)
	binding := bindForTest(t, openAuthenticator(t, fake, ModeGate, appOrigin), BindOptions{})

	for _, credential := range []sdk.Credential{sdk.CredentialOAuth, sdk.CredentialUserKey} {
		caller := person()
		caller.Credential = credential
		request := gateRequest(graphqlAssertion(fake, caller), false)
		request.Header.Set("Origin", "https://cli.example.com")

		recorder, seen := serve(binding, request)
		if recorder.Code != http.StatusOK || !seen.found {
			t.Fatalf("%s from a foreign origin: status %d, principal found %v; only browser sessions are bound to the app's origin", credential, recorder.Code, seen.found)
		}
	}
}

func TestRefusedWebSocketUpgradeReachesGolemWithoutPrincipal(t *testing.T) {
	fake := isistest.NewServer(t)
	binding := bindForTest(t, openAuthenticator(t, fake, ModeGate, appOrigin), BindOptions{})

	recorder, seen := serve(binding, gateRequest("not-a-jwt", true))

	if !seen.called || seen.found {
		t.Fatalf("next called %v, principal found %v; Golem must see the upgrade without a principal", seen.called, seen.found)
	}
	if recorder.Code != http.StatusOK {
		t.Fatalf("status %d; the middleware must not answer a refused upgrade itself", recorder.Code)
	}
}

func TestAnonymousRequestsFollowAllowAnonymous(t *testing.T) {
	fake := isistest.NewServer(t)
	authenticator := openAuthenticator(t, fake, ModeGate, appOrigin)

	recorder, seen := serve(bindForTest(t, authenticator, BindOptions{}), gateRequest("", false))
	if recorder.Code != http.StatusUnauthorized || seen.called {
		t.Fatalf("without AllowAnonymous: status %d, next called %v", recorder.Code, seen.called)
	}

	recorder, seen = serve(bindForTest(t, authenticator, BindOptions{AllowAnonymous: true}), gateRequest("", false))
	if recorder.Code != http.StatusOK || !seen.found || seen.principal != (principal{}) || seen.deadline.IsZero() {
		t.Fatalf("with AllowAnonymous: status %d, principal %+v found %v deadline %s", recorder.Code, seen.principal, seen.found, seen.deadline)
	}
}

func TestAllowAnonymousStillRefusesAnUntrustedPeer(t *testing.T) {
	fake := isistest.NewServer(t)
	request := gateRequest("", false)
	request.RemoteAddr = "203.0.113.9:443"

	recorder, seen := serve(bindForTest(t, openAuthenticator(t, fake, ModeGate, appOrigin), BindOptions{AllowAnonymous: true}), request)

	if recorder.Code != http.StatusUnauthorized || seen.called {
		t.Fatalf("status %d, next called %v, want 401", recorder.Code, seen.called)
	}
}

func TestResourceTokenUsesScopesAndAnOrdinaryRequestOutlivesItsExpiry(t *testing.T) {
	fake := isistest.NewServer(t)
	binding := bindForTest(t, openAuthenticator(t, fake, ModeResource, resourceURI), BindOptions{})
	reader := sdk.Caller{Subject: "user-2", Kind: sdk.SubjectUser, Credential: sdk.CredentialOAuth, ClientID: "cli", Scopes: []string{"api.read"}, Person: &sdk.Person{Email: "b@example.com"}}
	token := fake.AccessToken(isistest.AccessToken{Resource: resourceURI, Caller: reader, Lifetime: 2 * time.Minute})

	request := httptest.NewRequest(http.MethodPost, resourceURI+"/graphql", nil)
	request.Header.Set("Authorization", "Bearer "+token)
	before := time.Now()
	recorder, seen := serve(binding, request)

	if recorder.Code != http.StatusOK || seen.principal.capabilities != read {
		t.Fatalf("status %d, principal %+v", recorder.Code, seen.principal)
	}
	if seen.deadline.Before(before.Add(DefaultRequestWindow)) {
		t.Fatalf("deadline %s cuts an ordinary request short at the token's expiry instead of the request window", seen.deadline)
	}
}

func TestResourceCredentialRefusalsCarryTheSDKChallenges(t *testing.T) {
	fake := isistest.NewServer(t)
	binding := bindForTest(t, openAuthenticator(t, fake, ModeResource, resourceURI), BindOptions{})
	bound := fake.AccessToken(isistest.AccessToken{Resource: resourceURI, Caller: sdk.Caller{Subject: "user-2", Kind: sdk.SubjectUser, Credential: sdk.CredentialOAuth, ClientID: "cli", Scopes: []string{"api.read"}}, Thumbprint: "bound-key"})
	const metadata = `resource_metadata="https://api.example.com/.well-known/oauth-protected-resource/v1"`
	const algorithms = `algs="ES256 RS256 EdDSA"`

	for _, test := range []struct {
		name          string
		authorization string
		challenges    []string
	}{
		{name: "no credential gets a Bearer and a DPoP challenge", challenges: []string{"Bearer " + metadata, "DPoP " + algorithms + ", " + metadata}},
		{name: "a forged Bearer token gets Bearer invalid_token", authorization: "Bearer forged", challenges: []string{`Bearer error="invalid_token", ` + metadata}},
		{name: "a forged DPoP token gets DPoP invalid_token", authorization: "DPoP forged", challenges: []string{`DPoP error="invalid_token", ` + algorithms + ", " + metadata}},
		{name: "a bound token without its proof gets invalid_dpop_proof", authorization: "DPoP " + bound, challenges: []string{`DPoP error="invalid_dpop_proof", ` + algorithms + ", " + metadata}},
		{name: "a bound token sent as Bearer gets DPoP invalid_token", authorization: "Bearer " + bound, challenges: []string{`DPoP error="invalid_token", ` + algorithms + ", " + metadata}},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, resourceURI+"/graphql", nil)
			if test.authorization != "" {
				request.Header.Set("Authorization", test.authorization)
			}
			recorder, seen := serve(binding, request)

			challenges := recorder.Header().Values("WWW-Authenticate")
			if recorder.Code != http.StatusUnauthorized || seen.called || !slices.Equal(challenges, test.challenges) {
				t.Fatalf("status %d, next called %v, challenges %q, want 401 with %q", recorder.Code, seen.called, challenges, test.challenges)
			}
		})
	}
}

func TestGateRefusalsCarryNoChallenge(t *testing.T) {
	fake := isistest.NewServer(t)
	binding := bindForTest(t, openAuthenticator(t, fake, ModeGate, appOrigin), BindOptions{})
	machine := sdk.Caller{Subject: "svc", Kind: sdk.SubjectService, Credential: sdk.CredentialSession, ClientID: "svc"}

	for _, test := range []struct {
		name    string
		request *http.Request
		status  int
	}{
		{name: "no credential", request: gateRequest("", false), status: http.StatusUnauthorized},
		{name: "forged assertion", request: gateRequest("forged", false), status: http.StatusUnauthorized},
		{name: "denied machine", request: gateRequest(graphqlAssertion(fake, machine), false), status: http.StatusForbidden},
	} {
		recorder, seen := serve(binding, test.request)
		challenges := recorder.Header().Values("WWW-Authenticate")
		if recorder.Code != test.status || seen.called || len(challenges) != 0 {
			t.Fatalf("%s: status %d, next called %v, challenges %q, want %d without a challenge", test.name, recorder.Code, seen.called, challenges, test.status)
		}
	}
}

func TestResourceTokenExpiryShortensASocket(t *testing.T) {
	fake := isistest.NewServer(t)
	binding := bindForTest(t, openAuthenticator(t, fake, ModeResource, resourceURI), BindOptions{})
	reader := sdk.Caller{Subject: "user-2", Kind: sdk.SubjectUser, Credential: sdk.CredentialOAuth, ClientID: "cli", Scopes: []string{"api.read"}}
	token := fake.AccessToken(isistest.AccessToken{Resource: resourceURI, Caller: reader, Lifetime: 2 * time.Minute})

	request := httptest.NewRequest(http.MethodGet, resourceURI+"/graphql", nil)
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Connection", "Upgrade")
	request.Header.Set("Upgrade", "websocket")
	before := time.Now()
	_, seen := serve(binding, request)

	if !seen.found || seen.deadline.After(before.Add(2*time.Minute+DefaultLeeway+time.Second)) {
		t.Fatalf("principal found %v, socket deadline %s outlives the token", seen.found, seen.deadline)
	}
}

func TestResolverFailuresMapToForbiddenAndInternalError(t *testing.T) {
	fake := isistest.NewServer(t)
	authenticator := openAuthenticator(t, fake, ModeGate, appOrigin)
	var reported []error
	options := BindOptions{ReportError: func(_ *http.Request, err error) { reported = append(reported, err) }}
	failure := errors.New("database down")

	for _, test := range []struct {
		err    error
		status int
	}{
		{err: errors.Join(ErrDenied, errors.New("suspended")), status: http.StatusForbidden},
		{err: failure, status: http.StatusInternalServerError},
		{err: errors.Join(ErrRejected, failure), status: http.StatusInternalServerError},
	} {
		binding := mustBind(t, authenticator, Admission{Session: use, Scopes: hermesGrants}, func(context.Context, Decision) (principal, error) {
			return principal{}, test.err
		}, options)
		recorder, seen := serve(binding, gateRequest(graphqlAssertion(fake, person()), false))
		if recorder.Code != test.status || seen.called {
			t.Fatalf("resolver error %v: status %d, next called %v", test.err, recorder.Code, seen.called)
		}
	}
	if len(reported) != 2 || !errors.Is(reported[0], failure) || !errors.Is(reported[1], failure) {
		t.Fatalf("only the internal failures should be reported, got %v", reported)
	}
}

func TestOpenRefusesInvalidConfig(t *testing.T) {
	for name, config := range map[string]Config{
		"missing issuer":          {Mode: ModeGate, Audience: appOrigin},
		"missing mode":            {Issuer: "https://isis.example", Audience: appOrigin},
		"gate without proxies":    {Issuer: "https://isis.example", Mode: ModeGate, Audience: appOrigin},
		"socket lifetime too low": {Issuer: "https://isis.example", Mode: ModeResource, Audience: resourceURI, SocketLifetime: time.Second},
	} {
		if _, err := Open(context.Background(), config); !errors.Is(err, ErrConfig) {
			t.Fatalf("%s: expected ErrConfig, got %v", name, err)
		}
	}
}

func TestOwnerLookupAndResolverRunUnderTheRequestDeadline(t *testing.T) {
	fake := isistest.NewServer(t)
	authenticator := openAuthenticator(t, fake, ModeGate, appOrigin)
	var ownerDeadline, resolverDeadline time.Time
	admission := Admission{
		Session:      use | operate,
		Scopes:       hermesGrants,
		Requirements: []Requirement{{Capabilities: operate, OwnerOnly: true}},
		IsOwner: func(ctx context.Context, _ Identity) (bool, error) {
			ownerDeadline, _ = ctx.Deadline()
			return true, nil
		},
	}
	resolve := func(ctx context.Context, decision Decision) (principal, error) {
		resolverDeadline, _ = ctx.Deadline()
		return principalOf(ctx, decision)
	}
	binding := mustBind(t, authenticator, admission, resolve, BindOptions{})

	before := time.Now()
	recorder, seen := serve(binding, gateRequest(graphqlAssertion(fake, person()), false))

	if recorder.Code != http.StatusOK || seen.deadline.IsZero() || seen.deadline.After(before.Add(DefaultRequestWindow+time.Second)) {
		t.Fatalf("status %d, request deadline %s, want the request window", recorder.Code, seen.deadline)
	}
	if !ownerDeadline.Equal(seen.deadline) || !resolverDeadline.Equal(seen.deadline) {
		t.Fatalf("IsOwner saw deadline %s and the resolver %s, want the request deadline %s", ownerDeadline, resolverDeadline, seen.deadline)
	}
}

func TestBindKeepsItsOwnCopyOfTheAdmission(t *testing.T) {
	fake := isistest.NewServer(t)
	authenticator := openAuthenticator(t, fake, ModeResource, resourceURI)
	scopes := []ScopeGrant{{Scope: "hermes.read", Capabilities: read}}
	requirements := []Requirement{{Capabilities: read, Group: operators}}
	binding := mustBind(t, authenticator, Admission{Scopes: scopes, Requirements: requirements}, principalOf, BindOptions{})

	scopes[0].Scope = "hermes.other"
	requirements[0].Group = "nobody"
	recorder, seen := serve(binding, tokenRequest(fake, guestSubject, []string{"hermes.read"}, operators))

	if recorder.Code != http.StatusOK || seen.principal.capabilities != read {
		t.Fatalf("status %d, capabilities %b, want read from the Admission as bound", recorder.Code, seen.principal.capabilities)
	}
}
