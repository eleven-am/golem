// Package gotoolchaintest records the go commands golem runs under test.
package gotoolchaintest

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/tooling/gotoolchain"
)

const (
	childVariable = "GOLEM_GOTOOLCHAINTEST_RECORD"
	logVariable   = "GOLEM_GOTOOLCHAINTEST_LOG"
)

// Record runs the calling top-level test again in a child process of the test
// binary, in which every go command golem runs appends "<directory> ::
// <arguments>" to a log: golem's own commands and its libraries' package
// loads, in the child and in golem processes the child starts. The recorder is
// the go command of a GOROOT that mirrors the linked release's own and comes
// first in PATH, so golem resolves and pins it as that release. Outside the
// child, Record waits for it, fails t with its output when it fails or does
// not run the test, and returns ok false; the caller then returns at once. Inside the child it
// returns the log path and ok true. It skips the test on Windows.
func Record(t *testing.T) (log string, ok bool) {
	t.Helper()
	if os.Getenv(childVariable) == t.Name() {
		return os.Getenv(logVariable), true
	}
	if runtime.GOOS == "windows" {
		t.Skip("the go command recorder is a POSIX shell script")
	}
	directory := t.TempDir()
	log = filepath.Join(directory, "invocations.log")
	recorder := mirroredGoRoot(t, filepath.Join(directory, "goroot"), log)
	child := exec.Command(os.Args[0], "-test.run=^"+regexp.QuoteMeta(t.Name())+"$", "-test.count=1", "-test.v")
	child.Env = append(os.Environ(),
		childVariable+"="+t.Name(),
		logVariable+"="+log,
		"PATH="+filepath.Join(recorder, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"),
	)
	output, err := child.CombinedOutput()
	if err != nil {
		t.Fatalf("%s with recorded go commands: %v\n%s", t.Name(), err, output)
	}
	if !strings.Contains(string(output), "--- PASS: "+t.Name()+" ") {
		t.Fatalf("%s with recorded go commands did not run:\n%s", t.Name(), output)
	}
	return "", false
}

// mirroredGoRoot creates in mirror a GOROOT whose entries link to the linked
// release's own, except bin/go, a script that appends each invocation to log
// and runs the release's go command with GOROOT set to mirror. It returns
// mirror.
func mirroredGoRoot(t *testing.T, mirror, log string) string {
	t.Helper()
	linked := linkedGoRoot(t)
	linkEntries(t, linked, mirror, "bin")
	linkEntries(t, filepath.Join(linked, "bin"), filepath.Join(mirror, "bin"), "go")
	script := "#!/bin/sh\necho \"$(pwd) :: $*\" >> " + strconv.Quote(log) +
		"\nGOROOT=" + strconv.Quote(mirror) + " exec " + strconv.Quote(filepath.Join(linked, "bin", "go")) + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(mirror, "bin", "go"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return mirror
}

func linkedGoRoot(t *testing.T) string {
	t.Helper()
	command, err := gotoolchain.Command(context.Background(), nil, "env", "GOROOT")
	if err != nil {
		t.Fatal(err)
	}
	output, err := gotoolchain.Output(command)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(output))
}

func linkEntries(t *testing.T, source, target, except string) {
	t.Helper()
	entries, err := os.ReadDir(source)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() == except {
			continue
		}
		if err := os.Symlink(filepath.Join(source, entry.Name()), filepath.Join(target, entry.Name())); err != nil {
			t.Fatal(err)
		}
	}
}
