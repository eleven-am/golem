package graphql

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"sort"

	"github.com/eleven-am/golem/go/golem"
)

type DocumentCheckProfile struct {
	policy documentCheckPolicy
}

type documentCheckBound struct {
	Field       string `json:"field"`
	Maximum     int    `json:"maximum"`
	TakeBounded *bool  `json:"takeBounded"`
	PageRoot    string `json:"pageRoot,omitempty"`
}

type documentCheckProfileJSON struct {
	FormatVersion uint16                `json:"formatVersion"`
	Contract      string                `json:"contract"`
	SDL           string                `json:"sdl"`
	Limits        *Limits               `json:"limits"`
	Introspection *bool                 `json:"introspection"`
	ListBounds    *[]documentCheckBound `json:"listBounds"`
}

func (checker *DocumentChecker) Profile() DocumentCheckProfile {
	if checker == nil {
		return DocumentCheckProfile{}
	}
	return DocumentCheckProfile{policy: checker.documentCheckPolicy}
}

func (profile DocumentCheckProfile) MarshalJSON() ([]byte, error) {
	policy := profile.policy
	if policy.schema == nil || policy.contractFingerprint == (golem.SchemaDigest{}) {
		return nil, fmt.Errorf("document check profile is not initialized")
	}
	keys := make([]string, 0, len(policy.listBounds.entries))
	for key := range policy.listBounds.entries {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	pageRoots := make(map[string]string, len(policy.listBounds.pageItems))
	for root, key := range policy.listBounds.pageItems {
		pageRoots[key] = root
	}
	bounds := make([]documentCheckBound, 0, len(keys))
	for _, key := range keys {
		takeBounded := !policy.listBounds.fixed[key]
		bounds = append(bounds, documentCheckBound{Field: key, Maximum: policy.listBounds.entries[key], TakeBounded: &takeBounded, PageRoot: pageRoots[key]})
	}
	return json.Marshal(documentCheckProfileJSON{
		FormatVersion: DocumentCheckFormatVersion, Contract: policy.contractFingerprint.String(), SDL: policy.sdl,
		Limits: &policy.limits, Introspection: &policy.introspection, ListBounds: &bounds,
	})
}

func ParseDocumentCheckProfile(encoded []byte) (DocumentCheckProfile, error) {
	var wire documentCheckProfileJSON
	if err := decodeDocumentCheckJSON(encoded, &wire); err != nil {
		return DocumentCheckProfile{}, fmt.Errorf("document check profile: %w", err)
	}
	if wire.FormatVersion != DocumentCheckFormatVersion {
		return DocumentCheckProfile{}, fmt.Errorf("document check profile format %d is unsupported", wire.FormatVersion)
	}
	decoded, err := hex.DecodeString(wire.Contract)
	var fingerprint golem.SchemaDigest
	if err != nil || len(decoded) != len(fingerprint) {
		return DocumentCheckProfile{}, fmt.Errorf("document check profile contract must be a SHA-256 fingerprint")
	}
	copy(fingerprint[:], decoded)
	if fingerprint == (golem.SchemaDigest{}) || fingerprint.String() != wire.Contract {
		return DocumentCheckProfile{}, fmt.Errorf("document check profile contract must be nonzero and canonical")
	}
	if wire.Limits == nil || wire.Introspection == nil || wire.ListBounds == nil {
		return DocumentCheckProfile{}, fmt.Errorf("document check profile is missing resolved configuration")
	}
	limits, err := NormalizeLimits(*wire.Limits)
	if err != nil || limits != *wire.Limits {
		return DocumentCheckProfile{}, fmt.Errorf("document check profile must contain valid resolved limits")
	}
	bounds := ListBounds{entries: map[string]int{}, fixed: map[string]bool{}, pageItems: map[string]string{}}
	for _, bound := range *wire.ListBounds {
		if bound.TakeBounded == nil {
			return DocumentCheckProfile{}, fmt.Errorf("document check profile is missing list narrowing policy")
		}
		if _, exists := bounds.entries[bound.Field]; exists {
			return DocumentCheckProfile{}, fmt.Errorf("document check profile repeats a list bound")
		}
		bounds.entries[bound.Field], bounds.fixed[bound.Field] = bound.Maximum, !*bound.TakeBounded
		if bound.PageRoot != "" {
			if _, exists := bounds.pageItems[bound.PageRoot]; exists {
				return DocumentCheckProfile{}, fmt.Errorf("document check profile repeats a generated page root")
			}
			bounds.pageItems[bound.PageRoot] = bound.Field
		}
	}
	checker, err := NewDocumentChecker(DocumentCheckConfig{
		SDL: wire.SDL, Limits: limits, ListBounds: bounds,
		Introspection: *wire.Introspection, ContractFingerprint: fingerprint,
	})
	if err != nil {
		return DocumentCheckProfile{}, err
	}
	return checker.Profile(), nil
}

func NewDocumentCheckerFromProfile(profile DocumentCheckProfile) (*DocumentChecker, error) {
	if profile.policy.schema == nil || profile.policy.contractFingerprint == (golem.SchemaDigest{}) {
		return nil, fmt.Errorf("document check profile is not initialized")
	}
	return &DocumentChecker{documentCheckPolicy: profile.policy}, nil
}

func decodeDocumentCheckJSON(encoded []byte, target any) error {
	if len(encoded) > DocumentCheckMaxBytes {
		return fmt.Errorf("document check JSON exceeds %d bytes", DocumentCheckMaxBytes)
	}
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.DisallowUnknownFields()
	decoder.UseNumber()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("document check JSON must contain exactly one value")
	}
	return nil
}
