package nestedwrites

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/eleven-am/golem/go/internal/tooling/codegen/manifest"
)

// BaselineState says whether a previously published GraphQL schema exists to
// compare against.
type BaselineState string

const (
	// BaselineNone means no GraphQL schema was published before, so no client
	// input can have been removed.
	BaselineNone BaselineState = "none"
	// BaselinePublished means the published schema matches its manifest entry.
	BaselinePublished BaselineState = "published"
	// BaselineEdited means the published schema file no longer matches the
	// content hash its manifest recorded, so removals cannot be stated.
	BaselineEdited BaselineState = "edited"
)

// Baseline is the GraphQL schema the previous generation published.
type Baseline struct {
	State BaselineState
	SDL   string
}

// ReadBaseline reads the GraphQL schema recorded by previous from the module
// at moduleDir. A nil manifest, a manifest without a GraphQL schema artifact
// or a missing file yields BaselineNone; a file whose content hash differs
// from the manifest yields BaselineEdited. It fails only when the file exists
// and cannot be read.
func ReadBaseline(moduleDir string, previous *manifest.Manifest) (Baseline, error) {
	if previous == nil {
		return Baseline{State: BaselineNone}, nil
	}
	for _, entry := range previous.Artifacts {
		if entry.Kind != manifest.ArtifactGraphQLSDL {
			continue
		}
		content, err := os.ReadFile(filepath.Join(moduleDir, filepath.FromSlash(entry.Path)))
		if errors.Is(err, os.ErrNotExist) {
			return Baseline{State: BaselineNone}, nil
		}
		if err != nil {
			return Baseline{}, err
		}
		if manifest.ContentHash(content) != entry.ContentSHA256 {
			return Baseline{State: BaselineEdited}, nil
		}
		return Baseline{State: BaselinePublished, SDL: string(content)}, nil
	}
	return Baseline{State: BaselineNone}, nil
}
