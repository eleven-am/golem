package isis

import (
	"context"
	"errors"
	"net/http"
)

// Resolver maps an admitted Decision to the application's principal type P,
// for example by finding, linking or creating the user the Decision describes.
// It is called once per request, and with an unauthenticated Decision that
// holds no capability for an anonymous request when AllowAnonymous is set.
// Returning an error wrapping ErrDenied refuses the request with 403; any
// other error refuses it with 500.
type Resolver[P any] func(ctx context.Context, decision Decision) (P, error)

// BindOptions configures Bind.
type BindOptions struct {
	// AllowAnonymous passes a request that presents no credential to the
	// Resolver as an unauthenticated Decision. When false such a request is
	// refused with 401.
	AllowAnonymous bool
	// ReportError receives every 500 and 503 failure. Nil discards them.
	ReportError func(*http.Request, error)
}

// Binding authenticates, admits and resolves requests with one Admission and
// carries the resolved principal to Golem. It is safe for concurrent use.
type Binding[P any] struct {
	authenticator *Authenticator
	admission     Admission
	resolve       Resolver[P]
	options       BindOptions
}

type principalKey[P any] struct{ binding *Binding[P] }

// Bind returns a Binding that admits callers with admission and resolves them
// with resolve. It returns an error wrapping ErrConfig for an invalid
// admission.
func Bind[P any](authenticator *Authenticator, admission Admission, resolve Resolver[P], options BindOptions) (*Binding[P], error) {
	if err := admission.validate(); err != nil {
		return nil, err
	}
	return &Binding[P]{authenticator: authenticator, admission: admission, resolve: resolve, options: options}, nil
}

// Middleware authenticates each request, admits it with the Binding's
// Admission, resolves its principal and calls next with a context that
// carries the principal and the Decision's Deadline as its deadline.
//
// A refused ordinary request gets 401, 403, 500 or 503 and next is not
// called. A WebSocket upgrade refused with 401 or 403 is passed to next
// without a principal, so Golem's GraphQL server can close the socket with
// its own unauthenticated code instead of failing the upgrade. next must
// therefore be Golem's GraphQL server, or check PrincipalFromContext itself.
func (binding *Binding[P]) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		upgrade := isWebSocketUpgrade(request)
		decision, err := binding.decide(request, upgrade || acceptsEventStream(request))
		if err != nil {
			binding.refuse(writer, request, next, upgrade, statusOf(err), err)
			return
		}
		principal, err := binding.resolve(request.Context(), decision)
		if err != nil {
			binding.refuse(writer, request, next, upgrade, applicationStatusOf(err), err)
			return
		}
		ctx, cancel := context.WithDeadline(context.WithValue(request.Context(), principalKey[P]{binding}, principal), decision.Deadline)
		defer cancel()
		next.ServeHTTP(writer, request.WithContext(ctx))
	})
}

// PrincipalFromContext returns the principal Middleware resolved for the
// request ctx belongs to. Pass it as the PrincipalFromContext of the
// generated GraphQL configuration.
func (binding *Binding[P]) PrincipalFromContext(ctx context.Context) (P, bool) {
	principal, ok := ctx.Value(principalKey[P]{binding}).(P)
	return principal, ok
}

func (binding *Binding[P]) decide(request *http.Request, live bool) (Decision, error) {
	authenticator := binding.authenticator
	identity, err := authenticator.Authenticate(request)
	if errors.Is(err, ErrNoCredential) && binding.options.AllowAnonymous {
		return Decision{Deadline: authenticator.deadline(Identity{}, live)}, nil
	}
	if err != nil {
		return Decision{}, err
	}
	decision, err := binding.admission.Admit(request.Context(), identity)
	if err != nil {
		return Decision{}, err
	}
	decision.Deadline = authenticator.deadline(identity, live)
	return decision, nil
}

func (binding *Binding[P]) refuse(writer http.ResponseWriter, request *http.Request, next http.Handler, upgrade bool, status int, err error) {
	if status >= http.StatusInternalServerError && binding.options.ReportError != nil {
		binding.options.ReportError(request, err)
	}
	if upgrade && (status == http.StatusUnauthorized || status == http.StatusForbidden) {
		next.ServeHTTP(writer, request)
		return
	}
	if status == http.StatusUnauthorized {
		binding.authenticator.challenge(writer, request, err)
	}
	http.Error(writer, http.StatusText(status), status)
}

func statusOf(err error) int {
	var ownership ownershipError
	switch {
	case errors.As(err, &ownership):
		return applicationStatusOf(ownership.cause)
	case errors.Is(err, ErrNoCredential), errors.Is(err, ErrRejected):
		return http.StatusUnauthorized
	case errors.Is(err, ErrDenied):
		return http.StatusForbidden
	case errors.Is(err, ErrUnavailable):
		return http.StatusServiceUnavailable
	default:
		return http.StatusInternalServerError
	}
}

func applicationStatusOf(err error) int {
	if errors.Is(err, ErrDenied) {
		return http.StatusForbidden
	}
	return http.StatusInternalServerError
}
