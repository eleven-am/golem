package scratch

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNewCreatesAnEmptyDirectoryOutsideTheModule(t *testing.T) {
	module := t.TempDir()
	t.Setenv("TMPDIR", t.TempDir())
	directory, err := New(module, "golem-test-")
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(directory.Path())
	if err != nil || len(entries) != 0 || !filepath.IsAbs(directory.Path()) || !strings.HasPrefix(filepath.Base(directory.Path()), "golem-test-") {
		t.Fatalf("scratch directory %q entries=%v err=%v", directory.Path(), entries, err)
	}
	if err := os.WriteFile(filepath.Join(directory.Path(), "file"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := directory.Remove(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(directory.Path()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("removed scratch directory remains: %v", err)
	}
}

func TestNewRefusesATemporaryDirectoryInsideTheModule(t *testing.T) {
	module := t.TempDir()
	inside := filepath.Join(module, "tmp")
	if err := os.Mkdir(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(inside, link); err != nil {
		t.Fatal(err)
	}
	for _, root := range []string{module, inside, link} {
		t.Setenv("TMPDIR", root)
		if _, err := New(module, "golem-test-"); err == nil || !strings.Contains(err.Error(), "must be outside module") {
			t.Fatalf("TMPDIR=%s error = %v, want refusal", root, err)
		}
	}
	entries, err := os.ReadDir(inside)
	if err != nil || len(entries) != 0 {
		t.Fatalf("refused scratch space wrote into the module: %v %v", entries, err)
	}
}

func TestRemoveFailsWhenTheDirectoryRemains(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("an undeletable entry cannot be enforced for root")
	}
	t.Setenv("TMPDIR", t.TempDir())
	directory, err := New(t.TempDir(), "golem-test-")
	if err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(directory.Path(), "nested")
	if err := os.Mkdir(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nested, "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(nested, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(nested, 0o755) })
	if err := directory.Remove(); err == nil {
		t.Fatal("Remove reported success while the directory remains")
	}
	if err := (Directory{}).Remove(); err == nil {
		t.Fatal("Remove of no directory succeeded")
	}
}
