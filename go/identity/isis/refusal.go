package isis

import (
	"errors"
	"net/http"

	sdk "github.com/eleven-am/isis-sdk/go"
)

// refusal is a request a Binding refuses: the status it is refused with, the
// error that refused it, and what a resource answers it with. credential
// marks a failed authentication; anyOfScopes, when not empty, are the scopes
// a token may be issued with to be offered a capability, least-privileged
// first.
type refusal struct {
	status      int
	cause       error
	credential  bool
	anyOfScopes []string
}

func credentialRefusal(err error) *refusal {
	status := http.StatusUnauthorized
	if errors.Is(err, ErrUnavailable) {
		status = http.StatusServiceUnavailable
	}
	return &refusal{status: status, cause: err, credential: true}
}

func admissionRefusal(err error) *refusal {
	var ownership ownershipError
	var missing missingScopeError
	switch {
	case errors.As(err, &ownership):
		return &refusal{status: applicationStatusOf(ownership.cause), cause: err}
	case errors.As(err, &missing):
		return &refusal{status: http.StatusForbidden, cause: err, anyOfScopes: missing.granted}
	default:
		return &refusal{status: applicationStatusOf(err), cause: err}
	}
}

func applicationRefusal(err error) *refusal {
	return &refusal{status: applicationStatusOf(err), cause: err}
}

func applicationStatusOf(err error) int {
	if errors.Is(err, ErrDenied) {
		return http.StatusForbidden
	}
	return http.StatusInternalServerError
}

// answer writes the response for refused. In ModeResource the SDK owns the
// answer to a failed authentication, with its status, body and challenges,
// and to a token that holds none of the granted scopes, with a 403
// insufficient_scope challenge for sdk.RequireAnyScope of the granted scopes, which
// names the first. Every other refusal, and every refusal in ModeGate, is answered
// with its bare status.
func (authenticator *Authenticator) answer(writer http.ResponseWriter, request *http.Request, refused *refusal) {
	resource := authenticator.resource
	switch {
	case resource != nil && refused.credential:
		resource.Refuse(writer, request, refused.cause)
	case resource != nil && len(refused.anyOfScopes) > 0:
		resource.RefuseScope(writer, request, sdk.RequireAnyScope(refused.anyOfScopes...))
	default:
		http.Error(writer, http.StatusText(refused.status), refused.status)
	}
}
