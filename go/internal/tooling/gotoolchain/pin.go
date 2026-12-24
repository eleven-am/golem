package gotoolchain

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

// pin is the resolved Go release every go command runs: its GOROOT and the
// environment entries that select it.
type pin struct {
	goroot      string
	environment []string
}

var pinned = sync.OnceValues(pinProcess)

// Pin makes every go command this process starts from now on run the Go
// release linked into this binary, including the commands that libraries start
// through PATH. It changes the process environment once: the release's GOROOT,
// its bin directory first in PATH, and GOTOOLCHAIN=local so that no go.mod or
// go.work toolchain line selects another release. The first call decides the
// outcome for the process; it fails when the release is not a supported,
// installed Go release.
func Pin() error {
	_, err := pinned()
	return err
}

// PinnedEnvironment pins the process and returns the complete environment of a
// go command: the process environment, then overrides in NAME=value form, then
// the pin, which overrides cannot replace. A later entry for a name wins, as it
// does for os/exec.
func PinnedEnvironment(overrides []string) ([]string, error) {
	resolved, err := pinned()
	if err != nil {
		return nil, err
	}
	return resolved.environmentWith(overrides), nil
}

// Command pins the process and returns the pinned release's go command with
// the given arguments and the environment PinnedEnvironment(overrides). It runs
// that release's go binary by path, whatever PATH holds when it runs.
func Command(ctx context.Context, overrides []string, arguments ...string) (*exec.Cmd, error) {
	resolved, err := pinned()
	if err != nil {
		return nil, err
	}
	command := exec.CommandContext(ctx, filepath.Join(resolved.goroot, "bin", "go"), arguments...)
	command.Env = resolved.environmentWith(overrides)
	return command, nil
}

func (resolved pin) environmentWith(overrides []string) []string {
	environment := append(os.Environ(), overrides...)
	return append(environment, resolved.environment...)
}

func pinProcess() (pin, error) {
	goroot, err := locate(runtime.Version())
	if err != nil {
		return pin{}, err
	}
	resolved := pin{goroot: goroot, environment: []string{
		"GOROOT=" + goroot,
		"GOTOOLCHAIN=local",
		"PATH=" + filepath.Join(goroot, "bin") + string(os.PathListSeparator) + os.Getenv("PATH"),
	}}
	for _, entry := range resolved.environment {
		name, value, _ := strings.Cut(entry, "=")
		if err := os.Setenv(name, value); err != nil {
			return pin{}, fmt.Errorf("pin %s for %s: %w", name, runtime.Version(), err)
		}
	}
	return resolved, nil
}
