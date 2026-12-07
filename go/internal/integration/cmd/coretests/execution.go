package main

import (
	"context"
	"os/exec"
)

func publishGroupAndWait(command *exec.Cmd, cancel context.CancelFunc, stage string, group int, ownsStage bool) error {
	var publicationErr error
	if ownsStage {
		publicationErr = recordExecutionStage(stage, group)
		if publicationErr != nil {
			cancel()
		}
	}
	waitErr := command.Wait()
	if publicationErr != nil {
		return publicationErr
	}
	return waitErr
}
