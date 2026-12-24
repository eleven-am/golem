package gomodfile

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// Sums returns the module checksums the go command already trusts when it
// loads the module in moduleDir under the environment overrides: the module's
// go.sum outside a workspace, and inside an active workspace the go.sum of
// every module the workspace uses and the workspace's go.work.sum. A file that
// does not exist contributes nothing.
func Sums(ctx context.Context, moduleDir string, overrides []string) ([]byte, error) {
	workspace, err := ActiveWorkspacePath(ctx, moduleDir, overrides)
	if err != nil {
		return nil, err
	}
	return trustedSums(moduleDir, workspace)
}

func trustedSums(moduleDir, workspace string) ([]byte, error) {
	if workspace == "" {
		return readSums(filepath.Join(moduleDir, "go.sum"))
	}
	parsed, err := readWorkspace(workspace)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, directory := range workspaceModuleDirectories(workspace, parsed) {
		files = append(files, filepath.Join(directory, "go.sum"))
	}
	return readSums(append(files, workspace+".sum")...)
}

func readSums(files ...string) ([]byte, error) {
	var sums bytes.Buffer
	for _, file := range files {
		content, err := os.ReadFile(file)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read module sums: %w", err)
		}
		sums.Write(content)
		if len(content) != 0 && content[len(content)-1] != '\n' {
			sums.WriteByte('\n')
		}
	}
	return sums.Bytes(), nil
}
