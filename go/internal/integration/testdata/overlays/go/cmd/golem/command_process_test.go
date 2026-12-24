package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
)

const (
	golemProcessVariable          = "GOLEM_CLI_TEST_PROCESS"
	golemProcessDirectoryVariable = "GOLEM_CLI_TEST_PROCESS_DIRECTORY"
)

func TestMain(m *testing.M) {
	if os.Getenv(golemProcessVariable) == "1" {
		os.Exit(run(context.Background(), os.Getenv(golemProcessDirectoryVariable), os.Args[1:], os.Stdout, os.Stderr))
	}
	code := m.Run()
	if err := removeEvolutionBaselines(); err != nil && code == 0 {
		code = 1
	}
	os.Exit(code)
}

func runGolem(t testing.TB, directory string, arguments []string, stdout, stderr io.Writer) int {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := exec.Command(executable, arguments...)
	command.Dir = directory
	command.Env = append(os.Environ(), golemProcessVariable+"=1", golemProcessDirectoryVariable+"="+directory)
	command.Stdout = stdout
	command.Stderr = stderr
	err = command.Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &exit) && exit.ExitCode() >= 0:
		return exit.ExitCode()
	default:
		t.Fatalf("golem %s process: %v", strings.Join(arguments, " "), err)
		return 0
	}
}

func runGolemWithEnvironment(t *testing.T, directory string, set, unset []string, arguments ...string) (string, string, int) {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var environment []string
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		removed := false
		for _, candidate := range unset {
			removed = removed || name == candidate
		}
		if !removed {
			environment = append(environment, entry)
		}
	}
	command := exec.Command(executable, arguments...)
	command.Dir = directory
	command.Env = append(append(environment, set...), golemProcessVariable+"=1", golemProcessDirectoryVariable+"="+directory)
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	err = command.Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return stdout.String(), stderr.String(), 0
	case errors.As(err, &exit):
		return stdout.String(), stderr.String(), exit.ExitCode()
	default:
		t.Fatalf("golem %s process: %v", strings.Join(arguments, " "), err)
		return "", "", 0
	}
}
