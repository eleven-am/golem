//go:build unix

package main

import (
	"errors"
	"syscall"
	"testing"
)

func TestProcessGroupReconcilesDeniedSignalOnlyAfterConfirmedAbsence(t *testing.T) {
	calls := 0
	err := finishProcessGroup(1234, func(group int, signal syscall.Signal) error {
		if group != -1234 {
			t.Fatalf("group=%d", group)
		}
		calls++
		if calls == 1 {
			if signal != syscall.SIGTERM {
				t.Fatalf("signal=%v", signal)
			}
			return syscall.EPERM
		}
		if signal != 0 {
			t.Fatalf("escalated after denial: %v", signal)
		}
		return syscall.ESRCH
	})
	if err != nil || calls != 2 {
		t.Fatalf("denial reconciliation calls=%d error=%v", calls, err)
	}
}

func TestProcessGroupRetainsPersistentDenialWithoutEscalating(t *testing.T) {
	calls := 0
	err := finishProcessGroup(1234, func(group int, signal syscall.Signal) error {
		calls++
		if calls == 1 {
			if signal != syscall.SIGTERM {
				t.Fatalf("signal=%v", signal)
			}
		} else if signal != 0 {
			t.Fatalf("escalated after denial: %v", signal)
		}
		return syscall.EPERM
	})
	if !errors.Is(err, syscall.EPERM) || calls < 2 {
		t.Fatalf("persistent denial calls=%d error=%v", calls, err)
	}
}
