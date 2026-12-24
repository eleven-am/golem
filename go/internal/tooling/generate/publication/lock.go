package publication

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

type lockMode int

const (
	exclusiveLock lockMode = iota
	sharedLock
)

type generationLock struct {
	file   *os.File
	unlock func() error
}

// acquireLock takes the exclusive generation lock of moduleDir, creating the
// lock file and its directory when they do not exist yet. It fails at once
// when another process holds the lock.
func acquireLock(moduleDir string) (*generationLock, error) {
	path := filepath.Join(moduleDir, filepath.FromSlash(lockPath))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	return lockFile(file, exclusiveLock)
}

// acquireSharedLock takes the generation lock of moduleDir shared, so that no
// publication runs while it is held, and never creates or writes anything.
// A module without a lock file has never started a publication and yields a
// lock that holds nothing. It fails at once when a publication holds the lock.
func acquireSharedLock(moduleDir string) (*generationLock, error) {
	file, err := os.Open(filepath.Join(moduleDir, filepath.FromSlash(lockPath)))
	if errors.Is(err, os.ErrNotExist) {
		return &generationLock{}, nil
	}
	if err != nil {
		return nil, err
	}
	return lockFile(file, sharedLock)
}

func lockFile(file *os.File, mode lockMode) (*generationLock, error) {
	unlock, err := lockGenerationFile(file, mode)
	if err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("another generation process holds %s", lockPath)
	}
	return &generationLock{file: file, unlock: unlock}, nil
}

func (lock *generationLock) close() {
	if lock.file == nil {
		return
	}
	_ = lock.unlock()
	_ = lock.file.Close()
}
