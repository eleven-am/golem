package golem

import "context"

type noCredentialExpiryKey struct{}

// WithoutCredentialExpiry returns a copy of ctx that marks the principal it
// carries as having no credential expiry, so EventLimits.RevalidateEvery
// bounds its live socket instead of a context deadline. Set it only in
// server-side code that resolves the principal, such as API-key
// authentication; golem never reads the mark from client input.
func WithoutCredentialExpiry(ctx context.Context) context.Context {
	return context.WithValue(ctx, noCredentialExpiryKey{}, true)
}

// HasNoCredentialExpiry reports whether ctx carries the
// WithoutCredentialExpiry mark.
func HasNoCredentialExpiry(ctx context.Context) bool {
	marked, _ := ctx.Value(noCredentialExpiryKey{}).(bool)
	return marked
}
