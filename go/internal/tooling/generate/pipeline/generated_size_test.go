package pipeline

import (
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

func TestExamplesKeepGeneratedGoFilesUnderSizeLimit(t *testing.T) {
	const maxGeneratedGoFileSize = 256 * 1024
	for _, name := range []string{"social", "kernel", "loadmix"} {
		t.Run(name, func(t *testing.T) {
			root := filepath.Join("..", "..", "..", "..", "examples", name)
			count := 0
			err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if entry.IsDir() || !strings.HasPrefix(entry.Name(), "zz_golem_") || !strings.HasSuffix(entry.Name(), ".gen.go") {
					return nil
				}
				count++
				if entry.Name() == "zz_golem_models.gen.go" {
					t.Errorf("legacy aggregate model file remains: %s", path)
				}
				info, err := entry.Info()
				if err != nil {
					return err
				}
				if info.Size() > maxGeneratedGoFileSize {
					t.Errorf("%s is %d bytes, exceeds %d", path, info.Size(), maxGeneratedGoFileSize)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if count == 0 {
				t.Fatal("example has no generated Go files")
			}
		})
	}
}
