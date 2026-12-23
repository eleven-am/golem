package isis

import (
	"fmt"
	"net/http"
	"net/netip"
	"time"

	sdk "github.com/eleven-am/isis-sdk/go"
)

const (
	// DefaultLeeway is the clock skew tolerated when a credential's expiry is
	// checked and when it bounds a request deadline.
	DefaultLeeway = 30 * time.Second
	// DefaultSocketLifetime is how long a live connection admitted by Bind, a
	// WebSocket or a server-sent event stream, may last before Golem closes it
	// as unauthenticated.
	DefaultSocketLifetime = 10 * time.Minute
	// MinimumSocketLifetime is the smallest accepted Config.SocketLifetime.
	MinimumSocketLifetime = time.Minute
	// DefaultRequestWindow is the longest deadline Bind gives an ordinary
	// request, whatever its credential's expiry.
	DefaultRequestWindow = 15 * time.Minute
)

// Mode selects which credential an Authenticator verifies.
type Mode int

const (
	// ModeGate verifies the assertion the isis forward-auth proxy signs for
	// every request it allows. The request must arrive from a trusted proxy.
	ModeGate Mode = iota + 1
	// ModeResource verifies a JWT OAuth access token presented as a Bearer or
	// DPoP credential to a protected API. Opaque tokens are rejected.
	ModeResource
)

// Config configures Open.
type Config struct {
	// Issuer is the isis issuer URL, such as https://isis.example. Required.
	Issuer string
	// Mode selects gate assertions or resource access tokens. Required.
	Mode Mode
	// Audience is the application origin the proxy asserts for in ModeGate,
	// or the resource URI tokens are issued for in ModeResource. Required.
	Audience string
	// Origin is the browser origin allowed in a request's Origin header in
	// ModeGate. A request with a different, non-empty Origin is rejected.
	// Origins are compared after lowercasing the scheme and host and dropping
	// a default port and a trailing slash. Empty means the origin of Audience.
	Origin string
	// TrustedProxies are the network prefixes the forward-auth proxy connects
	// from. ModeGate requires at least one, and rejects an assertion that
	// arrives from any other peer address. The peer is the request's
	// RemoteAddr, so no middleware that rewrites RemoteAddr from forwarding
	// headers may run before Bind. Unused in ModeResource.
	TrustedProxies []netip.Prefix
	// Profile selects the token rules of the issuer. Nil means
	// sdk.ProfileIsis.
	Profile *sdk.Profile
	// MachineSubjectSuffix marks callers whose subject ends with it as
	// machines, for issuers that do not state a service kind. Empty disables
	// the rule; callers of kind service are always machines.
	MachineSubjectSuffix string
	// Leeway is the clock skew tolerated on expiry. Zero means DefaultLeeway.
	Leeway time.Duration
	// SocketLifetime bounds a WebSocket upgrade, or any request whose Accept
	// header names text/event-stream, admitted by Bind. The client chooses
	// it by that header, so it need not be shorter or longer than
	// RequestWindow. Zero means DefaultSocketLifetime; smaller than
	// MinimumSocketLifetime is invalid.
	SocketLifetime time.Duration
	// RequestWindow bounds the deadline of an ordinary request. Zero means
	// DefaultRequestWindow.
	RequestWindow time.Duration
	// HTTPClient performs discovery and key fetches. Nil means the SDK
	// default client.
	HTTPClient *http.Client
	// Clock returns the current time. Nil means time.Now.
	Clock func() time.Time
	// AllowInsecureIssuer permits an http:// issuer, for local development
	// and tests only.
	AllowInsecureIssuer bool
}

func (config Config) normalized() (Config, error) {
	if config.Issuer == "" || config.Audience == "" {
		return Config{}, fmt.Errorf("%w: Issuer and Audience are required", ErrConfig)
	}
	if config.Mode != ModeGate && config.Mode != ModeResource {
		return Config{}, fmt.Errorf("%w: Mode must be ModeGate or ModeResource", ErrConfig)
	}
	if config.Mode == ModeGate && len(config.TrustedProxies) == 0 {
		return Config{}, fmt.Errorf("%w: ModeGate requires TrustedProxies", ErrConfig)
	}
	if config.Origin == "" {
		config.Origin = config.Audience
	}
	config.Origin = canonicalOrigin(config.Origin)
	if config.Leeway == 0 {
		config.Leeway = DefaultLeeway
	}
	if config.SocketLifetime == 0 {
		config.SocketLifetime = DefaultSocketLifetime
	}
	if config.RequestWindow == 0 {
		config.RequestWindow = DefaultRequestWindow
	}
	if config.Leeway < 0 || config.RequestWindow < 0 || config.SocketLifetime < MinimumSocketLifetime {
		return Config{}, fmt.Errorf("%w: Leeway and RequestWindow must not be negative and SocketLifetime must be at least %s", ErrConfig, MinimumSocketLifetime)
	}
	if config.Clock == nil {
		config.Clock = time.Now
	}
	return config, nil
}

func (config Config) sdkOptions() []sdk.Option {
	profile := sdk.ProfileIsis()
	if config.Profile != nil {
		profile = *config.Profile
	}
	options := []sdk.Option{sdk.WithProfile(profile), sdk.WithLeeway(config.Leeway), sdk.WithClock(config.Clock)}
	if config.HTTPClient != nil {
		options = append(options, sdk.WithHTTPClient(config.HTTPClient))
	}
	if config.AllowInsecureIssuer {
		options = append(options, sdk.WithAllowInsecureRequests())
	}
	return options
}
