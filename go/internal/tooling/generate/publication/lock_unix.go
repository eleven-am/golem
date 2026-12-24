//go:build !windows

package publication

import (
	"os"
	"syscall"
)

func lockGenerationFile(file *os.File, mode lockMode) (func() error, error) {
	operation := syscall.LOCK_EX
	if mode == sharedLock {
		operation = syscall.LOCK_SH
	}
	if err := syscall.Flock(int(file.Fd()), operation|syscall.LOCK_NB); err != nil {
		return nil, err
	}
	return func() error {
		return syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
	}, nil
}
