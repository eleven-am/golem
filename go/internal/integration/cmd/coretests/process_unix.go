//go:build unix

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func configureCommand(command *exec.Cmd, ownsGroup bool) error {
	if ownsGroup {
		command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	}
	return nil
}

func cancelCommand(command *exec.Cmd, ownsGroup bool) error {
	if !ownsGroup {
		return command.Process.Signal(syscall.SIGTERM)
	}
	err := syscall.Kill(-command.Process.Pid, syscall.SIGTERM)
	if errors.Is(err, syscall.ESRCH) {
		return os.ErrProcessDone
	}
	return err
}

func finishCommand(group int, ownsGroup bool) error {
	if !ownsGroup || group <= 0 {
		return nil
	}
	return finishProcessGroup(group, syscall.Kill)
}

func finishProcessGroup(group int, signalGroup func(int, syscall.Signal) error) error {
	for _, stage := range []struct {
		signal syscall.Signal
		grace  time.Duration
	}{{syscall.SIGTERM, 5 * time.Second}, {syscall.SIGKILL, 5 * time.Second}} {
		signalErr := signalGroup(-group, stage.signal)
		if errors.Is(signalErr, syscall.ESRCH) {
			return nil
		}
		if signalErr != nil && !errors.Is(signalErr, syscall.EPERM) {
			return fmt.Errorf("stop verification process group %d: %w", group, signalErr)
		}
		denial := signalErr
		deadline := time.Now().Add(stage.grace)
		for time.Now().Before(deadline) {
			if err := signalGroup(-group, 0); errors.Is(err, syscall.ESRCH) {
				return nil
			} else if errors.Is(err, syscall.EPERM) {
				if denial == nil {
					denial = err
				}
			} else if err != nil {
				return err
			}
			time.Sleep(20 * time.Millisecond)
		}
		if denial != nil {
			return fmt.Errorf("observe verification process group %d after denial: %w", group, denial)
		}
	}
	return fmt.Errorf("verification process group %d did not stop", group)
}

func recordExecutionStage(stage string, group int) error {
	pending := filepath.Join(stage, "group.pending")
	if err := os.WriteFile(pending, []byte(strconv.Itoa(group)), 0600); err != nil {
		return err
	}
	return os.Rename(pending, filepath.Join(stage, "group"))
}

func validateExecutionStage(ctx context.Context, stage string) error {
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for {
		encoded, err := os.ReadFile(filepath.Join(stage, "group"))
		if err == nil {
			group, err := strconv.Atoi(strings.TrimSpace(string(encoded)))
			if err != nil || group <= 0 || group != syscall.Getpgrp() {
				return fmt.Errorf("verification stage does not belong to this process group")
			}
			return nil
		}
		if !os.IsNotExist(err) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return fmt.Errorf("verification stage owner did not publish its process group")
		case <-time.After(10 * time.Millisecond):
		}
	}
}
