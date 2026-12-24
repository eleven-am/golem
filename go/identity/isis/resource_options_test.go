package isis

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/eleven-am/isis-sdk/go"
	"github.com/eleven-am/isis-sdk/go/isistest"
)

const publicGraphQL = "https://public.example.com/hermes/graphql"

func reader() sdk.Caller {
	return sdk.Caller{Subject: "user-2", Kind: sdk.SubjectUser, Credential: sdk.CredentialOAuth, ClientID: "cli", Scopes: []string{"api.read"}}
}

func introspecting(fake *isistest.Server, secret string) func(*Config) {
	fake.RegisterClient(isistest.Client{ID: "api", Secret: "api-secret"})
	return func(config *Config) {
		config.Introspection = &sdk.Introspection{ClientID: "api", Auth: sdk.ClientSecret(secret)}
	}
}

func bearer(token string) *http.Request {
	request := httptest.NewRequest(http.MethodPost, resourceURI+"/graphql", nil)
	request.Header.Set("Authorization", "Bearer "+token)
	return request
}

func proofKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func boundRequest(t *testing.T, fake *isistest.Server, key *ecdsa.PrivateKey, proofURL string) *http.Request {
	t.Helper()
	token := fake.AccessToken(isistest.AccessToken{Resource: resourceURI, Caller: reader(), Thumbprint: isistest.ProofThumbprint(t, key)})
	request := httptest.NewRequest(http.MethodPost, resourceURI+"/graphql", nil)
	request.Header.Set("Authorization", "DPoP "+token)
	request.Header.Set("DPoP", isistest.SignDPoPProof(t, isistest.ProofSpec{Key: key, Method: http.MethodPost, URL: proofURL, AccessToken: token, IssuedAt: time.Now()}))
	return request
}

type sharedReplays struct {
	mu                 sync.Mutex
	seen               map[string]bool
	rememberEverything bool
}

func (store *sharedReplays) Remember(_ context.Context, key string, _ time.Time) (bool, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.rememberEverything || store.seen[key] {
		return false, nil
	}
	store.seen[key] = true
	return true, nil
}

func activeIntrospection(fake *isistest.Server, revoked *atomic.Bool, expires time.Time) {
	fake.SetIntrospection(func(string) map[string]any {
		if revoked.Load() {
			return map[string]any{"active": false}
		}
		return map[string]any{"active": true, "iss": fake.URL(), "aud": []string{resourceURI}, "sub": "user-2", "client_id": "cli", "scope": "api.read", "subject_type": "user", "exp": expires.Unix()}
	})
}

func TestResourceIntrospectionRefusesARevokedTokenBeforeItExpires(t *testing.T) {
	fake := isistest.NewServer(t)
	var revoked atomic.Bool
	activeIntrospection(fake, &revoked, time.Now().Add(time.Hour))
	binding := bindForTest(t, openAuthenticator(t, fake, ModeResource, resourceURI, introspecting(fake, "api-secret")), BindOptions{})
	token := fake.AccessToken(isistest.AccessToken{Resource: resourceURI, Caller: reader(), Lifetime: time.Hour})

	if recorder, seen := serve(binding, bearer(token)); recorder.Code != http.StatusOK || seen.principal.capabilities != read {
		t.Fatalf("active token: status %d, principal %+v", recorder.Code, seen.principal)
	}
	revoked.Store(true)
	if recorder, seen := serve(binding, bearer(token)); recorder.Code != http.StatusUnauthorized || seen.called {
		t.Fatalf("revoked token: status %d, next called %v; introspection should refuse it before it expires", recorder.Code, seen.called)
	}
}

func TestResourceIntrospectedExpiryStillShortensASocket(t *testing.T) {
	fake := isistest.NewServer(t)
	var revoked atomic.Bool
	expires := time.Now().Add(2 * time.Minute)
	activeIntrospection(fake, &revoked, expires)
	binding := bindForTest(t, openAuthenticator(t, fake, ModeResource, resourceURI, introspecting(fake, "api-secret")), BindOptions{})
	request := bearer(fake.AccessToken(isistest.AccessToken{Resource: resourceURI, Caller: reader(), Lifetime: 2 * time.Minute}))
	request.Method = http.MethodGet
	request.Header.Set("Connection", "Upgrade")
	request.Header.Set("Upgrade", "websocket")

	_, seen := serve(binding, request)
	if !seen.found || seen.deadline.After(expires.Add(DefaultLeeway+time.Second)) {
		t.Fatalf("principal found %v, socket deadline %s outlives the introspected expiry %s", seen.found, seen.deadline, expires)
	}
}

func TestResourceIntrospectionThatFailsIsRefusedAsUnavailable(t *testing.T) {
	fake := isistest.NewServer(t)
	authenticator := openAuthenticator(t, fake, ModeResource, resourceURI, introspecting(fake, "not-the-secret"))
	token := fake.AccessToken(isistest.AccessToken{Resource: resourceURI, Caller: reader()})

	if _, err := authenticator.Authenticate(bearer(token)); !errors.Is(err, ErrUnavailable) || !errors.Is(err, sdk.ErrIntrospectionUnavailable) {
		t.Fatalf("Authenticate error %v, want ErrUnavailable wrapping the SDK's ErrIntrospectionUnavailable", err)
	}
	recorder, seen := serve(bindForTest(t, authenticator, BindOptions{}), bearer(token))
	if recorder.Code != http.StatusServiceUnavailable || seen.called {
		t.Fatalf("status %d, next called %v, want 503", recorder.Code, seen.called)
	}
}

func TestResourceRemembersDPoPProofsInTheConfiguredReplayStore(t *testing.T) {
	fake := isistest.NewServer(t)
	store := &sharedReplays{seen: map[string]bool{}}
	binding := bindForTest(t, openAuthenticator(t, fake, ModeResource, resourceURI, func(config *Config) { config.ReplayStore = store }), BindOptions{})
	key := proofKey(t)

	if recorder, _ := serve(binding, boundRequest(t, fake, key, resourceURI+"/graphql")); recorder.Code != http.StatusOK || len(store.seen) != 1 {
		t.Fatalf("fresh proof: status %d, proofs remembered by the store %d, want 200 and 1", recorder.Code, len(store.seen))
	}
	replayed := boundRequest(t, fake, key, resourceURI+"/graphql")
	store.rememberEverything = true
	if recorder, seen := serve(binding, replayed); recorder.Code != http.StatusUnauthorized || seen.called {
		t.Fatalf("proof another process already presented: status %d, next called %v, want 401", recorder.Code, seen.called)
	}
}

func TestResourceChecksDPoPProofsAgainstThePublicURL(t *testing.T) {
	fake := isistest.NewServer(t)
	key := proofKey(t)
	rewritten := bindForTest(t, openAuthenticator(t, fake, ModeResource, resourceURI), BindOptions{})
	public := bindForTest(t, openAuthenticator(t, fake, ModeResource, resourceURI, func(config *Config) {
		config.PublicURL = func(*http.Request) *url.URL {
			addressed, _ := url.Parse(publicGraphQL)
			return addressed
		}
	}), BindOptions{})

	if recorder, _ := serve(rewritten, boundRequest(t, fake, key, publicGraphQL)); recorder.Code != http.StatusUnauthorized {
		t.Fatalf("without PublicURL: status %d, want a proof for the public URL refused", recorder.Code)
	}
	if recorder, seen := serve(public, boundRequest(t, fake, key, publicGraphQL)); recorder.Code != http.StatusOK || !seen.found {
		t.Fatalf("with PublicURL: status %d, principal found %v", recorder.Code, seen.found)
	}
}

func TestOpenRefusesResourceOnlyOptionsInModeGate(t *testing.T) {
	for name, adjust := range map[string]func(*Config){
		"Introspection": func(config *Config) {
			config.Introspection = &sdk.Introspection{ClientID: "api", Auth: sdk.ClientSecret("api-secret")}
		},
		"ReplayStore": func(config *Config) { config.ReplayStore = &sharedReplays{} },
		"PublicURL":   func(config *Config) { config.PublicURL = func(*http.Request) *url.URL { return nil } },
	} {
		config := Config{Issuer: "https://isis.example", Mode: ModeGate, Audience: appOrigin, TrustedProxies: []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")}}
		adjust(&config)
		if _, err := Open(context.Background(), config); !errors.Is(err, ErrConfig) {
			t.Fatalf("%s in ModeGate: error %v, want ErrConfig", name, err)
		}
	}
}
