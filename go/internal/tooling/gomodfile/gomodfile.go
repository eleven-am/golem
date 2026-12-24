// Package gomodfile resolves the module configuration under which Golem
// type-checks a consumer package together with generated source that may
// import packages the consumer's go.mod does not yet require.
package gomodfile

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/eleven-am/golem/go/internal/tooling/scratch"
	"golang.org/x/mod/modfile"
)

const (
	alternateModfile = "prospective.mod"
	alternateSums    = "prospective.sum"
)

// IsolatedBuildFlags is BuildFlags in a scratch directory of its own outside
// the module. The returned function removes that directory and reports when
// it cannot.
func IsolatedBuildFlags(ctx context.Context, moduleDir string, overrides []string) ([]string, func() error, error) {
	directory, err := scratch.New(moduleDir, "golem-modfile-")
	if err != nil {
		return nil, func() error { return nil }, err
	}
	flags, err := BuildFlags(ctx, moduleDir, overrides, directory.Path())
	if err != nil {
		return nil, func() error { return nil }, errors.Join(err, directory.Remove())
	}
	return flags, directory.Remove, nil
}

// BuildFlags returns the go command flags that load the consumer module, under
// the environment overrides applied over the process environment, with every
// dependency its generated source needs, without writing inside the module.
// Inside an active workspace it is readonly resolution. Otherwise it is an
// alternate modfile, with local replacements made absolute, beside a copy of
// the module's go.sum, written into directory, a scratch directory outside the
// module that the caller owns and removes.
func BuildFlags(ctx context.Context, moduleDir string, overrides []string, directory string) ([]string, error) {
	workspace, err := ActiveWorkspacePath(ctx, moduleDir, overrides)
	if err != nil {
		return nil, err
	}
	if workspace != "" {
		return []string{"-mod=readonly"}, nil
	}
	alternate, err := writeAlternateModfile(moduleDir, directory)
	if err != nil {
		return nil, err
	}
	return []string{"-mod=mod", "-modfile=" + alternate}, nil
}

func writeAlternateModfile(moduleDir, directory string) (string, error) {
	content, err := os.ReadFile(filepath.Join(moduleDir, "go.mod"))
	if err != nil {
		return "", fmt.Errorf("read module file for prospective compilation: %w", err)
	}
	parsed, err := modfile.Parse("go.mod", content, nil)
	if err != nil {
		return "", fmt.Errorf("parse module file for prospective compilation: %w", err)
	}
	for _, replacement := range append([]*modfile.Replace(nil), parsed.Replace...) {
		if replacement.New.Version != "" || filepath.IsAbs(replacement.New.Path) {
			continue
		}
		absolute := filepath.Clean(filepath.Join(moduleDir, filepath.FromSlash(replacement.New.Path)))
		if err := parsed.AddReplace(replacement.Old.Path, replacement.Old.Version, filepath.ToSlash(absolute), ""); err != nil {
			return "", fmt.Errorf("normalize module replacement for prospective compilation: %w", err)
		}
	}
	content, err = parsed.Format()
	if err != nil {
		return "", fmt.Errorf("format module file for prospective compilation: %w", err)
	}
	alternate := filepath.Join(directory, alternateModfile)
	if err := os.WriteFile(alternate, content, 0o600); err != nil {
		return "", fmt.Errorf("write prospective module file: %w", err)
	}
	sums, err := trustedSums(moduleDir, "")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(directory, alternateSums), sums, 0o600); err != nil {
		return "", fmt.Errorf("write prospective sum file: %w", err)
	}
	return alternate, nil
}
