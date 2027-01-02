package pipeline

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/eleven-am/golem/go/internal/tooling/codegen/manifest"
)

func goArtifact(moduleDir, filePath string, kind manifest.ArtifactKind, content []byte) (manifest.Artifact, error) {
	relative, err := moduleRelative(moduleDir, filePath)
	if err != nil {
		return manifest.Artifact{}, err
	}
	return manifest.Artifact{Path: relative, Kind: kind, Content: append([]byte(nil), content...), GeneratedHeader: manifest.GeneratedHeader}, nil
}

func moduleRelative(moduleDir, value string) (string, error) {
	if !filepath.IsAbs(value) {
		value = filepath.Join(moduleDir, value)
	}
	absolute, err := filepath.Abs(value)
	if err != nil {
		return "", err
	}
	root, err := filepath.Abs(moduleDir)
	if err != nil {
		return "", err
	}
	relative, err := filepath.Rel(root, absolute)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("generated artifact %q is outside module root", value)
	}
	return filepath.ToSlash(relative), nil
}
