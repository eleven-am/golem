package mutation

import (
	"testing"

	compileerr "github.com/eleven-am/golem/go/internal/bindingerr"
	compilerir "github.com/eleven-am/golem/go/internal/compiler/ir"
)

func TestImmutablePrimaryKeyIsAcceptedOnCreateAndRefusedOnUpdate(t *testing.T) {
	_, plain := mutationCompilation()
	mutable, ids := systemModeBinder(t, plain.id, compilerir.ModeVisible)
	update := object("where", object("id", int32(7)), "data", object("id", object("set", int32(8))))
	if _, err := mutable.LowerValues(Update, ids.user, update, nil); err != nil {
		t.Fatalf("a mutable primary key is updatable: %v", err)
	}
	binder, _ := systemModeBinder(t, plain.id, compilerir.ModeVisible, compilerir.ModeImmutable)
	if _, err := binder.LowerValues(Create, ids.user, object("data", object("id", int32(7))), nil); err != nil {
		t.Fatalf("create refused a client-chosen immutable key: %v", err)
	}
	_, err := binder.LowerValues(Update, ids.user, update, nil)
	assertRefusal(t, err, refusal{"immutable-primary-key-update", compileerr.KindFieldUnavailable, "Input data.id on User is not available for this operation", "data.id"})
}
