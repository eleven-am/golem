package isis

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	sdk "github.com/eleven-am/isis-sdk/go"
	"github.com/eleven-am/isis-sdk/go/isistest"
)

func TestCredentialFailuresAreRefusedWithTheirStatus(t *testing.T) {
	for _, test := range []struct {
		name   string
		err    error
		status int
	}{
		{name: "no credential", err: fmt.Errorf("%w: %w", ErrNoCredential, sdk.ErrNoCredential), status: http.StatusUnauthorized},
		{name: "rejected credential", err: fmt.Errorf("%w: %w", ErrRejected, sdk.ErrSignature), status: http.StatusUnauthorized},
		{name: "unreachable signing keys", err: fmt.Errorf("%w: %w", ErrUnavailable, sdk.ErrKeysUnavailable), status: http.StatusServiceUnavailable},
		{name: "unreachable replay protection", err: fmt.Errorf("%w: %w", ErrUnavailable, sdk.ErrReplayUnavailable), status: http.StatusServiceUnavailable},
	} {
		if refused := credentialRefusal(test.err); refused.status != test.status || !refused.credential {
			t.Fatalf("%s: status %d, credential %v, want %d", test.name, refused.status, refused.credential, test.status)
		}
	}
}

func TestResourceRefusesAnAccessTokenClaimingTheSessionCredential(t *testing.T) {
	fake := isistest.NewServer(t)
	var reported []error
	binding := mustBind(t, openAuthenticator(t, fake, ModeResource, resourceURI), hermesAdmission(&ownerRecords{owners: []string{ownerSubject}}), principalOf, BindOptions{ReportError: func(_ *http.Request, err error) { reported = append(reported, err) }})
	claims := fake.StandardClaims(resourceURI, time.Hour)
	for name, value := range map[string]any{"sub": ownerSubject, "credential": "session", "subject_type": "user", "client_id": "web", "scope": "hermes.operate hermes.use", "groups": []string{operators}} {
		claims[name] = value
	}
	request := httptest.NewRequest(http.MethodPost, resourceURI+"/graphql", nil)
	request.Header.Set("Authorization", "Bearer "+fake.Sign(isistest.TypeAccessToken, claims))

	recorder, seen := serve(binding, request)

	want := []string{`Bearer error="invalid_token", resource_metadata="https://api.example.com/.well-known/oauth-protected-resource/v1"`}
	if challenges := recorder.Header().Values("WWW-Authenticate"); recorder.Code != http.StatusUnauthorized || seen.called || !slices.Equal(challenges, want) {
		t.Fatalf("status %d, next called %v, challenges %q, want 401 with %q", recorder.Code, seen.called, challenges, want)
	}
	if len(reported) != 0 {
		t.Fatalf("a rejected credential is not reported as a failure, got %v", reported)
	}
}
