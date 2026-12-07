package testoverlay

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

type Overlay struct{ Replace map[string]string }

func Compose(root string, additional ...string) (Overlay, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return Overlay{}, err
	}
	mirror := filepath.Join(root, "go", "internal", "integration", "testdata", "overlays")
	result := Overlay{Replace: map[string]string{}}
	err = filepath.WalkDir(mirror, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if strings.HasSuffix(entry.Name(), "old") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(entry.Name(), "_test.go") {
			return fmt.Errorf("unexpected integration overlay source %s", path)
		}
		relative, err := filepath.Rel(mirror, path)
		if err != nil {
			return err
		}
		target := filepath.Join(root, relative)
		if _, err := os.Lstat(target); !os.IsNotExist(err) {
			return fmt.Errorf("integration overlay target must have one authoritative source: %s", target)
		}
		result.Replace[target] = path
		return nil
	})
	if err != nil {
		return Overlay{}, err
	}
	for _, path := range additional {
		if path == "" {
			continue
		}
		payload, err := os.ReadFile(path)
		if err != nil {
			return Overlay{}, err
		}
		var extra Overlay
		if err := json.Unmarshal(payload, &extra); err != nil {
			return Overlay{}, err
		}
		for target, source := range extra.Replace {
			result.Replace[target] = source
		}
	}
	return result, nil
}

func Write(path string, overlay Overlay) error {
	encoded, err := json.Marshal(overlay)
	if err != nil {
		return err
	}
	return os.WriteFile(path, encoded, 0600)
}
