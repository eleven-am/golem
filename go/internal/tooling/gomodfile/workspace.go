package gomodfile

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/eleven-am/golem/go/internal/tooling/gotoolchain"
	"golang.org/x/mod/modfile"
)

// ActiveWorkspacePath returns the go.work file the go command uses for the
// module in moduleDir under the environment overrides, or the empty string
// when the module is not loaded in workspace mode.
func ActiveWorkspacePath(ctx context.Context, moduleDir string, overrides []string) (string, error) {
	command, err := gotoolchain.Command(ctx, overrides, "env", "GOWORK")
	if err != nil {
		return "", fmt.Errorf("resolve prospective Go workspace: %w", err)
	}
	command.Dir = moduleDir
	output, err := gotoolchain.Output(command)
	if err != nil {
		return "", fmt.Errorf("resolve prospective Go workspace: %w", err)
	}
	workspace := strings.TrimSpace(string(output))
	if workspace == "off" || workspace == os.DevNull {
		return "", nil
	}
	return workspace, nil
}

// OwnedWorkspace returns the environment overrides that load the module in
// moduleDir without reading its active workspace files in place. Outside a
// workspace they are overrides unchanged. Inside one it writes a copy of the
// go.work into ownedDir, with every use and local replacement made absolute,
// and a go.work.sum carrying the checksums the workspace trusts, and returns
// overrides that select that copy.
func OwnedWorkspace(ctx context.Context, moduleDir string, overrides []string, ownedDir string) ([]string, error) {
	workspace, err := ActiveWorkspacePath(ctx, moduleDir, overrides)
	if err != nil || workspace == "" {
		return overrides, err
	}
	parsed, err := readWorkspace(workspace)
	if err != nil {
		return nil, err
	}
	directories := workspaceModuleDirectories(workspace, parsed)
	for index, use := range slices.Clone(parsed.Use) {
		if err := parsed.DropUse(use.Path); err != nil {
			return nil, fmt.Errorf("normalize prospective Go workspace use: %w", err)
		}
		if err := parsed.AddUse(filepath.ToSlash(directories[index]), use.ModulePath); err != nil {
			return nil, fmt.Errorf("normalize prospective Go workspace use: %w", err)
		}
	}
	workspaceDir := filepath.Dir(workspace)
	for _, replacement := range slices.Clone(parsed.Replace) {
		if replacement.New.Version != "" || filepath.IsAbs(replacement.New.Path) {
			continue
		}
		absolute := filepath.Clean(filepath.Join(workspaceDir, filepath.FromSlash(replacement.New.Path)))
		if err := parsed.AddReplace(replacement.Old.Path, replacement.Old.Version, filepath.ToSlash(absolute), ""); err != nil {
			return nil, fmt.Errorf("normalize prospective Go workspace replacement: %w", err)
		}
	}
	parsed.Cleanup()
	sums, err := trustedSums(moduleDir, workspace)
	if err != nil {
		return nil, err
	}
	owned := filepath.Join(ownedDir, "go.work")
	if err := os.WriteFile(owned, modfile.Format(parsed.Syntax), 0o600); err != nil {
		return nil, fmt.Errorf("write prospective Go workspace: %w", err)
	}
	if err := os.WriteFile(owned+".sum", sums, 0o600); err != nil {
		return nil, fmt.Errorf("write prospective Go workspace sums: %w", err)
	}
	return append(slices.Clone(overrides), "GOWORK="+owned), nil
}

func readWorkspace(workspace string) (*modfile.WorkFile, error) {
	content, err := os.ReadFile(workspace)
	if err != nil {
		return nil, fmt.Errorf("read prospective Go workspace: %w", err)
	}
	parsed, err := modfile.ParseWork(workspace, content, nil)
	if err != nil {
		return nil, fmt.Errorf("parse prospective Go workspace: %w", err)
	}
	return parsed, nil
}

// workspaceModuleDirectories returns the absolute directory of every module
// the parsed workspace file uses, in its use order.
func workspaceModuleDirectories(workspace string, parsed *modfile.WorkFile) []string {
	directories := make([]string, 0, len(parsed.Use))
	for _, use := range parsed.Use {
		directory := filepath.FromSlash(use.Path)
		if !filepath.IsAbs(directory) {
			directory = filepath.Join(filepath.Dir(workspace), directory)
		}
		directories = append(directories, filepath.Clean(directory))
	}
	return directories
}
