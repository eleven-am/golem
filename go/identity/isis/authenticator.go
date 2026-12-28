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
		authenticator.gate, err = issuer.Gate(config.Audience, config.gateOptions()...)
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
// presents none (in ModeGate, only from a peer in TrustedProxies; any other
// peer is rejected even without a credential); an error wrapping ErrRejected when the credential is
// invalid (in ModeGate, including an assertion that lacks an ID, method or
// URL binding), was already presented (a replayed assertion or DPoP proof), is
// bound to a different method or URL than the request's, or, in ModeGate,
// arrives from an untrusted peer or is a browser session with a foreign
// Origin header; and an error wrapping ErrUnavailable when the issuer's keys
// or token introspection cannot be reached or the replay store is full or
// failing. Each error also wraps the SDK's own error, if any. In ModeGate the
// peer is checked before the assertion is verified, and a browser session's
// Origin after it.
func (authenticator *Authenticator) Authenticate(request *http.Request) (Identity, error) {
	return authenticator.classify(authenticator.verify(request))
}

func (authenticator *Authenticator) authenticateOptional(request *http.Request) (Identity, bool, error) {
	if authenticator.resource != nil {
		identity, err := authenticator.Authenticate(request)
		if errors.Is(err, ErrNoCredential) {
			return Identity{}, true, nil
		}
		return identity, false, err
	}
	caller, present, err := authenticator.gate.VerifyOptional(request)
	if err == nil && !present {
		return Identity{}, true, nil
	}
	identity, err := authenticator.classify(caller, err)
	return identity, false, err
}

func (authenticator *Authenticator) classify(caller sdk.Caller, err error) (Identity, error) {
	switch {
	case errors.Is(err, sdk.ErrNoCredential):
		return Identity{}, fmt.Errorf("%w: %w", ErrNoCredential, err)
	case errors.Is(err, sdk.ErrKeysUnavailable), errors.Is(err, sdk.ErrReplayUnavailable), errors.Is(err, sdk.ErrIntrospectionUnavailable):
		return Identity{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
	case err != nil:
		return Identity{}, fmt.Errorf("%w: %w", ErrRejected, err)
	}
	return identityOf(authenticator.config.Issuer, authenticator.config.MachineSubjectSuffix, caller), nil
}

func (authenticator *Authenticator) verify(request *http.Request) (sdk.Caller, error) {
	if authenticator.resource != nil {
		return authenticator.verifyAccessToken(request)
	}
	return authenticator.gate.Verify(request)
}

func (authenticator *Authenticator) verifyAccessToken(request *http.Request) (sdk.Caller, error) {
	caller, err := authenticator.resource.Verify(request)
	if err == nil && caller.Credential == sdk.CredentialSession {
		return sdk.Caller{}, errSessionAccessToken
	}
	return caller, err
}
