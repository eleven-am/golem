package isis

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	sdk "github.com/eleven-am/isis-sdk/go"
)

// Authenticator verifies isis credentials on incoming requests. It is safe
// for concurrent use.
type Authenticator struct {
	config   Config
	gate     *sdk.Gate
	resource *sdk.Resource
}

// Open discovers config.Issuer, waits until its signing keys are loaded and
// returns an Authenticator for config.Mode. It fails with an error wrapping
// ErrConfig for an invalid config, or with the discovery or key-loading error
// when the issuer cannot be reached.
func Open(ctx context.Context, config Config) (*Authenticator, error) {
	config, err := config.normalized()
	if err != nil {
		return nil, err
	}
	issuer, err := sdk.Discover(ctx, config.Issuer, config.sdkOptions()...)
	if err != nil {
		return nil, fmt.Errorf("discover issuer %q: %w", config.Issuer, err)
	}
	if err = issuer.Ready(ctx); err != nil {
		return nil, fmt.Errorf("load the signing keys of issuer %q: %w", config.Issuer, err)
	}
	authenticator := &Authenticator{config: config}
	switch config.Mode {
	case ModeGate:
		authenticator.gate, err = issuer.Gate(config.Audience)
	case ModeResource:
		authenticator.resource, err = issuer.Resource(sdk.ResourceConfig{
			URI:           config.Audience,
			Audience:      config.Audience,
			Introspection: config.Introspection,
			PublicURL:     config.PublicURL,
		})
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrConfig, err)
	}
	return authenticator, nil
}

// Authenticate verifies the credential request presents and returns its
// Identity. It returns an error wrapping ErrNoCredential when the request
// presents none; an error wrapping ErrRejected when the credential is
// invalid or, in ModeGate, arrives from an untrusted peer or is a browser
// session with a foreign Origin header; and an error wrapping ErrUnavailable
// when the issuer's keys, replay protection or token introspection cannot be
// reached. Each error also wraps the SDK's own error, if any. In ModeGate the
// peer is checked before the assertion is verified, and a browser session's
// Origin after it.
func (authenticator *Authenticator) Authenticate(request *http.Request) (Identity, error) {
	caller, err := authenticator.verify(request)
	switch {
	case errors.Is(err, sdk.ErrNoCredential):
		return Identity{}, fmt.Errorf("%w: %w", ErrNoCredential, err)
	case errors.Is(err, sdk.ErrKeysUnavailable), errors.Is(err, sdk.ErrReplayUnavailable), errors.Is(err, sdk.ErrIntrospectionUnavailable):
		return Identity{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
	case errors.Is(err, ErrRejected):
		return Identity{}, err
	case err != nil:
		return Identity{}, fmt.Errorf("%w: %w", ErrRejected, err)
	}
	return identityOf(authenticator.config.Issuer, authenticator.config.MachineSubjectSuffix, caller), nil
}

func (authenticator *Authenticator) verify(request *http.Request) (sdk.Caller, error) {
	if authenticator.resource != nil {
		return authenticator.verifyAccessToken(request)
	}
	if request.Header.Get(assertionHeader) == "" {
		return sdk.Caller{}, sdk.ErrNoCredential
	}
	if !fromTrustedPeer(request, authenticator.config.TrustedProxies) {
		return sdk.Caller{}, fmt.Errorf("%w: the assertion did not arrive from a trusted proxy", ErrRejected)
	}
	caller, err := authenticator.gate.Verify(request)
	if err != nil {
		return sdk.Caller{}, err
	}
	if err := authenticator.checkSessionOrigin(request, caller); err != nil {
		return sdk.Caller{}, err
	}
	return caller, nil
}

func (authenticator *Authenticator) verifyAccessToken(request *http.Request) (sdk.Caller, error) {
	caller, err := authenticator.resource.Verify(request)
	if err == nil && caller.Credential == sdk.CredentialSession {
		return sdk.Caller{}, errSessionAccessToken
	}
	return caller, err
}

// checkSessionOrigin refuses a browser session whose request names another
// origin, which is how a cross-site request rides a session. Tokens and
// personal keys are presented deliberately by their holder, from any origin,
// so their Origin is not checked.
func (authenticator *Authenticator) checkSessionOrigin(request *http.Request, caller sdk.Caller) error {
	if caller.Credential != sdk.CredentialSession {
		return nil
	}
	if origin := request.Header.Get("Origin"); origin != "" && canonicalOrigin(origin) != authenticator.config.Origin {
		return fmt.Errorf("%w: foreign origin %q", ErrRejected, origin)
	}
	return nil
}
