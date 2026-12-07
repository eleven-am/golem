//go:build !unix

package main

import (
	"context"
	"fmt"
	"os/exec"
)

func configureCommand(*exec.Cmd, bool) error {
	return fmt.Errorf("workspace verification requires Unix process groups")
}
func cancelCommand(*exec.Cmd, bool) error {
	return fmt.Errorf("workspace verification requires Unix process groups")
}
func finishCommand(int, bool) error { return nil }

func recordExecutionStage(string, int) error {
	return fmt.Errorf("workspace verification requires Unix process groups")
}
func validateExecutionStage(context.Context, string) error {
	return fmt.Errorf("workspace verification requires Unix process groups")
}
