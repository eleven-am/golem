package isis

import "time"

// deadline returns when a request's authentication expires. A live request,
// a WebSocket upgrade or any request accepting text/event-stream, is bounded
// by SocketLifetime and an ordinary request by RequestWindow. In ModeResource
// the credential's own expiry, plus Leeway, can end a live request sooner; an
// ordinary request already admitted runs to its window, so an expiring token
// cannot cut a mutation short. With introspection the expiry is the one the
// issuer's introspection response states. A gate assertion's expiry is
// ignored: the proxy signs a fresh one for every request, so it bounds only
// its own verification, not the connection.
func (authenticator *Authenticator) deadline(identity Identity, live bool) time.Time {
	config := authenticator.config
	window := config.RequestWindow
	if live {
		window = config.SocketLifetime
	}
	deadline := config.Clock().Add(window)
	if live && config.Mode == ModeResource && !identity.Caller.Expires.IsZero() {
		if credentialEnd := identity.Caller.Expires.Add(config.Leeway); credentialEnd.Before(deadline) {
			deadline = credentialEnd
		}
	}
	return deadline
}
