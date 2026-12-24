package publication

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// ErrInterrupted reports that a publication was interrupted and its journal
// is still pending in the module. Read-only commands never recover it; a
// publishing command such as golem generate does.
var ErrInterrupted = errors.New("an interrupted generation is pending")

// SettledLock is the shared generation lock a read-only command holds while it
// reads a settled publication, so that no publication starts before it is
// released.
type SettledLock struct {
	lock *generationLock
}

// Release releases the lock. Release is safe on a nil SettledLock.
func (settled *SettledLock) Release() {
	if settled == nil {
		return
	}
	settled.lock.close()
}

// RequireSettled takes the generation lock of moduleDir shared and returns it
// held once moduleDir holds a settled publication that a read-only command may
// read; the caller releases it when it has finished reading. It never writes.
// It fails when a publication holds the lock, and with ErrInterrupted when an
// interrupted publication journal is pending.
func RequireSettled(ctx context.Context, moduleDir string) (*SettledLock, error) {
	lock, err := settledReadLock(ctx, moduleDir)
	if err != nil {
		return nil, err
	}
	return &SettledLock{lock: lock}, nil
}

// settledReadLock takes the shared generation lock of moduleDir and returns
// it held once no interrupted publication journal is pending.
func settledReadLock(ctx context.Context, moduleDir string) (*generationLock, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	absolute, err := filepath.Abs(moduleDir)
	if err != nil {
		return nil, err
	}
	lock, err := acquireSharedLock(absolute)
	if err != nil {
		return nil, err
	}
	_, err = os.Lstat(filepath.Join(absolute, filepath.FromSlash(journalPath)))
	if errors.Is(err, os.ErrNotExist) {
		return lock, nil
	}
	lock.close()
	if err != nil {
		return nil, fmt.Errorf("read generation journal: %w", err)
	}
	return nil, fmt.Errorf("%w (%s); run golem generate to recover it", ErrInterrupted, journalPath)
}

// check compares the prospective publication with moduleDir under the shared
// generation lock, without writing, and fails when any artifact is stale.
func check(ctx context.Context, moduleDir, manifestPath string, request Request) (Result, error) {
	lock, err := settledReadLock(ctx, moduleDir)
	if err != nil {
		return Result{}, err
	}
	defer lock.close()
	previous, previousBytes, err := readManifest(moduleDir, manifestPath)
	if err != nil {
		return Result{}, err
	}
	_, result, err := makePlan(moduleDir, manifestPath, previous, previousBytes, request)
	if err != nil {
		return Result{}, err
	}
	result.Checked = true
	if len(result.Changed) != 0 || len(result.Stale) != 0 {
		return result, fmt.Errorf("generated artifacts are stale: changed=%v stale=%v", result.Changed, result.Stale)
	}
	return result, nil
}
