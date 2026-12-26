package isis

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	sdk "github.com/eleven-am/isis-sdk/go"
	"github.com/eleven-am/isis-sdk/go/isistest"
)

const customAssertionHeader = "X-Assertion"

func openStandardGate(t *testing.T, fake *isistest.Server) *Authenticator {
	t.Helper()
	profile, err := sdk.Standard(sdk.StandardProfile{AccessTokenTypes: []string{"JWT"}, AssertionType: "JWT", AssertionHeader: customAssertionHeader})
	if err != nil {
		t.Fatal(err)
	}
	return openAuthenticator(t, fake, ModeGate, appOrigin, func(config *Config) { config.Profile = &profile })
}

func standardRequest(fake *isistest.Server, header string) *http.Request {
	request := httptest.NewRequest(http.MethodGet, appOrigin+"/graphql", nil)
	request.RemoteAddr = proxyAddress
	request.Header.Set(header, fake.StandardAssertion("", appOrigin, map[string]any{"sub": "user-1", "email": "ada@example.com"}))
	return request
}

func TestStandardGateAcceptsAnAssertionInTheProfileHeader(t *testing.T) {
	fake := isistest.NewServer(t)

	identity, err := openStandardGate(t, fake).Authenticate(standardRequest(fake, customAssertionHeader))

	if err != nil || identity.Caller.Subject != "user-1" {
		t.Fatalf("identity %+v, error %v, want user-1 from %s", identity, err, customAssertionHeader)
	}
}

func TestStandardGateIgnoresTheIsisAssertionHeader(t *testing.T) {
	fake := isistest.NewServer(t)

	_, err := openStandardGate(t, fake).Authenticate(standardRequest(fake, "X-Isis-Assertion"))

	if !errors.Is(err, ErrNoCredential) {
		t.Fatalf("error %v, want ErrNoCredential", err)
	}
}

func TestGateRefusesAnUntrustedPeerWithoutAnAssertion(t *testing.T) {
	fake := isistest.NewServer(t)
	request := gateRequest("", false)
	request.RemoteAddr = "203.0.113.9:443"

	_, err := openAuthenticator(t, fake, ModeGate, appOrigin).Authenticate(request)

	if !errors.Is(err, ErrRejected) || !errors.Is(err, sdk.ErrUntrustedSource) {
		t.Fatalf("error %v, want ErrRejected wrapping ErrUntrustedSource", err)
	}
}
