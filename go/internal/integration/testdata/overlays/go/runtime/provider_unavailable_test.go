package runtime

import (
	"errors"
	"testing"

	"github.com/eleven-am/golem/go/golem"
	mutationupsert "github.com/eleven-am/golem/go/internal/mutation/upsert"
	providerfault "github.com/eleven-am/golem/go/internal/provider/fault"
)

type fixedFaultClassifier providerfault.Kind

func (classifier fixedFaultClassifier) ClassifyProviderFault(error) providerfault.Kind {
	return providerfault.Kind(classifier)
}

func TestUnavailableProviderFaultIsNotInterference(t *testing.T) {
	unavailable := fixedFaultClassifier(providerfault.Unavailable)
	cause := errors.New("connection refused")
	if providerInterference(cause, unavailable) {
		t.Fatal("transaction retry treated an unavailable database as interference")
	}
	if readFaultCode(cause, unavailable) != golem.CodeBadUserInput {
		t.Fatalf("read fault code for an unavailable database = %s", readFaultCode(cause, unavailable))
	}
	if mutationupsert.RetryableInterference(cause, unavailable) || mutationupsert.Interference(cause, unavailable) {
		t.Fatal("upsert retry treated an unavailable database as interference")
	}
	if mutationupsert.UniqueCollision(cause, unavailable) {
		t.Fatal("upsert treated an unavailable database as a unique collision")
	}
	if scalarMutationProviderFailureKind(cause, unavailable) != scalarMutationProvider {
		t.Fatal("scalar mutation reported an unavailable database as a conflict")
	}
}

func TestInterferenceProviderFaultStillRetriesAndConflicts(t *testing.T) {
	interference := fixedFaultClassifier(providerfault.Interference)
	cause := errors.New("serialization failure")
	if !providerInterference(cause, interference) || !mutationupsert.RetryableInterference(cause, interference) {
		t.Fatal("interference is no longer retried")
	}
	if scalarMutationProviderFailureKind(cause, interference) != scalarMutationConflict {
		t.Fatal("interference is no longer reported as a conflict")
	}
}
