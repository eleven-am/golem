package handle

import (
	"context"
	"errors"
	"sync/atomic"

	"github.com/eleven-am/golem/go/golem"
	"github.com/jmoiron/sqlx"
)

// MutationWriterAdmission coordinates writers for one verified SQLite session.
type MutationWriterAdmission interface {
	AcquireMutationWriter(context.Context) (func(), error)
}

// ErrMutationWriterReentry identifies a standalone write inside an admitted writer's scope.
var ErrMutationWriterReentry = errors.New("standalone write would wait on the current SQLite transaction; use its bound executor")

type writerLeaseKey struct{}

// MutationWriterLease marks a live writer on a particular connection pool.
type MutationWriterLease struct {
	database *sqlx.DB
	active   atomic.Bool
}

type writerLeaseScope struct {
	lease  *MutationWriterLease
	parent *writerLeaseScope
}

// AcquireScopedMutationWriter admits a writer and returns the lease and its release.
func AcquireScopedMutationWriter(ctx context.Context, database *sqlx.DB, admission MutationWriterAdmission) (*MutationWriterLease, func(), error) {
	if admission == nil {
		return nil, func() {}, nil
	}
	if err := RefuseMutationWriterReentry(ctx, database); err != nil {
		return nil, nil, err
	}
	release, err := admission.AcquireMutationWriter(ctx)
	if err != nil {
		return nil, nil, err
	}
	lease := &MutationWriterLease{database: database}
	lease.active.Store(true)
	return lease, func() {
		if lease.active.Swap(false) {
			release()
		}
	}, nil
}

// Context carries the lease's ownership into callbacks for this writer.
func (lease *MutationWriterLease) Context(ctx context.Context) context.Context {
	if lease == nil || ctx == nil {
		return ctx
	}
	parent, _ := ctx.Value(writerLeaseKey{}).(*writerLeaseScope)
	if parent != nil && parent.lease == lease {
		return ctx
	}
	return context.WithValue(ctx, writerLeaseKey{}, &writerLeaseScope{lease: lease, parent: parent})
}

// RefuseMutationWriterReentry only checks ownership carried by this call's
// context. Calls on unrelated contexts still follow normal writer admission.
func RefuseMutationWriterReentry(ctx context.Context, database *sqlx.DB) error {
	if ctx == nil || database == nil {
		return nil
	}
	scope, _ := ctx.Value(writerLeaseKey{}).(*writerLeaseScope)
	for ; scope != nil; scope = scope.parent {
		if scope.lease.database == database && scope.lease.active.Load() {
			return golem.RuntimeOperationError(golem.CodeBadUserInput, "transaction", golem.ModelID{}, golem.FieldID{}, ErrMutationWriterReentry.Error(), ErrMutationWriterReentry)
		}
	}
	return nil
}
