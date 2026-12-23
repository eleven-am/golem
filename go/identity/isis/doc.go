// Package isis connects a Golem application to the isis identity provider.
//
// An Authenticator verifies the credential an HTTP request carries, either a
// gate assertion signed for requests that passed the isis forward-auth proxy
// (ModeGate) or an OAuth access token presented to a protected API
// (ModeResource). Admission then turns the verified Identity into a Decision
// for one Surface: whether the caller may use it, with which Access, and which
// application role its groups grant. Access is reported, not enforced; the
// application's policies enforce it through its principal. Bind wraps both behind one HTTP
// middleware that resolves the application's own principal type, gives the
// request the credential deadline Golem requires, and exposes the principal
// through PrincipalFromContext for the generated GraphQL configuration.
//
// The package owns verification, deadlines and admission. The application
// keeps everything that touches its own data: finding, linking or creating the
// user a Decision describes, its role and principal types, and any session it
// issues after sign-in.
package isis
