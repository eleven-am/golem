package main

import (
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
