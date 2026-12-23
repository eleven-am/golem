package isis

import "errors"

var (
	// ErrConfig reports an invalid Config, Admission or Surface.
	ErrConfig = errors.New("isis: invalid configuration")
	// ErrNoCredential reports a request that presented no credential at all.
	ErrNoCredential = errors.New("isis: no credential presented")
	// ErrRejected reports a credential that failed verification, arrived from
	// an untrusted peer or carried a foreign Origin header.
	ErrRejected = errors.New("isis: credential rejected")
	// ErrDenied reports a verified caller that Admission or the application's
	// Resolver refused. A Resolver may wrap it to refuse a caller with 403.
	ErrDenied = errors.New("isis: access denied")
	// ErrUnavailable reports that the issuer's signing keys or the replay
	// protection could not be reached, so no decision could be made.
	ErrUnavailable = errors.New("isis: identity provider unavailable")
)
