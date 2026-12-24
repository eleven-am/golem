package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"reflect"

	"github.com/eleven-am/golem/go/internal/tooling/codegen/manifest"
	modelcodegen "github.com/eleven-am/golem/go/internal/tooling/codegen/model"
	"github.com/eleven-am/golem/go/internal/tooling/generate/pipeline"
)

// doctorGeneration is the published generation doctor compares with: its
// manifest and the application package that manifest names, or why they
// cannot be read.
type doctorGeneration struct {
	previous *manifest.Manifest
	app      modelcodegen.PackageSpec
	err      error
}

// generationMismatch is why the published generation is not current: a
// machine-readable cause, its explanation, and the module-relative artifact it
// concerns when there is one.
type generationMismatch struct {
	cause   string
	message string
	file    string
}

func readDoctorGeneration(module moduleIdentity) doctorGeneration {
	previous, err := readPreviousManifest(module.directory, manifest.DefaultPath)
	generation := doctorGeneration{previous: previous, err: err}
	if err == nil && previous != nil {
		generation.app, generation.err = doctorApplicationPackage(module, *previous)
	}
	return generation
}

// buildDoctorGeneration builds the generation the way check does: with the
// reviewed migrations when the history matches the schema, and otherwise
// without them, returning why the history cannot be used. A build failure is
// reported as a compile failure and returns false.
func buildDoctorGeneration(ctx context.Context, output *doctorOutput, analysis *pipeline.Analysis, history doctorHistory) (pipeline.Result, *generationMismatch, bool) {
	reviewed, mismatch := reviewDoctorHistory(analysis, history)
	built, err := analysis.Build(ctx, reviewed)
	if err != nil {
		output.addCompileFailure(err)
		return pipeline.Result{}, nil, false
	}
	return built, mismatch, true
}

func reviewDoctorHistory(analysis *pipeline.Analysis, history doctorHistory) ([]pipeline.ReviewedMigration, *generationMismatch) {
	if errors.Is(history.loadErr, errNoReviewedHistory) {
		return nil, &generationMismatch{cause: "history-missing", message: "there is no reviewed migration history to generate from"}
	}
	if history.loadErr != nil {
		return nil, &generationMismatch{cause: "history-unreadable", message: "the reviewed migration history cannot be read"}
	}
	reviewed, err := reviewGenerationHistory(analysis, history.state)
	if err != nil {
		return nil, &generationMismatch{cause: "history-differs", message: err.Error()}
	}
	return reviewed, nil
}

// diagnoseGeneration reports whether the published generation matches the
// one built from the schema and reviewed history, naming the cause and
// artifact when it does not.
func diagnoseGeneration(output *doctorOutput, module moduleIdentity, built pipeline.Result, mismatch *generationMismatch, generation doctorGeneration) {
	if mismatch == nil && generation.err != nil {
		mismatch = &generationMismatch{cause: "manifest-invalid", message: generation.err.Error(), file: manifest.DefaultPath}
	}
	if mismatch == nil {
		mismatch = verifyGeneratedPublication(module.directory, built.Prospective)
	}
	if mismatch == nil {
		output.Generation = "current"
		output.add("GOLEM_DOCTOR_GENERATION_CURRENT", "info")
		return
	}
	output.addDetail(doctorDiagnostic{Code: "GOLEM_DOCTOR_GENERATION_INCOMPATIBLE", Severity: "error", Cause: mismatch.cause, Message: mismatch.message, File: mismatch.file})
}

// verifyGeneratedPublication compares the published manifest and every
// artifact it lists with the prospective generation, and returns the first
// difference, or nil when the publication is current.
func verifyGeneratedPublication(moduleDir string, prospective manifest.Result) *generationMismatch {
	encoded, err := os.ReadFile(filepath.Join(moduleDir, filepath.FromSlash(manifest.DefaultPath)))
	if err != nil {
		return unreadablePublication(err, "manifest", manifest.DefaultPath)
	}
	actual, err := manifest.Parse(encoded)
	if err != nil || !bytes.Equal(encoded, prospective.Bytes) || !reflect.DeepEqual(actual, prospective.Manifest) {
		return &generationMismatch{cause: "manifest-stale", message: "the generated manifest differs from the generation the schema and reviewed history produce; run golem generate", file: manifest.DefaultPath}
	}
	for _, entry := range actual.Artifacts {
		content, err := os.ReadFile(filepath.Join(moduleDir, filepath.FromSlash(entry.Path)))
		if err != nil {
			return unreadablePublication(err, "artifact", entry.Path)
		}
		if manifest.ContentHash(content) != entry.ContentSHA256 {
			return &generationMismatch{cause: "artifact-edited", message: "the generated artifact differs from its manifest entry; regenerate it instead of editing it", file: entry.Path}
		}
	}
	return nil
}

func unreadablePublication(err error, kind, file string) *generationMismatch {
	if errors.Is(err, os.ErrNotExist) {
		return &generationMismatch{cause: kind + "-missing", message: "the generated " + kind + " is missing; run golem generate", file: file}
	}
	return &generationMismatch{cause: kind + "-unreadable", message: "the generated " + kind + " cannot be read", file: file}
}

func doctorApplicationPackage(module moduleIdentity, value manifest.Manifest) (modelcodegen.PackageSpec, error) {
	registryDirectory := ""
	for _, entry := range value.Artifacts {
		if entry.Kind != manifest.ArtifactRegistryGo {
			continue
		}
		if registryDirectory != "" {
			return modelcodegen.PackageSpec{}, errors.New("generated publication has multiple application registries")
		}
		registryDirectory = path.Dir(entry.Path)
	}
	if registryDirectory == "" {
		return modelcodegen.PackageSpec{}, errors.New("generated publication has no application registry")
	}
	return resolveApplicationPackage(module.directory, module, filepath.FromSlash(registryDirectory))
}
