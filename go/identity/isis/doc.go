// Package isis connects a Golem application to the isis identity provider.
//
// An Authenticator verifies the credential an HTTP request carries, either a
// gate assertion signed for requests that passed the isis forward-auth proxy
// (ModeGate) or an OAuth access token presented to a protected API
// (ModeResource). Admission then turns the verified Identity into a Decision:
// whether the caller is admitted and which of the application's capabilities
// it holds. A credential offers capabilities, a browser session through
// Admission.Session within its entitlement scopes and any other credential,
// such as an access token or a gate assertion for a personal key, through its
// scopes, and Requirements withhold the ones the caller's groups or ownership
// do not allow. Capabilities are reported, not enforced; the application's policies
// enforce them through its principal and actor. Bind wraps both behind one
// HTTP middleware that resolves the application's own principal type, gives
// the request the credential deadline Golem requires, and exposes the
// principal through PrincipalFromContext for the generated GraphQL
// configuration.
//
// The package owns verification, deadlines and admission. The application
// keeps everything that touches its own data: finding, linking or creating the
// user a Decision describes, its capability constants and principal type,
// who its owners are, and any session it issues after sign-in.
package isis
