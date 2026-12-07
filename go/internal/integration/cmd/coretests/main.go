package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/eleven-am/golem/go/internal/integration/testoverlay"
)

func main() { os.Exit(run()) }

func run() int {
	root := os.Getenv("GOLEM_REPOSITORY_ROOT")
	if root == "" {
		fmt.Fprintln(os.Stderr, "GOLEM_REPOSITORY_ROOT is required")
		return 2
	}
	flags := os.Getenv("GOFLAGS")
	if strings.Contains(flags, "-overlay") && os.Getenv("GOLEM_VERIFICATION_OVERLAY") == "" {
		fmt.Fprintln(os.Stderr, "verification overlays must be composed through GOLEM_VERIFICATION_OVERLAY")
		return 2
	}
	overlay, err := testoverlay.Compose(root, os.Getenv("GOLEM_VERIFICATION_OVERLAY"), os.Getenv("GOLEM_VERIFICATION_EXTRA_OVERLAY"))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if len(os.Args) == 2 && os.Args[1] == "virtual-sources" {
		if err := writeVirtualSources(os.Stdin, os.Stdout, overlay); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	stage := os.Getenv("GOLEM_VERIFICATION_STAGE")
	ownsStage := stage == ""
	if ownsStage {
		stage, err = os.MkdirTemp("", "golem-test-overlay-")
	} else {
		err = validateExecutionStage(ctx, stage)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	removeStage := ownsStage
	defer func() {
		if removeStage {
			_ = os.RemoveAll(stage)
		}
	}()
	overlayFile, err := os.CreateTemp(stage, "overlay-*.json")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	path := overlayFile.Name()
	if err := overlayFile.Close(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if err := testoverlay.Write(path, overlay); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	arguments := os.Args[1:]
	for _, argument := range arguments {
		if argument == "-args" || argument == "--args" || argument == "--" {
			break
		}
		if !strings.HasPrefix(argument, "-") {
			continue
		}
		flag := strings.TrimLeft(argument, "-")
		if flag == "overlay" || strings.HasPrefix(flag, "overlay=") {
			fmt.Fprintln(os.Stderr, "command-line overlays must use GOLEM_VERIFICATION_EXTRA_OVERLAY")
			return 2
		}
	}
	sources := len(arguments) == 1 && arguments[0] == "external-sources"
	if sources {
		arguments = []string{"list", "-f", "{{range .XTestGoFiles}}{{println .}}{{end}}", "./go/runtime"}
	}
	executable := os.Getenv("GOLEM_GO_EXECUTABLE")
	if executable == "" {
		executable = "go"
	}
	command := exec.CommandContext(ctx, executable, arguments...)
	command.Dir = filepath.Join(root, "go")
	if sources {
		command.Dir = root
	}
	if err := configureCommand(command, ownsStage); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	command.Cancel = func() error { return cancelCommand(command, ownsStage) }
	command.WaitDelay = 10 * time.Second
	command.Env = append(os.Environ(), "GOFLAGS="+strings.TrimSpace(flags+" "+strconv.Quote("-overlay="+path)), "GOWORK=", "GOLEM_VERIFICATION_OVERLAY="+path, "GOLEM_VERIFICATION_EXTRA_OVERLAY=", "GOLEM_VERIFICATION_STAGE="+stage)
	command.Stdin = os.Stdin
	var listed bytes.Buffer
	command.Stdout = os.Stdout
	if sources {
		command.Stdout = &listed
	}
	command.Stderr = os.Stderr
	group := 0
	runErr := command.Start()
	if runErr == nil {
		group = command.Process.Pid
		runErr = publishGroupAndWait(command, cancel, stage, group, ownsStage)
	}
	if err := finishCommand(group, ownsStage); err != nil {
		removeStage = false
		fmt.Fprintln(os.Stderr, err, "overlay retained at", path)
		return 1
	}
	if err := runErr; err != nil {
		if status, ok := err.(*exec.ExitError); ok {
			return status.ExitCode()
		}
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if sources {
		if err := writeExternalSources(os.Stdout, root, listed.String(), overlay); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}

	return 0
}
