package gotoolchain

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// Problem is one setting of the environment golem runs the go command in that
// makes the go command fail: the setting, why it is unusable, and the remedy.
type Problem struct {
	Setting string
	Cause   error
	Remedy  string
}

// Error names the setting and why it is unusable.
func (problem Problem) Error() string {
	return problem.Setting + " is unusable: " + problem.Cause.Error()
}

type settings struct {
	BuildCache  string `json:"GOCACHE"`
	ModuleCache string `json:"GOMODCACHE"`
	WorkRoot    string `json:"GOTMPDIR"`
}

// Explain tests, by effect, what every go command golem starts in this process
// environment needs: the pinned go command, a writable build cache, a located
// module cache and a writable work directory. It returns one Problem per
// unusable setting, naming the absolute path involved, and none when all of
// them work. Its probes create the build cache directory when it does not
// exist, as the go command does, and remove the entries they create.
func Explain(ctx context.Context) []Problem {
	current, err := readSettings(ctx)
	if err != nil {
		return []Problem{{Setting: "the go command", Cause: err, Remedy: "install the Go release golem was built with, or rebuild golem with the Go release in PATH"}}
	}
	var problems []Problem
	if err := buildCacheUsable(current.BuildCache); err != nil {
		problems = append(problems, Problem{Setting: "GOCACHE", Cause: err, Remedy: "set GOCACHE to an absolute, writable directory"})
	}
	if current.ModuleCache == "" {
		problems = append(problems, Problem{Setting: "GOMODCACHE", Cause: errors.New("the module cache has no location because GOMODCACHE, GOPATH and HOME are unset"), Remedy: "set GOMODCACHE to the module cache directory, or set HOME"})
	}
	if err := writableDirectory(current.workDirectory()); err != nil {
		problems = append(problems, Problem{Setting: "GOTMPDIR", Cause: err, Remedy: "set GOTMPDIR, or TMPDIR, to a writable directory"})
	}
	return problems
}

func readSettings(ctx context.Context) (settings, error) {
	command, err := Command(ctx, nil, "env", "-json", "GOCACHE", "GOMODCACHE", "GOTMPDIR")
	if err != nil {
		return settings{}, err
	}
	output, err := Output(command)
	if err != nil {
		return settings{}, err
	}
	var current settings
	if err := json.Unmarshal(output, &current); err != nil {
		return settings{}, fmt.Errorf("decode go env output: %w", err)
	}
	return current, nil
}

func (current settings) workDirectory() string {
	if current.WorkRoot != "" {
		return current.WorkRoot
	}
	return os.TempDir()
}

func buildCacheUsable(directory string) error {
	if directory == "off" {
		return errors.New("the build cache is off because GOCACHE is off or relative, or is unset while XDG_CACHE_HOME and HOME are unset")
	}
	if err := os.MkdirAll(directory, 0o777); err != nil {
		return fmt.Errorf("%s cannot be created: %w", directory, pathCause(err))
	}
	return writableDirectory(directory)
}

func writableDirectory(directory string) error {
	absolute, err := filepath.Abs(directory)
	if err != nil {
		return err
	}
	probe, err := os.MkdirTemp(absolute, "golem-probe-")
	if err != nil {
		return fmt.Errorf("%s is not writable: %w", absolute, pathCause(err))
	}
	return os.Remove(probe)
}

func pathCause(err error) error {
	var pathError *fs.PathError
	if errors.As(err, &pathError) {
		return pathError.Err
	}
	return err
}
