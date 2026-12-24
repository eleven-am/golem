package publication

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/tooling/codegen/manifest"
)

func TestCheckRefusesPendingJournalWithoutRecoveringIt(t *testing.T) {
	directory := t.TempDir()
	first := build(t, artifact("pkg/a.gen.go", "package pkg\n"))
	if _, err := Apply(context.Background(), Request{ModuleDir: directory, Prospective: first}); err != nil {
		t.Fatal(err)
	}
	second := build(t, artifact("pkg/a.gen.go", "package pkg\nvar Version = 2\n"))
	interruptAfterJournal(t, directory, second)
	journal := read(t, directory, journalPath)

	_, err := Apply(context.Background(), Request{ModuleDir: directory, Prospective: first, Mode: ModeCheck})
	if !errors.Is(err, ErrInterrupted) || !strings.Contains(err.Error(), "run golem generate") {
		t.Fatalf("check error = %v, want ErrInterrupted naming golem generate", err)
	}
	if _, err := RequireSettled(context.Background(), directory); !errors.Is(err, ErrInterrupted) {
		t.Fatalf("RequireSettled error = %v, want ErrInterrupted", err)
	}
	if after := read(t, directory, journalPath); after != journal {
		t.Fatal("check changed the pending journal")
	}
	if _, err := Apply(context.Background(), Request{ModuleDir: directory, Prospective: first}); err != nil {
		t.Fatalf("publishing did not recover the journal: %v", err)
	}
	settled, err := RequireSettled(context.Background(), directory)
	if err != nil {
		t.Fatalf("recovered module is not settled: %v", err)
	}
	settled.Release()
}

func TestCheckReadsAnUnwritableTreeWithoutCreatingState(t *testing.T) {
	for _, testCase := range []struct {
		name      string
		published bool
	}{
		{name: "never published"},
		{name: "published", published: true},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			directory := t.TempDir()
			prospective := build(t, artifact("pkg/a.gen.go", "package pkg\n"))
			if testCase.published {
				if _, err := Apply(context.Background(), Request{ModuleDir: directory, Prospective: prospective}); err != nil {
					t.Fatal(err)
				}
			}
			freezeTree(t, directory)
			_, err := Apply(context.Background(), Request{ModuleDir: directory, Prospective: prospective, Mode: ModeCheck})
			if testCase.published && err != nil {
				t.Fatalf("check of a current read-only tree failed: %v", err)
			}
			if !testCase.published && (err == nil || !strings.Contains(err.Error(), "stale")) {
				t.Fatalf("check of an unpublished read-only tree error = %v, want stale", err)
			}
			settled, err := RequireSettled(context.Background(), directory)
			if err != nil {
				t.Fatalf("RequireSettled on a read-only tree: %v", err)
			}
			settled.Release()
			if _, statErr := os.Stat(filepath.Join(directory, ".golem")); testCase.published == errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("check changed generation state: published=%v stat=%v", testCase.published, statErr)
			}
		})
	}
}

func TestCheckFailsWhilePublicationHoldsTheLock(t *testing.T) {
	directory := t.TempDir()
	prospective := build(t, artifact("pkg/a.gen.go", "package pkg\n"))
	if _, err := Apply(context.Background(), Request{ModuleDir: directory, Prospective: prospective}); err != nil {
		t.Fatal(err)
	}
	lock, err := acquireLock(directory)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.close()
	if _, err := Apply(context.Background(), Request{ModuleDir: directory, Prospective: prospective, Mode: ModeCheck}); err == nil || !strings.Contains(err.Error(), "another generation process holds") {
		t.Fatalf("check under a held publication lock error = %v", err)
	}
}

func TestSettledLockKeepsPublicationOutUntilReleased(t *testing.T) {
	directory := t.TempDir()
	if _, err := Apply(context.Background(), Request{ModuleDir: directory, Prospective: build(t, artifact("pkg/a.gen.go", "package pkg\n"))}); err != nil {
		t.Fatal(err)
	}
	settled, err := RequireSettled(context.Background(), directory)
	if err != nil {
		t.Fatal(err)
	}
	if lock, err := acquireLock(directory); err == nil {
		lock.close()
		settled.Release()
		t.Fatal("a publication took the generation lock while a read-only command held it")
	}
	settled.Release()
	lock, err := acquireLock(directory)
	if err != nil {
		t.Fatalf("publication after release: %v", err)
	}
	lock.close()
}

func interruptAfterJournal(t *testing.T, directory string, prospective manifest.Result) {
	t.Helper()
	interrupted := false
	_, err := Apply(context.Background(), Request{ModuleDir: directory, Prospective: prospective, Inject: func(step Step, _ string) error {
		if !interrupted && step == StepJournaled {
			interrupted = true
			return errors.New("simulated crash")
		}
		return nil
	}})
	if err == nil || !interrupted {
		t.Fatalf("publication was not interrupted after its journal: %v", err)
	}
}

func freezeTree(t *testing.T, root string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("a read-only tree cannot be enforced for root")
	}
	var directories []string
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			directories = append(directories, path)
		} else if chmodErr := os.Chmod(path, 0o444); chmodErr != nil {
			return chmodErr
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, directory := range directories {
		if err := os.Chmod(directory, 0o555); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		for _, directory := range directories {
			_ = os.Chmod(directory, 0o755)
		}
	})
}
