package upsert

import (
	"errors"

	"github.com/eleven-am/golem/go/internal/mutation/rowlock"
	providerfault "github.com/eleven-am/golem/go/internal/provider/fault"
)

func ClassifyProviderFault(err error, classifier providerfault.Classifier) providerfault.Kind {
	var conflict *rowlock.ConflictError
	var contention *rowlock.ContentionError
	if errors.As(err, &conflict) || errors.As(err, &contention) {
		return providerfault.Interference
	}
	if classifier == nil {
		return providerfault.None
	}
	return classifier.ClassifyProviderFault(err)
}

func untrustedRetryCause(err error) bool {
	var untrusted interface{ UntrustedRetryCause() }
	return errors.As(err, &untrusted)
}
