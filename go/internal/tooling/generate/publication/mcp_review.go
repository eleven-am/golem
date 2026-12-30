package publication

import (
	"encoding/json"
	"fmt"
	"path/filepath"

	"github.com/eleven-am/golem/go/internal/tooling/codegen/manifest"
	"github.com/eleven-am/golem/go/internal/tooling/mcp/catalog"
)

// MCPReview records a normalized change and the digest of the candidate to review.
type MCPReview struct {
	Path    string           `json:"path"`
	Changes []catalog.Change `json:"changes"`
	Digest  string           `json:"acceptanceDigest,omitempty"`
}

func isMCPCatalog(entry manifest.Entry) bool {
	return entry.Kind == manifest.ArtifactMetadata && filepath.Base(entry.Path) == catalog.Filename
}

func recordMCPReview(result *Result, path string, previous, prospective []byte) error {
	changes, err := catalog.Compare(previous, prospective)
	if err != nil {
		return err
	}
	if len(changes) == 0 {
		return nil
	}
	review := MCPReview{Path: path, Changes: changes}
	for _, change := range changes {
		if change.RequiresAcceptance() {
			review.Digest = manifest.ContentHash([]byte(path + "\n" + manifest.ContentHash(previous) + "\n" + manifest.ContentHash(prospective)))
			break
		}
	}
	result.MCPReviews = append(result.MCPReviews, review)
	return nil
}

func approveMCPReviews(reviews []MCPReview, accepted string) error {
	for _, review := range reviews {
		if review.Digest != "" && review.Digest != accepted {
			report, err := json.Marshal(review)
			if err != nil {
				return err
			}
			return fmt.Errorf("review MCP catalog expansion and rerun with --accept-mcp-catalog=%s\n%s", review.Digest, report)
		}
	}
	return nil
}
