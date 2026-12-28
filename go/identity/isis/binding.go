package isis

import (
	"context"
	"errors"
	"net/http"
)

// Resolver maps an admitted Decision to the application's principal type P,
// for example by finding, linking or creating the user the Decision describes.
// ctx is the request's context bounded by Decision.Deadline. It is called
// once per request, and with an unauthenticated Decision that
// holds no capability for an anonymous request when AllowAnonymous is set.
// Returning an error wrapping ErrDenied refuses the request with 403; any
// other error refuses it with 500.
type Resolver[P any] func(ctx context.Context, decision Decision) (P, error)

// BindOptions configures Bind.
type BindOptions struct {
	// AllowAnonymous passes a request that presents no credential to the
	// Resolver as an unauthenticated Decision. When false such a request is
	// refused with 401. In ModeGate a non-empty identity header without an
	// assertion is refused even when anonymous requests are allowed.
	// Middleware adds Cookie and Authorization to Vary when enabled.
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

// Bind returns a Binding that admits callers with a copy of admission, so a
// later change to the caller's Scopes or Requirements has no effect, and
// resolves them with resolve. It validates admission once and returns an
// error wrapping ErrConfig when it is invalid.
func Bind[P any](authenticator *Authenticator, admission Admission, resolve Resolver[P], options BindOptions) (*Binding[P], error) {
	admission = admission.cloned()
	if err := admission.validate(); err != nil {
		return nil, err
	}
	return &Binding[P]{authenticator: authenticator, admission: admission, resolve: resolve, options: options}, nil
}

// Middleware authenticates each request, admits it with the Binding's
// Admission, resolves its principal and calls next with a context that
// carries the principal. Admission, IsOwner, the Resolver and next all run
// under the request's context bounded by the Decision's Deadline.
//
// A refused ordinary request gets 401, 403, 500 or 503 and next is not
// called. A WebSocket upgrade refused with 401 or 403 is passed to next
// without a principal, so Golem's GraphQL server can close the socket with
// its own unauthenticated code instead of failing the upgrade. next must
// therefore be Golem's GraphQL server, or check PrincipalFromContext itself.
func (binding *Binding[P]) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if binding.options.AllowAnonymous {
			writer.Header().Add("Vary", "Cookie, Authorization")
		}
		upgrade := isWebSocketUpgrade(request)
		identity, anonymous, refused := binding.authenticate(request)
		if refused != nil {
			binding.refuse(writer, request, next, upgrade, refused)
			return
		}
		deadline := binding.authenticator.deadline(identity, upgrade || acceptsEventStream(request))
		ctx, cancel := context.WithDeadline(request.Context(), deadline)
		defer cancel()
		decision, refused := binding.admit(ctx, identity, anonymous)
		if refused != nil {
			binding.refuse(writer, request, next, upgrade, refused)
			return
		}
		decision.Deadline = deadline
		principal, err := binding.resolve(ctx, decision)
		if err != nil {
			binding.refuse(writer, request, next, upgrade, applicationRefusal(err))
			return
		}
		next.ServeHTTP(writer, request.WithContext(context.WithValue(ctx, principalKey[P]{binding}, principal)))
	})
}

// PrincipalFromContext returns the principal Middleware resolved for the
// request ctx belongs to. Pass it as the PrincipalFromContext of the
// generated GraphQL configuration.
func (binding *Binding[P]) PrincipalFromContext(ctx context.Context) (P, bool) {
	principal, ok := ctx.Value(principalKey[P]{binding}).(P)
	return principal, ok
}

func (binding *Binding[P]) authenticate(request *http.Request) (Identity, bool, *refusal) {
	auth := binding.authenticator
	var identity Identity
	var err error
	if binding.options.AllowAnonymous && auth.gate != nil {
		caller, present, verifyErr := auth.gate.VerifyOptional(request)
		if verifyErr == nil && !present {
			return Identity{}, true, nil
		}
		identity, err = auth.identity(caller, verifyErr)
	} else {
		identity, err = auth.Authenticate(request)
		if binding.options.AllowAnonymous && errors.Is(err, ErrNoCredential) {
			return Identity{}, true, nil
		}
	}
	if err != nil {
		return Identity{}, false, credentialRefusal(err)
	}
	return identity, false, nil
}

func (binding *Binding[P]) admit(ctx context.Context, identity Identity, anonymous bool) (Decision, *refusal) {
	if anonymous {
		return Decision{}, nil
	}
	decision, err := binding.admission.admit(ctx, identity)
	if err != nil {
		return Decision{}, admissionRefusal(err)
	}
	return decision, nil
}

func (binding *Binding[P]) refuse(writer http.ResponseWriter, request *http.Request, next http.Handler, upgrade bool, refused *refusal) {
	if refused.status >= http.StatusInternalServerError && binding.options.ReportError != nil {
		binding.options.ReportError(request, refused.cause)
	}
	if upgrade && (refused.status == http.StatusUnauthorized || refused.status == http.StatusForbidden) {
		next.ServeHTTP(writer, request)
		return
	}
	binding.authenticator.answer(writer, request, refused)
}
