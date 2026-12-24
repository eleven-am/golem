package gotoolchain

import (
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// Output runs the go command and returns its standard output. When the
// command fails, the error names its arguments and carries the go command's
// standard error, which holds its explanation.
func Output(command *exec.Cmd) ([]byte, error) {
	output, err := command.Output()
	if err == nil {
		return output, nil
	}
	arguments := "go " + strings.Join(command.Args[1:], " ")
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return nil, fmt.Errorf("%s: %w: %s", arguments, err, strings.TrimSpace(string(exit.Stderr)))
	}
	return nil, fmt.Errorf("%s: %w", arguments, err)
}
