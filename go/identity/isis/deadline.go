package isis

import (
	"time"

	sdk "github.com/eleven-am/isis-sdk/go"
)

// deadline returns when a request's authentication expires. A live request,
// a WebSocket upgrade or any request accepting text/event-stream, is bounded
// by SocketLifetime and an ordinary request by RequestWindow. The
// credential's own end, plus Leeway, can end a live request sooner; an
// ordinary request already admitted runs to its window, so an expiring
// credential cannot cut a mutation short. In ModeResource that end is the
// access token's expiry, which with introspection is the one the issuer's
// introspection response states. In ModeGate it is the Caller's
// CredentialExpires, which the proxy states when it knows it; the
// assertion's own expiry is ignored, because the proxy signs a fresh one for
// every request and it bounds only its own verification.
func (authenticator *Authenticator) deadline(identity Identity, live bool) time.Time {
	config := authenticator.config
	window := config.RequestWindow
	if live {
		window = config.SocketLifetime
	}
	deadline := config.Clock().Add(window)
	if credentialEnd := credentialExpiry(config.Mode, identity.Caller); live && !credentialEnd.IsZero() {
		if bounded := credentialEnd.Add(config.Leeway); bounded.Before(deadline) {
			deadline = bounded
		}
	}
	return deadline
}

func credentialExpiry(mode Mode, caller sdk.Caller) time.Time {
	if mode == ModeGate {
		return caller.CredentialExpires
	}
	return caller.Expires
}
