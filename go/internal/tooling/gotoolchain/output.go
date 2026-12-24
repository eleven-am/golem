package gotoolchain

import (
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// CommandError is a go command that failed: its arguments, the error it
// failed with, and its standard error, which holds the go command's own
// explanation when it ran.
type CommandError struct {
	Arguments []string
	Err       error
	Stderr    string
}

// Error names the command, its failure and its explanation.
func (failure *CommandError) Error() string {
	arguments := "go " + strings.Join(failure.Arguments, " ")
	if failure.Stderr == "" {
		return fmt.Sprintf("%s: %v", arguments, failure.Err)
	}
	return fmt.Sprintf("%s: %v: %s", arguments, failure.Err, failure.Stderr)
}

// Unwrap returns the error the command failed with.
func (failure *CommandError) Unwrap() error {
	return failure.Err
}

// Output runs the go command and returns its standard output. When the
// command fails, the error is a *CommandError.
func Output(command *exec.Cmd) ([]byte, error) {
	output, err := command.Output()
	if err == nil {
		return output, nil
	}
	failure := &CommandError{Arguments: command.Args[1:], Err: err}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		failure.Stderr = strings.TrimSpace(string(exit.Stderr))
	}
	return nil, failure
}
