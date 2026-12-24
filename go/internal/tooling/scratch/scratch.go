// Package scratch owns the temporary directories golem writes while it
// generates, checks, inspects or diagnoses an application: gqlgen's private
// module, the prospective module files and workspace copies of type-checking
// loads. Every directory lies outside the application module, so a command
// that only reads the module never writes inside it, and works on a read-only
// checkout.
package scratch

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Directory is one scratch directory, owned by its creator until Remove.
type Directory struct {
	path string
}

// New creates an empty directory named with prefix under the process
// temporary directory. It fails when the temporary directory, after resolving
// symbolic links, is moduleDir or lies inside it, and when the directory
// cannot be created.
func New(moduleDir, prefix string) (Directory, error) {
	module, err := resolved(moduleDir)
	if err != nil {
		return Directory{}, fmt.Errorf("resolve module %s for scratch space: %w", moduleDir, err)
	}
	root, err := resolved(os.TempDir())
	if err != nil {
		return Directory{}, fmt.Errorf("resolve temporary directory for scratch space: %w", err)
	}
	if within(module, root) {
		return Directory{}, fmt.Errorf("scratch space must be outside module %s, but the temporary directory %s is inside it; set TMPDIR to a directory outside the module", module, root)
	}
	path, err := os.MkdirTemp(root, prefix)
	if err != nil {
		return Directory{}, fmt.Errorf("create scratch space: %w", err)
	}
	return Directory{path: path}, nil
}

// Path returns the absolute path of the directory.
func (directory Directory) Path() string {
	return directory.path
}

// Remove deletes the directory and everything in it, and fails unless it is
// gone afterwards.
func (directory Directory) Remove() error {
	if directory.path == "" {
		return errors.New("remove scratch space: no directory")
	}
	if err := os.RemoveAll(directory.path); err != nil {
		return fmt.Errorf("remove scratch space: %w", err)
	}
	if _, err := os.Lstat(directory.path); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove scratch space: %s remains", directory.path)
	}
	return nil
}

func resolved(path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(absolute)
}

func within(root, candidate string) bool {
	relative, err := filepath.Rel(root, candidate)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) && !filepath.IsAbs(relative)
}
