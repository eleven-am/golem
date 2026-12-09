// Package workflow composes reviewed provider migration history in memory. It
// performs no publication or database work.
package workflow

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/migration"
	"github.com/eleven-am/golem/go/internal/physical"
	codegenmanifest "github.com/eleven-am/golem/go/internal/tooling/codegen/manifest"
	"github.com/eleven-am/golem/go/internal/tooling/generate/pipeline"
)

const (
	DefaultRoot         = "migrations"
	PublicationFilename = ".golem-publication.json"
	GeneratorVersion    = "golem-p1-migration-v1"
)

var slugPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)

type Provider struct {
	Result pipeline.ProviderResult
	Render func(migration.ManifestEntry) ([]byte, error)
}

type NewRequest struct {
	ModuleDir           string
	Root                string
	Name                string
	ModelFingerprint    ir.Fingerprint
	ContractFingerprint ir.Fingerprint
	Model               ir.ModelIR
	PreviousModel       *ir.ModelIR
	Providers           []Provider
	Approvals           []migration.OperationID
}

type NewResult struct {
	Prospective     codegenmanifest.Result
	PublicationPath string
	MigrationID     migration.MigrationID
	Providers       []ir.Provider
	Pending         *PendingBackfill
}

type History struct {
	Provider physical.ProviderManifest
	Manifest migration.Manifest
	Files    map[string][]byte
}

type State struct {
	Publication          *codegenmanifest.Manifest
	PublicationPath      string
	Artifacts            []codegenmanifest.Artifact
	Histories            map[ir.Provider]History
	HeadModel            *ir.ModelIR
	HeadModelFingerprint ir.Fingerprint
	HeadModelSnapshot    []byte
}

func PublishedProviders(moduleDir, root string) ([]ir.Provider, error) {
	canonical, err := canonicalRoot(root)
	if err != nil {
		return nil, err
	}
	encoded, err := os.ReadFile(filepath.Join(moduleDir, filepath.FromSlash(path.Join(canonical, PublicationFilename))))
	if err != nil {
		return nil, err
	}
	value, err := codegenmanifest.ParseHistorical(encoded)
	if err != nil {
		return nil, err
	}
	providers := make([]ir.Provider, len(value.ProviderFingerprints))
	for index, fingerprint := range value.ProviderFingerprints {
		providers[index] = fingerprint.Provider
	}
	return providers, nil
}

// ReadModelHead returns the exact reviewed logical head before compilation.
// It performs every history check independent of a provider renderer.
func ReadModelHead(moduleDir, root string) (*ir.ModelIR, error) {
	state, err := loadReviewedState(context.Background(), moduleDir, root)
	if err != nil || state.Publication == nil {
		return nil, err
	}
	return state.HeadModel, nil
}

func PrepareNew(ctx context.Context, request NewRequest) (NewResult, error) {
	return prepareNew(ctx, request, nil)
}

func prepareNew(ctx context.Context, request NewRequest, correction *DataCorrectionRequest) (NewResult, error) {
	if err := ctx.Err(); err != nil {
		return NewResult{}, err
	}
	if !slugPattern.MatchString(request.Name) {
		return NewResult{}, fmt.Errorf("migration name %q must match [a-z][a-z0-9_]{0,62}", request.Name)
	}
	root, err := canonicalRoot(request.Root)
	if err != nil {
		return NewResult{}, err
	}
	preview, err := Preview(ctx, PreviewRequest{
		ModuleDir: request.ModuleDir, Root: root, ModelFingerprint: request.ModelFingerprint,
		Model: request.Model, PreviousModel: request.PreviousModel, Providers: request.Providers,
	})
	if err != nil {
		return NewResult{}, err
	}
	state, headLength := preview.State, preview.HeadLength
	if correction != nil {
		if err := prepareDataCorrectionPreview(&preview, request, correction.Field); err != nil {
			return NewResult{}, err
		}
	}
	if err := validateNewHeadLength(headLength); err != nil {
		return NewResult{}, err
	}
	providers := make([]Provider, len(preview.Providers))
	for index := range preview.Providers {
		providers[index] = preview.Providers[index].Provider
	}
	id := migration.MigrationID(fmt.Sprintf("%04d_%s", headLength+1, request.Name))
	beforeModel, beforeModelFingerprint := preview.BeforeModel, preview.BeforeModelFingerprint
	beforeModelBytes, err := reviewedBeforeModelSnapshotBytes(state, root, headLength)
	if err != nil {
		return NewResult{}, err
	}
	afterModelBytes, _ := modelSnapshotBytes(request.Model)
	beforeStorage, beforeErr := ir.MigrationModelFingerprint(beforeModel)
	afterStorage, afterErr := ir.MigrationModelFingerprint(request.Model)
	if beforeErr != nil || afterErr != nil {
		return NewResult{}, fmt.Errorf("migration storage model could not be established")
	}
	if correction != nil {
		request.Model = beforeModel
		request.ModelFingerprint = beforeModelFingerprint
		afterModelBytes = append([]byte(nil), beforeModelBytes...)
	}
	approved := map[migration.OperationID]bool{}
	for _, operationID := range request.Approvals {
		if operationID == "" || approved[operationID] {
			return NewResult{}, fmt.Errorf("migration approval contains an empty or duplicate operation ID %q", operationID)
		}
		approved[operationID] = true
	}
	usedApprovals := map[migration.OperationID]bool{}
	physicalChanged := false

	artifactByPath := map[string]codegenmanifest.Artifact{}
	for _, artifact := range state.Artifacts {
		artifactByPath[artifact.Path] = artifact
	}
	if err := missingApprovals(preview.Providers, approved); err != nil {
		return NewResult{}, err
	}
	var changedProviders []ir.Provider
	for _, providerPreview := range preview.Providers {
		provider := providerPreview.Provider
		providerID := provider.Result.Provider.Provider
		history := state.Histories[providerID]
		before, after, plan := providerPreview.Before, providerPreview.After, providerPreview.Plan
		parentID, parentChain := migration.MigrationID(""), migration.Digest("")
		if len(history.Manifest.Entries) != 0 {
			head := history.Manifest.Entries[len(history.Manifest.Entries)-1]
			parentID, parentChain = head.ID, head.ChainHash
		}
		backfills := pendingBackfillOperations(migration.ManifestEntry{Operations: plan.Operations})
		pendingRequiredColumn := len(backfills) != 0
		if pendingRequiredColumn && (len(providers) != 1 || len(backfills) != 1) {
			return NewResult{}, requiredFieldWithoutDefault(after, backfills, len(providers) != 1)
		}
		var approvals []migration.Approval
		var risks []migration.OperationRisk
		for _, operation := range plan.Operations {
			risks = append(risks, migration.OperationRisk{OperationID: operation.ID, Risk: operation.Risk})
			if migration.PlanRequiresApproval(plan, operation) {
				if pendingRequiredColumn && migration.BackfillOwnsOperation(after, ir.FieldID(backfills[0].ObjectID), operation) {
					continue
				}
				if pendingRequiredColumn {
					return NewResult{}, fmt.Errorf("pending reviewed backfill cannot include unrelated approval operation %s", operation.ID)
				}
				if !approved[operation.ID] {
					return NewResult{}, fmt.Errorf("provider %s operation %s risk %s requires --approve %s", providerID, operation.ID, operation.Risk, operation.ID)
				}
				usedApprovals[operation.ID] = true
				approvals = append(approvals, migration.Approval{OperationID: operation.ID, Risk: operation.Risk, Before: operation.Before, After: operation.After})
			}
		}
		if !pendingRequiredColumn {
			if err := migration.ValidatePlan(plan, approvals); err != nil {
				return NewResult{}, fmt.Errorf("provider %s: %w", providerID, err)
			}
		}
		physicalChanged = physicalChanged || len(plan.Operations) != 0
		allowlist, _ := physical.UnmanagedAllowlistFingerprint(after)
		entry := migration.ManifestEntry{
			ID: id, ParentID: parentID, ParentChainHash: parentChain,
			Operations: plan.Operations, Phases: plan.Phases, Risks: risks, Approvals: approvals,
			BeforeModel: migration.Digest(beforeModelFingerprint), AfterModel: migration.Digest(request.ModelFingerprint),
			BeforePhysical: plan.BeforeFingerprint, AfterPhysical: plan.AfterFingerprint,
			BeforeSnapshot: before, AfterSnapshot: after, UnmanagedAllowlistDigest: migration.Digest(allowlist.String()),
		}
		prefix := path.Join(root, string(providerID), string(id))
		if correction != nil {
			operation := plan.Operations[0]
			field := ir.FieldID(operation.ObjectID)
			model, _ := migration.BackfillOwner(after, field)
			filename := prefix + ".data.sql"
			entry.Manual = []migration.ManualCompanion{{OperationID: operation.ID, File: migration.FileChecksum{Path: filename, SHA256: migration.Checksum(correction.SQL)}, Postcondition: migration.DataCorrectionPostcondition(model, field)}}
			if history.Files == nil {
				history.Files = map[string][]byte{}
			}
			history.Files[filename] = append([]byte(nil), correction.SQL...)
			artifactByPath[filename] = codegenmanifest.Artifact{Path: filename, Kind: codegenmanifest.ArtifactMigrationSQL, Content: append([]byte(nil), correction.SQL...), Immutable: true}
		}
		if pendingRequiredColumn {
			pending, pendingErr := newPendingBackfill(request.ModuleDir, root, entry, request.Model, beforeModel, request.ModelFingerprint, request.ContractFingerprint, provider.Result.Fingerprint, provider.Result.SystemFingerprint)
			if pendingErr != nil {
				return NewResult{}, pendingErr
			}
			return NewResult{PublicationPath: path.Join(root, PublicationFilename), MigrationID: id, Providers: []ir.Provider{providerID}, Pending: &pending}, nil
		}
		sql, err := provider.Render(entry)
		if err != nil {
			return NewResult{}, fmt.Errorf("render provider %s migration %s: %w", providerID, id, err)
		}
		beforeBytes, err := historicalSnapshotBytes(before)
		if err != nil {
			return NewResult{}, err
		}
		afterBytes, err := historicalSnapshotBytes(after)
		if err != nil {
			return NewResult{}, err
		}
		newFiles := map[string][]byte{
			prefix + ".sql":                  sql,
			prefix + ".before.snapshot.json": beforeBytes,
			prefix + ".after.snapshot.json":  afterBytes,
		}
		paths := make([]string, 0, len(newFiles))
		for filename := range newFiles {
			paths = append(paths, filename)
		}
		sort.Strings(paths)
		for _, filename := range paths {
			entry.Files = append(entry.Files, migration.FileChecksum{Path: filename, SHA256: migration.Checksum(newFiles[filename])})
			kind := codegenmanifest.ArtifactMigrationSnapshot
			if strings.HasSuffix(filename, ".sql") {
				kind = codegenmanifest.ArtifactMigrationSQL
			}
			artifactByPath[filename] = codegenmanifest.Artifact{Path: filename, Kind: kind, Content: newFiles[filename], Immutable: true}
		}
		entry.ChainHash = migration.ChainHash(entry)
		history.Manifest.Entries = append(history.Manifest.Entries, entry)
		if len(history.Manifest.Entries) == 1 {
			history.Manifest = migration.Manifest{
				FormatVersion: migration.ManifestFormatVersion, CanonicalVersion: migration.ManifestCanonicalVersion,
				HashAlgorithm: "sha256", GeneratorVersion: GeneratorVersion, Provider: provider.Result.Provider,
				Entries: history.Manifest.Entries,
			}
		} else {
			// The manifest is the mutable head of an immutable entry chain. Record
			// an explicitly supported provider-runtime transition there while old
			// entry snapshots retain their provider identity byte-for-byte.
			history.Manifest.Provider = provider.Result.Provider
		}
		for filename, content := range newFiles {
			if history.Files == nil {
				history.Files = map[string][]byte{}
			}
			history.Files[filename] = content
		}
		manifestBytes, err := migration.EncodeManifest(history.Manifest, history.Files)
		if err != nil {
			return NewResult{}, fmt.Errorf("encode provider %s history: %w", providerID, err)
		}
		manifestPath := path.Join(root, string(providerID), "manifest.json")
		artifactByPath[manifestPath] = codegenmanifest.Artifact{Path: manifestPath, Kind: codegenmanifest.ArtifactMigrationManifest, Content: manifestBytes}
		changedProviders = append(changedProviders, providerID)
	}
	if correction == nil && beforeStorage == afterStorage && !physicalChanged {
		return NewResult{}, fmt.Errorf("migration has no logical or physical schema changes; contract-only changes belong to generate")
	}
	modelPrefix := path.Join(root, "models", string(id))
	artifactByPath[modelPrefix+".before.snapshot.json"] = codegenmanifest.Artifact{Path: modelPrefix + ".before.snapshot.json", Kind: codegenmanifest.ArtifactMigrationSnapshot, Content: beforeModelBytes, Immutable: true}
	artifactByPath[modelPrefix+".after.snapshot.json"] = codegenmanifest.Artifact{Path: modelPrefix + ".after.snapshot.json", Kind: codegenmanifest.ArtifactMigrationSnapshot, Content: afterModelBytes, Immutable: true}
	for operationID := range approved {
		if !usedApprovals[operationID] {
			return NewResult{}, fmt.Errorf("approval %s does not name a current DataLoss or Manual operation", operationID)
		}
	}
	artifacts := make([]codegenmanifest.Artifact, 0, len(artifactByPath))
	for _, artifact := range artifactByPath {
		artifacts = append(artifacts, artifact)
	}
	fingerprints := make([]codegenmanifest.ProviderFingerprint, len(providers))
	for index, provider := range providers {
		fingerprints[index] = codegenmanifest.ProviderFingerprint{Provider: provider.Result.Provider.Provider, Fingerprint: provider.Result.Fingerprint, SystemFingerprint: provider.Result.SystemFingerprint}
	}
	prospective, err := codegenmanifest.Build(codegenmanifest.Request{
		ModelFingerprint: request.ModelFingerprint, ContractFingerprint: request.ContractFingerprint,
		ProviderFingerprints: fingerprints, GeneratorVersion: GeneratorVersion,
		TemplateABIVersion: codegenmanifest.TemplateABIVersion, Artifacts: artifacts,
	})
	if err != nil {
		return NewResult{}, err
	}
	return NewResult{Prospective: prospective, PublicationPath: path.Join(root, PublicationFilename), MigrationID: id, Providers: changedProviders}, nil
}

func requiredFieldWithoutDefault(after physical.PhysicalSchema, backfills []migration.Operation, multipleProviders bool) error {
	fields := make([]string, 0, len(backfills))
	for _, operation := range backfills {
		name := operation.ObjectID
		for _, table := range after.Tables {
			for _, column := range table.Columns {
				if string(column.ID) == operation.ObjectID {
					name = string(table.Name) + "." + string(column.Name)
				}
			}
		}
		fields = append(fields, name)
	}
	sort.Strings(fields)
	if multipleProviders {
		return fmt.Errorf("required field %s is added without a default, so existing rows would have no value; declare a default or make the field optional (reviewed backfills currently require a single SQLite or PostgreSQL provider; multi-provider companion publication is not supported)", strings.Join(fields, ", "))
	}
	return fmt.Errorf("required fields %s are added without defaults; a reviewed backfill migration adds exactly one required field, so declare defaults, make the fields optional, or add them in separate migrations", strings.Join(fields, ", "))
}

func missingApprovals(providers []PreviewProvider, approved map[migration.OperationID]bool) error {
	var lines []string
	var flags []string
	flagged := map[migration.OperationID]bool{}
	for _, providerPreview := range providers {
		plan := providerPreview.Plan
		if len(pendingBackfillOperations(migration.ManifestEntry{Operations: plan.Operations})) != 0 {
			continue
		}
		for _, operation := range plan.Operations {
			if approved[operation.ID] || !migration.PlanRequiresApproval(plan, operation) {
				continue
			}
			lines = append(lines, fmt.Sprintf("provider %s %s operation %s risk %s requires --approve %s", providerPreview.Provider.Result.Provider.Provider, operation.Kind, operation.ID, migration.PlanOperationRisk(plan, operation), operation.ID))
			if !flagged[operation.ID] {
				flagged[operation.ID] = true
				flags = append(flags, "--approve "+string(operation.ID))
			}
		}
	}
	if len(lines) == 0 {
		return nil
	}
	return fmt.Errorf("migration needs %d reviewed approvals; rerun with %s\n%s", len(flags), strings.Join(flags, " "), strings.Join(lines, "\n"))
}

func validateNewHeadLength(headLength int) error {
	if headLength >= 9999 {
		return fmt.Errorf("migration history cannot allocate the next four-digit sequence")
	}
	return nil
}

func Load(ctx context.Context, moduleDir, root string, providers []Provider) (State, error) {
	if err := ctx.Err(); err != nil {
		return State{}, err
	}
	state, err := loadReviewedState(ctx, moduleDir, root)
	if err != nil {
		return State{}, err
	}
	if state.Publication == nil {
		state.Histories = emptyHistories(providers)
		return state, nil
	}
	expected := map[ir.Provider]Provider{}
	for _, provider := range providers {
		expected[provider.Result.Provider.Provider] = provider
	}
	for providerID, provider := range expected {
		history, exists := state.Histories[providerID]
		if !exists {
			return State{}, fmt.Errorf("migration publication is missing provider %s manifest", providerID)
		}
		if !physical.CompatibleProviderHistory(history.Provider, provider.Result.Provider) {
			return State{}, fmt.Errorf("migration provider %s manifest identity differs from the current provider", providerID)
		}
		for _, entry := range history.Manifest.Entries {
			if provider.Render != nil {
				rendered, renderErr := provider.Render(entry)
				if renderErr != nil || !bytes.Equal(rendered, history.Files[path.Join(path.Dir(state.PublicationPath), string(providerID), string(entry.ID))+".sql"]) {
					return State{}, fmt.Errorf("provider %s migration %s SQL differs from deterministic rendering", providerID, entry.ID)
				}
			}
		}
	}
	for providerID := range state.Histories {
		if _, ok := expected[providerID]; !ok {
			return State{}, fmt.Errorf("migration publication contains undeclared provider %s", providerID)
		}
	}
	return state, nil
}

func loadReviewedState(ctx context.Context, moduleDir, root string) (State, error) {
	if err := ctx.Err(); err != nil {
		return State{}, err
	}
	canonical, err := canonicalRoot(root)
	if err != nil {
		return State{}, err
	}
	publicationPath := path.Join(canonical, PublicationFilename)
	encoded, err := os.ReadFile(filepath.Join(moduleDir, filepath.FromSlash(publicationPath)))
	if errors.Is(err, os.ErrNotExist) {
		return State{PublicationPath: publicationPath, Histories: map[ir.Provider]History{}}, nil
	}
	if err != nil {
		return State{}, err
	}
	publication, err := codegenmanifest.ParseHistorical(encoded)
	if err != nil {
		return State{}, err
	}
	state := State{Publication: &publication, PublicationPath: publicationPath, Histories: map[ir.Provider]History{}}
	contents := map[string][]byte{}
	referenced := map[string]bool{}
	for _, entry := range publication.Artifacts {
		if !strings.HasPrefix(entry.Path, canonical+"/") || !migrationArtifactKind(entry.Kind) {
			return State{}, fmt.Errorf("migration publication contains out-of-scope artifact %q", entry.Path)
		}
		content, readErr := os.ReadFile(filepath.Join(moduleDir, filepath.FromSlash(entry.Path)))
		if readErr != nil {
			return State{}, fmt.Errorf("read migration artifact %s: %w", entry.Path, readErr)
		}
		if codegenmanifest.ContentHash(content) != entry.ContentSHA256 {
			return State{}, fmt.Errorf("migration artifact %s was rewritten", entry.Path)
		}
		if entry.Kind != codegenmanifest.ArtifactMigrationManifest && !entry.Immutable {
			return State{}, fmt.Errorf("reviewed migration artifact %s is not immutable", entry.Path)
		}
		state.Artifacts = append(state.Artifacts, codegenmanifest.Artifact{Path: entry.Path, Kind: entry.Kind, Content: content, GeneratedHeader: entry.GeneratedHeader, Immutable: entry.Immutable})
		contents[entry.Path] = content
	}
	for _, artifact := range state.Artifacts {
		if artifact.Kind != codegenmanifest.ArtifactMigrationManifest {
			continue
		}
		value, parseErr := migration.ParseManifest(artifact.Content)
		if parseErr != nil {
			return State{}, parseErr
		}
		providerID := value.Provider.Provider
		if _, duplicate := state.Histories[providerID]; duplicate {
			return State{}, fmt.Errorf("migration publication contains duplicate provider manifest %s", providerID)
		}
		expectedPath := path.Join(canonical, string(providerID), "manifest.json")
		if artifact.Path != expectedPath {
			return State{}, fmt.Errorf("provider %s migration manifest is not at canonical path %s", providerID, expectedPath)
		}
		files := map[string][]byte{}
		for _, entry := range value.Entries {
			for _, file := range entry.Files {
				content, ok := contents[file.Path]
				if !ok {
					return State{}, fmt.Errorf("migration %s file %s is absent from publication", entry.ID, file.Path)
				}
				files[file.Path] = content
				referenced[file.Path] = true
			}
			for _, companion := range entry.Manual {
				content, ok := contents[companion.File.Path]
				if !ok {
					return State{}, fmt.Errorf("migration %s manual companion %s is absent from publication", entry.ID, companion.File.Path)
				}
				files[companion.File.Path] = content
				referenced[companion.File.Path] = true
			}
			if err := verifyEntryArtifacts(canonical, providerID, entry, files); err != nil {
				return State{}, err
			}
		}
		if err := migration.VerifyManifest(value, files); err != nil {
			return State{}, fmt.Errorf("verify provider %s migration history: %w", providerID, err)
		}
		referenced[artifact.Path] = true
		state.Histories[providerID] = History{Provider: value.Provider, Manifest: value, Files: files}
	}
	if len(state.Histories) == 0 {
		return State{}, fmt.Errorf("migration publication contains no provider manifests")
	}
	if err := loadModelHistory(canonical, contents, state.Histories, &state); err != nil {
		return State{}, err
	}
	if state.HeadModel == nil {
		return State{}, fmt.Errorf("migration publication has no reviewed ModelIR head")
	}
	var entries []migration.ManifestEntry
	for _, history := range state.Histories {
		entries = history.Manifest.Entries
		break
	}
	for _, entry := range entries {
		prefix := path.Join(canonical, "models", string(entry.ID))
		referenced[prefix+".before.snapshot.json"] = true
		referenced[prefix+".after.snapshot.json"] = true
	}
	for _, artifact := range state.Artifacts {
		if !referenced[artifact.Path] {
			return State{}, fmt.Errorf("migration publication contains unreferenced artifact %q", artifact.Path)
		}
	}
	if publication.ModelFingerprint != state.HeadModelFingerprint {
		return State{}, fmt.Errorf("migration publication ModelFingerprint differs from the immutable ModelIR head")
	}
	publicationProviders := map[ir.Provider]codegenmanifest.ProviderFingerprint{}
	for _, fingerprint := range publication.ProviderFingerprints {
		publicationProviders[fingerprint.Provider] = fingerprint
	}
	for providerID, history := range state.Histories {
		if len(history.Manifest.Entries) == 0 {
			return State{}, fmt.Errorf("migration publication provider %s has no immutable physical head", providerID)
		}
		head := history.Manifest.Entries[len(history.Manifest.Entries)-1]
		published, exists := publicationProviders[providerID]
		if !exists || published.Fingerprint != ir.Fingerprint(head.AfterPhysical) {
			return State{}, fmt.Errorf("migration publication provider %s fingerprint differs from the immutable physical head", providerID)
		}
		headSystem, systemErr := physical.HistoricalSystemFingerprint(head.AfterSnapshot)
		if systemErr != nil || published.SystemFingerprint != ir.Fingerprint(headSystem.String()) {
			return State{}, fmt.Errorf("migration publication provider %s system fingerprint differs from the immutable system head", providerID)
		}
		delete(publicationProviders, providerID)
	}
	if len(publicationProviders) != 0 {
		return State{}, fmt.Errorf("migration publication contains unbound provider fingerprints")
	}
	return state, nil
}

func canonicalProviders(values []Provider) ([]Provider, error) {
	result := append([]Provider(nil), values...)
	sort.Slice(result, func(i, j int) bool { return result[i].Result.Provider.Provider < result[j].Result.Provider.Provider })
	for index, provider := range result {
		if provider.Result.Provider.Provider == "" || provider.Render == nil {
			return nil, fmt.Errorf("migration provider registry contains an incomplete provider")
		}
		physicalFingerprint, physicalErr := physical.PhysicalFingerprint(provider.Result.Schema)
		if physicalErr != nil || provider.Result.Fingerprint != ir.Fingerprint(physicalFingerprint.String()) {
			return nil, fmt.Errorf("migration provider %s has a stale physical fingerprint", provider.Result.Provider.Provider)
		}
		systemFingerprint, systemErr := physical.SystemFingerprint(provider.Result.Schema.Provider, provider.Result.Schema.System)
		if systemErr != nil || provider.Result.SystemFingerprint != ir.Fingerprint(systemFingerprint.String()) {
			return nil, fmt.Errorf("migration provider %s has a stale system fingerprint", provider.Result.Provider.Provider)
		}
		if index > 0 && result[index-1].Result.Provider.Provider == provider.Result.Provider.Provider {
			return nil, fmt.Errorf("migration provider registry contains duplicate provider %s", provider.Result.Provider.Provider)
		}
	}
	if len(result) == 0 {
		return nil, fmt.Errorf("migration workflow requires at least one declared provider")
	}
	return result, nil
}

func emptyHistories(providers []Provider) map[ir.Provider]History {
	result := map[ir.Provider]History{}
	for _, provider := range providers {
		result[provider.Result.Provider.Provider] = History{Provider: provider.Result.Provider, Manifest: migration.Manifest{
			FormatVersion: migration.ManifestFormatVersion, CanonicalVersion: migration.ManifestCanonicalVersion,
			HashAlgorithm: "sha256", GeneratorVersion: GeneratorVersion, Provider: provider.Result.Provider,
		}, Files: map[string][]byte{}}
	}
	return result
}

func canonicalEmpty(desired physical.PhysicalSchema) physical.PhysicalSchema {
	value, _ := physical.Normalize(physical.PhysicalSchema{
		Version: desired.Version, CanonicalVersion: desired.CanonicalVersion,
		Provider: desired.Provider, Namespace: desired.Namespace,
	})
	return value
}

func historicalSnapshotBytes(value physical.PhysicalSchema) ([]byte, error) {
	return physical.MarshalHistoricalSnapshotJSON(value)
}

func modelSnapshotBytes(value ir.ModelIR) ([]byte, error) {
	canonical, err := ir.CanonicalModel(value)
	if err != nil {
		return nil, err
	}
	var normalized ir.ModelIR
	if err := json.Unmarshal(canonical, &normalized); err != nil {
		return nil, err
	}
	encoded, err := json.MarshalIndent(normalized, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(encoded, '\n'), nil
}

func reviewedBeforeModelSnapshotBytes(state State, root string, headLength int) ([]byte, error) {
	if headLength == 0 {
		return modelSnapshotBytes(ir.CanonicalEmptyModel())
	}
	if state.HeadModelFingerprint == "" {
		return nil, fmt.Errorf("reviewed ModelIR head fingerprint is absent")
	}
	var headID migration.MigrationID
	for providerID, history := range state.Histories {
		if len(history.Manifest.Entries) != headLength {
			return nil, fmt.Errorf("provider %s migration head length changed during authoring", providerID)
		}
		candidate := history.Manifest.Entries[headLength-1].ID
		if headID == "" {
			headID = candidate
		} else if candidate != headID {
			return nil, fmt.Errorf("declared provider model heads are not in lockstep")
		}
	}
	if headID == "" {
		return nil, fmt.Errorf("reviewed ModelIR head migration is absent")
	}
	expectedPath := path.Join(root, "models", string(headID)+".after.snapshot.json")
	var matched *codegenmanifest.Artifact
	for index := range state.Artifacts {
		artifact := &state.Artifacts[index]
		if artifact.Path != expectedPath {
			continue
		}
		if matched != nil {
			return nil, fmt.Errorf("reviewed ModelIR head artifact %s is duplicated", expectedPath)
		}
		matched = artifact
	}
	if matched == nil || matched.Kind != codegenmanifest.ArtifactMigrationSnapshot || !matched.Immutable {
		return nil, fmt.Errorf("reviewed ModelIR head artifact %s is absent or not immutable", expectedPath)
	}
	snapshot, err := parseModelSnapshot(matched.Content)
	if err != nil || snapshot.Fingerprint != state.HeadModelFingerprint {
		return nil, fmt.Errorf("reviewed ModelIR head artifact %s does not match its frozen fingerprint", expectedPath)
	}
	return append([]byte(nil), matched.Content...), nil
}

func loadModelHistory(root string, contents map[string][]byte, histories map[ir.Provider]History, state *State) error {
	var reference []migration.ManifestEntry
	haveReference := false
	for _, history := range histories {
		if !haveReference {
			reference = history.Manifest.Entries
			haveReference = true
			continue
		}
		if len(reference) != len(history.Manifest.Entries) {
			return fmt.Errorf("declared provider migration heads are not in lockstep")
		}
		for index := range reference {
			other := history.Manifest.Entries[index]
			if reference[index].ID != other.ID || reference[index].BeforeModel != other.BeforeModel || reference[index].AfterModel != other.AfterModel {
				return fmt.Errorf("declared provider model histories are not in lockstep")
			}
		}
	}
	var previous *ir.HistoricalModelSnapshot
	for index, entry := range reference {
		prefix := path.Join(root, "models", string(entry.ID))
		before, err := parseModelSnapshot(contents[prefix+".before.snapshot.json"])
		if err != nil {
			return fmt.Errorf("migration %s before ModelIR snapshot: %w", entry.ID, err)
		}
		after, err := parseModelSnapshot(contents[prefix+".after.snapshot.json"])
		if err != nil {
			return fmt.Errorf("migration %s after ModelIR snapshot: %w", entry.ID, err)
		}
		continuous := false
		if index == 0 {
			emptyBytes, emptyErr := ir.CanonicalModel(ir.CanonicalEmptyModel())
			beforeBytes, beforeErr := ir.CanonicalModel(before.Model)
			continuous = emptyErr == nil && beforeErr == nil && bytes.Equal(beforeBytes, emptyBytes)
		} else {
			continuous = previous != nil && bytes.Equal(before.Canonical, previous.Canonical) && before.Fingerprint == previous.Fingerprint
		}
		if !continuous || migration.Digest(before.Fingerprint) != entry.BeforeModel || migration.Digest(after.Fingerprint) != entry.AfterModel {
			return fmt.Errorf("migration %s ModelIR snapshot chain is stale or discontinuous", entry.ID)
		}
		previous = &after
	}
	if previous != nil {
		copy := previous.Model
		state.HeadModel = &copy
		state.HeadModelFingerprint = previous.Fingerprint
		head := reference[len(reference)-1]
		state.HeadModelSnapshot = append([]byte(nil), contents[path.Join(root, "models", string(head.ID)+".after.snapshot.json")]...)
	}
	return nil
}

func parseModelSnapshot(encoded []byte) (ir.HistoricalModelSnapshot, error) {
	return ir.DecodeHistoricalModelSnapshotJSON(encoded)
}

func verifyEntryArtifacts(root string, provider ir.Provider, entry migration.ManifestEntry, files map[string][]byte) error {
	prefix := path.Join(root, string(provider), string(entry.ID))
	expected := []string{prefix + ".after.snapshot.json", prefix + ".before.snapshot.json", prefix + ".sql"}
	actual := make([]string, len(entry.Files))
	for index, file := range entry.Files {
		actual[index] = file.Path
	}
	sort.Strings(actual)
	if !equalStrings(actual, expected) {
		return fmt.Errorf("provider %s migration %s does not contain the exact SQL/snapshot artifact set", provider, entry.ID)
	}
	before, err := historicalSnapshotBytes(entry.BeforeSnapshot)
	if err != nil || !bytes.Equal(before, files[prefix+".before.snapshot.json"]) {
		return fmt.Errorf("provider %s migration %s before snapshot artifact differs from embedded snapshot", provider, entry.ID)
	}
	after, err := historicalSnapshotBytes(entry.AfterSnapshot)
	if err != nil || !bytes.Equal(after, files[prefix+".after.snapshot.json"]) {
		return fmt.Errorf("provider %s migration %s after snapshot artifact differs from embedded snapshot", provider, entry.ID)
	}
	return nil
}

func canonicalRoot(value string) (string, error) {
	if value == "" {
		value = DefaultRoot
	}
	if filepath.IsAbs(value) || strings.Contains(value, `\`) {
		return "", fmt.Errorf("migration root %q must be canonical and module-relative", value)
	}
	cleaned := path.Clean(value)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || cleaned != value {
		return "", fmt.Errorf("migration root %q must be canonical and module-relative", value)
	}
	return cleaned, nil
}

func migrationArtifactKind(kind codegenmanifest.ArtifactKind) bool {
	return kind == codegenmanifest.ArtifactMigrationManifest || kind == codegenmanifest.ArtifactMigrationSQL || kind == codegenmanifest.ArtifactMigrationSnapshot
}

func equalStrings(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}
