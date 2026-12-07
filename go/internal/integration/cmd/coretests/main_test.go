//go:build unix

package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func runnerFixture(t *testing.T, script string) (string, string) {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "go", "internal", "integration", "testdata", "overlays"), 0700); err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(root, "selected go")
	if err := os.WriteFile(executable, []byte("#!/bin/sh\n"+script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOLEM_REPOSITORY_ROOT", root)
	t.Setenv("GOLEM_GO_EXECUTABLE", executable)
	t.Setenv("GOLEM_VERIFICATION_OVERLAY", "")
	t.Setenv("GOLEM_VERIFICATION_EXTRA_OVERLAY", "")
	t.Setenv("GOFLAGS", "-p=1")
	t.Setenv("GOLEM_VERIFICATION_STAGE", "")
	return root, executable
}

func invokeRunner(t *testing.T, arguments ...string) int {
	t.Helper()
	previous := os.Args
	t.Cleanup(func() { os.Args = previous })
	os.Args = append([]string{"coretests"}, arguments...)
	return run()
}

func TestRunnerUsesConfiguredExecutable(t *testing.T) {
	root, _ := runnerFixture(t, "printf '%s' \"$GOFLAGS\" > \"$GOLEM_RECORD\"\n")
	record := filepath.Join(root, "selected")
	t.Setenv("GOLEM_RECORD", record)
	if status := invokeRunner(t, "test"); status != 0 {
		t.Fatalf("configured executable status=%d", status)
	}
	flags, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(flags), "-p=1") || !strings.Contains(string(flags), "-overlay=") {
		t.Fatalf("flags=%s", flags)
	}
}

func TestRunnerOverlayArguments(t *testing.T) {
	for _, scenario := range []struct {
		name      string
		arguments []string
		status    int
	}{
		{"direct", []string{"test", "-overlay=other.json"}, 2},
		{"direct separate", []string{"test", "-overlay", "other.json"}, 2},
		{"regexp value", []string{"test", "-run", "overlay", "./runtime"}, 0},
		{"binary arguments", []string{"test", "./runtime", "-args", "-overlay=value"}, 0},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			root, _ := runnerFixture(t, "touch \"$GOLEM_RECORD\"\n")
			record := filepath.Join(root, "invoked")
			t.Setenv("GOLEM_RECORD", record)
			if status := invokeRunner(t, scenario.arguments...); status != scenario.status {
				t.Fatalf("overlay argument status=%d, want %d", status, scenario.status)
			}
			_, err := os.Stat(record)
			if scenario.status == 2 && !os.IsNotExist(err) {
				t.Fatalf("executable was invoked: %v", err)
			}
			if scenario.status == 0 && err != nil {
				t.Fatalf("executable was not invoked: %v", err)
			}
		})
	}
}

func TestRunnerHelper(t *testing.T) {
	if os.Getenv("GOLEM_RUNNER_HELPER") != "1" {
		return
	}
	os.Args = []string{"coretests", "test"}
	os.Exit(run())
}

func TestRunnerCancellationStopsNestedProcessBeforeOverlayRemoval(t *testing.T) {
	root, _ := runnerFixture(t, "sleep 120 &\nchild=$!\nprintf '%s %s' \"$$\" \"$child\" > \"$GOLEM_RECORD\"\nprintf '%s' \"$GOFLAGS\" > \"$GOLEM_FLAGS\"\ntrap 'wait; exit 143' TERM\nwait\n")
	record, flags := filepath.Join(root, "pids"), filepath.Join(root, "flags")
	t.Setenv("GOLEM_RECORD", record)
	t.Setenv("GOLEM_FLAGS", flags)
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, executable, "-test.run=^TestRunnerHelper$")
	command.Env = append(os.Environ(), "GOLEM_RUNNER_HELPER=1")
	command.WaitDelay = 2 * time.Second
	var output bytes.Buffer
	command.Stdout, command.Stderr = &output, &output
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	var group, child int
	defer func() {
		if child != 0 && syscall.Kill(child, 0) == nil {
			_ = syscall.Kill(-group, syscall.SIGKILL)
		}
	}()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		data, _ := os.ReadFile(record)
		if _, err = fmt.Sscanf(string(data), "%d %d", &group, &child); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if child == 0 {
		_ = command.Process.Kill()
		_ = command.Wait()
		t.Fatal("nested fixture did not start")
	}
	if err := command.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := command.Wait(); err == nil {
		t.Fatal("canceled runner returned success")
	}
	if err := syscall.Kill(child, 0); err != syscall.ESRCH {
		t.Fatalf("nested process survived runner exit: %v", err)
	}
	encoded, err := os.ReadFile(flags)
	if err != nil {
		t.Fatal(err)
	}
	var overlay string
	for _, flag := range strings.Fields(string(encoded)) {
		if strings.Contains(flag, "-overlay=") {
			value := strings.Trim(flag, "\"")
			overlay = strings.TrimPrefix(value, "-overlay=")
		}
	}
	if overlay == "" {
		t.Fatal("fixture did not inherit overlay")
	}
	if _, err := os.Stat(overlay); !os.IsNotExist(err) {
		t.Fatalf("completed runner retained overlay %s: %v; output=%s", overlay, err, output.String())
	}
}

func TestRunnerCancellationOwnsNestedResistantProcess(t *testing.T) {
	root, _ := runnerFixture(t, "export GOLEM_GO_EXECUTABLE=\"$GOLEM_INNER_GO\"\nexec \"$GOLEM_RUNNER_EXE\" -test.run=^TestRunnerHelper$\n")
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	inner := filepath.Join(root, "inner go")
	script := `#!/bin/sh
exec python3 -c 'import os,signal,time; signal.signal(signal.SIGTERM,signal.SIG_IGN); open(os.environ["GOLEM_RECORD"],"w").write(str(os.getpid())); open(os.environ["GOLEM_FLAGS"],"w").write(os.environ["GOFLAGS"]); time.sleep(120)'
`
	if err := os.WriteFile(inner, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	record, flags := filepath.Join(root, "child"), filepath.Join(root, "flags")
	t.Setenv("GOLEM_RECORD", record)
	t.Setenv("GOLEM_FLAGS", flags)
	t.Setenv("GOLEM_RUNNER_EXE", executable)
	t.Setenv("GOLEM_INNER_GO", inner)
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, executable, "-test.run=^TestRunnerHelper$")
	command.Env = append(os.Environ(), "GOLEM_RUNNER_HELPER=1")
	var output bytes.Buffer
	command.Stdout, command.Stderr = &output, &output
	command.WaitDelay = 2 * time.Second
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	var child int
	defer func() {
		if child != 0 && syscall.Kill(child, 0) == nil {
			_ = syscall.Kill(child, syscall.SIGKILL)
		}
	}()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		data, _ := os.ReadFile(record)
		child, _ = strconv.Atoi(string(data))
		if child != 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if child == 0 {
		_ = command.Process.Kill()
		_ = command.Wait()
		t.Fatalf("nested resistant fixture did not start: %s", output.String())
	}
	if err := command.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := command.Wait(); err == nil {
		t.Fatal("canceled runner returned success")
	}
	if err := syscall.Kill(child, 0); err != syscall.ESRCH {
		t.Fatalf("nested resistant process survived: %v; output=%s", err, output.String())
	}
	encoded, err := os.ReadFile(flags)
	if err != nil {
		t.Fatal(err)
	}
	for _, flag := range strings.Fields(string(encoded)) {
		if !strings.Contains(flag, "-overlay=") {
			continue
		}
		path := strings.TrimPrefix(strings.Trim(flag, "\""), "-overlay=")
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("nested overlay retained: %v; output=%s", err, output.String())
		}
	}
}

func TestVerifierBuildsRunnerForEachInvocation(t *testing.T) {
	root, executable := runnerFixture(t, "if [ \"$1\" = build ]; then\n echo build >> \"$GOLEM_RECORD\"\n while [ \"$#\" -gt 0 ]; do if [ \"$1\" = -o ]; then out=\"$2\"; break; fi; shift; done\n printf '#!/bin/sh\\nexit 0\\n' > \"$out\"\n chmod 700 \"$out\"\nfi\n")
	_, source, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("source unavailable")
	}
	original := os.Getenv("GOLEM_VERIFY_SCRIPT")
	if original == "" {
		original = filepath.Clean(filepath.Join(filepath.Dir(source), "../../../../../scripts/verify.sh"))
	}
	encoded, err := os.ReadFile(original)
	if err != nil {
		t.Fatal(err)
	}
	scripts := filepath.Join(root, "scripts")
	if err := os.Mkdir(scripts, 0700); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(scripts, "verify.sh")
	if err := os.WriteFile(script, encoded, 0700); err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(root, "builds")
	for iteration := 0; iteration < 2; iteration++ {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		command := exec.CommandContext(ctx, "bash", script, "vet")
		command.Env = append(os.Environ(), "GO="+executable, "GOLEM_RECORD="+record, "VERIFY_LOG_DIR="+filepath.Join(root, "logs"))
		output, err := command.CombinedOutput()
		cancel()
		if err != nil {
			t.Fatalf("verifier %d failed: %v\n%s", iteration, err, output)
		}
	}
	data, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	if count := strings.Count(string(data), "build\n"); count != 2 {
		t.Fatalf("runner builds=%s, want 2", strconv.Itoa(count))
	}
}

func TestNestedExecutionWaitsForOwnerPublication(t *testing.T) {
	stage := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	outcome := make(chan error, 1)
	go func() { outcome <- validateExecutionStage(ctx, stage) }()
	select {
	case err := <-outcome:
		t.Fatalf("nested execution did not wait for owner: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	if err := recordExecutionStage(stage, syscall.Getpgrp()); err != nil {
		t.Fatal(err)
	}
	if err := <-outcome; err != nil {
		t.Fatal(err)
	}
}

func TestNestedExecutionRejectsWrongGroupAndCanceledStartup(t *testing.T) {
	stage := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := validateExecutionStage(ctx, stage); err != context.Canceled {
		t.Fatalf("canceled startup=%v", err)
	}
	if err := recordExecutionStage(stage, syscall.Getpgrp()+1); err != nil {
		t.Fatal(err)
	}
	if err := validateExecutionStage(context.Background(), stage); err == nil {
		t.Fatal("wrong process group accepted")
	}
}

func TestPublicationFailureStopsResistantCommand(t *testing.T) {
	stage := t.TempDir()
	if err := os.Mkdir(filepath.Join(stage, "group.pending"), 0700); err != nil {
		t.Fatal(err)
	}
	ready := filepath.Join(stage, "ready")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "python3", "-c", `import os,signal,time; signal.signal(signal.SIGTERM,signal.SIG_IGN); open(os.environ["GOLEM_READY"],"w").close(); time.sleep(120)`)
	command.Env = append(os.Environ(), "GOLEM_READY="+ready)
	if err := configureCommand(command, true); err != nil {
		t.Fatal(err)
	}
	command.Cancel = func() error { return cancelCommand(command, true) }
	command.WaitDelay = 50 * time.Millisecond
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	group := command.Process.Pid
	defer func() { _ = syscall.Kill(-group, syscall.SIGKILL) }()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := os.Stat(ready); err != nil {
		t.Fatal("resistant command did not start")
	}
	err := publishGroupAndWait(command, cancel, stage, group, true)
	if err == nil || !strings.Contains(err.Error(), "group.pending") {
		t.Fatalf("publication failure lost: %v", err)
	}
	if err := finishCommand(group, true); err != nil {
		t.Fatal(err)
	}
	if ctx.Err() != context.Canceled {
		t.Fatalf("publication failure waited for the watchdog instead of canceling: %v", ctx.Err())
	}
	if err := syscall.Kill(group, 0); err != syscall.ESRCH {
		t.Fatalf("resistant command survived: %v", err)
	}
}
