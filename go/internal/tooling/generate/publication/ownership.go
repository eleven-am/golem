package publication

import (
	"fmt"

	"github.com/eleven-am/golem/go/internal/tooling/codegen/manifest"
)

func requireStaleOwnership(path string, old manifest.Entry, content []byte) error {
	if old.Kind == manifest.ArtifactRegistryData {
		if manifest.ContentHash(content) != old.ContentSHA256 {
			return fmt.Errorf("refusing to remove modified generated registry data %q", path)
		}
		return nil
	}
	if old.GeneratedHeader == "" || !fileHasHeader(content, old.GeneratedHeader) {
		return fmt.Errorf("refusing to remove stale path %q without its exact generated ownership header", path)
	}
	return nil
}
