package runtime

import (
	"fmt"

	"github.com/eleven-am/golem/go/golem"
)

// ResolveAppExtension returns the application's implementation bound to an
// extension declaration. It is called by generated code; applications do not
// call it directly.
func ResolveAppExtension[P, A, F any](app *App[P, A], declaration F) (F, error) {
	if app == nil {
		var zero F
		return zero, fmt.Errorf("extension application is unavailable")
	}
	return golem.RuntimeResolveExtension(app.extensionBindings, declaration)
}

// ResolveCallerExtension is ResolveAppExtension for the application behind
// caller. It is called by generated code; applications do not call it directly.
func ResolveCallerExtension[P, A, F any](caller *Caller[P, A], declaration F) (F, error) {
	if caller == nil {
		var zero F
		return zero, fmt.Errorf("extension caller is unavailable")
	}
	return ResolveAppExtension(caller.app, declaration)
}
