package isis

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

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
		authenticator.resource, err = issuer.Resource(sdk.ResourceConfig{URI: config.Audience, Audience: config.Audience})
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrConfig, err)
	}
	return authenticator, nil
}

// Authenticate verifies the credential request presents and returns its
// Identity. It returns ErrNoCredential when the request presents none, an
// error wrapping ErrRejected when the credential is invalid or, in ModeGate,
// arrives from an untrusted peer or with a foreign Origin header, and an error
// wrapping ErrUnavailable when the issuer's keys or replay protection cannot
// be reached. In ModeGate the peer and Origin are checked before the assertion
// is verified.
func (authenticator *Authenticator) Authenticate(request *http.Request) (Identity, error) {
	caller, err := authenticator.verify(request)
	switch {
	case errors.Is(err, sdk.ErrNoCredential):
		return Identity{}, ErrNoCredential
	case errors.Is(err, sdk.ErrKeysUnavailable), errors.Is(err, sdk.ErrReplayUnavailable):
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
		return authenticator.resource.Verify(request)
	}
	if request.Header.Get(assertionHeader) == "" {
		return sdk.Caller{}, sdk.ErrNoCredential
	}
	if err := authenticator.checkGatePath(request); err != nil {
		return sdk.Caller{}, err
	}
	return authenticator.gate.Verify(request)
}

func (authenticator *Authenticator) checkGatePath(request *http.Request) error {
	if origin := request.Header.Get("Origin"); origin != "" && canonicalOrigin(origin) != authenticator.config.Origin {
		return fmt.Errorf("%w: foreign origin %q", ErrRejected, origin)
	}
	if !fromTrustedPeer(request, authenticator.config.TrustedProxies) {
		return fmt.Errorf("%w: the assertion did not arrive from a trusted proxy", ErrRejected)
	}
	return nil
}

func (authenticator *Authenticator) challenge(writer http.ResponseWriter, request *http.Request, err error) {
	if authenticator.resource == nil {
		return
	}
	metadata := quoteChallengeValue(authenticator.resource.MetadataURL())
	if errors.Is(err, ErrNoCredential) {
		writer.Header().Set("WWW-Authenticate", "Bearer resource_metadata="+metadata)
		return
	}
	writer.Header().Set("WWW-Authenticate", presentedScheme(request)+` error="invalid_token", resource_metadata=`+metadata)
}

func quoteChallengeValue(value string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(value) + `"`
}
