package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/migration"
	"github.com/eleven-am/golem/go/internal/physical"
	"github.com/eleven-am/golem/go/internal/tooling/codegen/manifest"
	modelcodegen "github.com/eleven-am/golem/go/internal/tooling/codegen/model"
	"github.com/eleven-am/golem/go/internal/tooling/compiler/compile"
	"github.com/eleven-am/golem/go/internal/tooling/generate/nestedwrites"
	"github.com/eleven-am/golem/go/internal/tooling/generate/pipeline"
	"github.com/eleven-am/golem/go/internal/tooling/generate/publication"
	graphqlcodegen "github.com/eleven-am/golem/go/internal/tooling/graphql/codegen"
	"github.com/eleven-am/golem/go/internal/tooling/migration/workflow"

	"golang.org/x/mod/modfile"
)

const usage = `usage:
  golem version [--json]
  golem doctor --provider <sqlite|postgresql> --dsn <explicit> [--sqlite-profile <local|network|network-wal>] [--schema <pattern>] [--root <name>] [--migrations <path>] [--json]
  golem inspect  [--docs | --mcp | --mcp-tool <name>] [--schema <pattern>] [--root <name>] [--manifest <path>]
  golem generate --app-out <directory> [--schema <pattern>] [--root <name>] [--manifest <path>] [--migrations <path>]
  golem check    --app-out <directory> [--schema <pattern>] [--root <name>] [--manifest <path>] [--migrations <path>]
  golem check    --docs [--schema <pattern>] [--root <name>] [--manifest <path>] [--migrations <path>]
  golem check-documents --profile <path> --requests <path> [--json]
  golem migration new --name <slug> [--schema <pattern>] [--root <name>] [--migrations <path>] [--approve <operation-id> ...]
  golem migration plan [--schema <pattern>] [--root <name>] [--migrations <path>] [--migration <id>] [--provider <sqlite|postgresql>] [--json]
  golem migration backfill attach --migration <id> --field <Model.Field> --file <path> [--migrations <path>]
  golem migration data new --name <slug> --field <Model.Field> --file <path> [--schema <pattern>] [--root <name>] [--migrations <path>] [--approve <operation-id> ...]
  golem migration apply --provider <sqlite|postgresql> --dsn <explicit> [--sqlite-profile <local|network|network-wal>] [--migrations <path>]
  golem queue storage inspect --provider <sqlite|postgresql> --dsn <explicit> [--system-namespace <name>] [--sqlite-profile <local|network|network-wal>]
  golem queue storage upgrade --provider <sqlite|postgresql> --dsn <explicit> [--system-namespace <name>] [--sqlite-profile <local|network|network-wal>]
    Queue storage upgrade requires all queue producers and workers, including older binaries, to have stopped.`

const generationOutputFormatVersion uint16 = 2
const buildDiagnosticsOutputFormatVersion uint16 = 1

type commonOptions struct {
	schemaPattern string
	root          string
	manifestPath  string
}

type generateOutput struct {
	FormatVersion    uint16                  `json:"formatVersion"`
	GenerationDigest string                  `json:"generationDigest"`
	Changed          []string                `json:"changed"`
	Stale            []string                `json:"stale"`
	Checked          bool                    `json:"checked,omitempty"`
	NestedWrites     nestedwrites.Report     `json:"nestedWrites"`
	MCPReviews       []publication.MCPReview `json:"mcpReviews,omitempty"`
}

type buildDiagnosticsOutput struct {
	FormatVersion uint16          `json:"formatVersion"`
	Diagnostics   []ir.Diagnostic `json:"diagnostics"`
}

func run(ctx context.Context, directory string, args []string, stdout, standardError io.Writer) int {
	stderr := newErrorStream(standardError, directory)
	if len(args) == 0 {
		writeError(stderr, errors.New(usage))
		return 2
	}
	switch args[0] {
	case "version":
		return runVersion(args[1:], stdout, stderr)
	case "doctor":
		return runDoctor(ctx, directory, args[1:], stdout, stderr)
	case "inspect":
		return runInspect(ctx, directory, args[1:], stdout, stderr)
	case "generate":
		return runGeneration(ctx, directory, args[1:], stdout, stderr, "generate", publication.ModePublish)
	case "check":
		return runGeneration(ctx, directory, args[1:], stdout, stderr, "check", publication.ModeCheck)
	case "check-documents":
		return runDocumentCheck(directory, args[1:], stdout, stderr)
	case "migration":
		return runMigration(ctx, directory, args[1:], stdout, stderr)
	case "queue":
		return runQueueStorage(ctx, args[1:], stdout, stderr)
	default:
		writeError(stderr, errors.New(usage))
		return 2
	}
}

func runGeneration(ctx context.Context, directory string, args []string, stdout, stderr io.Writer, command string, mode publication.Mode) int {
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(stderr)
	docsOnly := new(bool)
	acceptMCP := new(string)
	if mode == publication.ModePublish {
		acceptMCP = flags.String("accept-mcp-catalog", "", "accept the reviewed MCP catalog expansion digest")
	}
	if mode == publication.ModeCheck {
		docsOnly = flags.Bool("docs", false, "validate schema descriptions without comparing generated files")
	}
	schemaPattern := flags.String("schema", ".", "Go package pattern containing the schema root")
	root := flags.String("root", "DefineSchema", "schema root function name")
	appOut := flags.String("app-out", "", "generated application package directory")
	manifestPath := flags.String("manifest", manifest.DefaultPath, "module-relative generated manifest path")
	migrations := flags.String("migrations", workflow.DefaultRoot, "module-relative migration history root")
	if err := flags.Parse(args); err != nil || *schemaPattern == "" || (*appOut == "" && !*docsOnly) || flags.NArg() != 0 {
		writeError(stderr, errors.New(usage))
		return 2
	}
	migrationsExplicit := false
	flags.Visit(func(value *flag.Flag) {
		if value.Name == "migrations" {
			migrationsExplicit = true
		}
	})
	module, err := resolveModule(directory)
	if err != nil {
		writeError(stderr, err)
		return 1
	}
	migrationRoot, err := canonicalMigrationRoot(*migrations)
	if err != nil {
		writeError(stderr, err)
		return 1
	}
	settled, err := settlePublication(ctx, module.directory, mode)
	if err != nil {
		writeError(stderr, err)
		return 1
	}
	defer settled.Release()
	var app modelcodegen.PackageSpec
	if *appOut != "" {
		app, err = resolveApplicationPackage(directory, module, *appOut)
		if err != nil {
			writeError(stderr, err)
			return 1
		}
	}
	previous, err := readPreviousManifest(module.directory, *manifestPath)
	if err != nil {
		writeError(stderr, err)
		return 1
	}
	options := commonOptions{schemaPattern: *schemaPattern, root: *root, manifestPath: *manifestPath}
	request := pipelineRequest(directory, options, app, previous)
	head, err := optionalMigrationHead(module.directory, migrationRoot, migrationsExplicit)
	if err != nil {
		writeError(stderr, err)
		return 1
	}
	request.Compile.PreviousModel = head
	analysis, err := pipeline.Analyze(ctx, request)
	if err != nil {
		return writeBuildFailure(stdout, stderr, module.directory, err)
	}
	if err := analysis.CheckDocumentation(); err != nil {
		return writeBuildFailure(stdout, stderr, module.directory, err)
	}
	if *docsOnly {
		fmt.Fprintln(stdout, "Schema descriptions are complete.")
		return 0
	}
	reviewed, historyErr := generationHistory(ctx, module.directory, migrationRoot, analysis)
	if historyErr != nil {
		if _, err := analysis.Build(ctx, nil); err != nil {
			return writeBuildFailure(stdout, stderr, module.directory, err)
		}
		writeError(stderr, historyErr)
		return 1
	}
	result, err := analysis.Build(ctx, reviewed)
	if err != nil {
		return writeBuildFailure(stdout, stderr, module.directory, err)
	}
	baseline, err := nestedwrites.ReadBaseline(result.ModuleDir, previous)
	if err != nil {
		writeError(stderr, err)
		return 1
	}
	nested, err := nestedwrites.Build(baseline, nestedwrites.Generation{Schema: result.GraphQLSchema, Compilation: result.Compilation, LevelSources: result.NestedWriteSources})
	if err != nil {
		writeError(stderr, err)
		return 1
	}
	if err := nestedwrites.WriteSummary(stderr, nested); err != nil {
		writeError(stderr, err)
		return 1
	}
	published, err := publication.Apply(ctx, publication.Request{
		ModuleDir: result.ModuleDir, ManifestPath: *manifestPath,
		Prospective: result.Prospective, Mode: mode, AcceptMCP: *acceptMCP,
	})
	if err != nil {
		if mode == publication.ModeCheck && len(published.MCPReviews) != 0 {
			if summaryErr := encodeJSON(stderr, struct {
				MCPReviews []publication.MCPReview `json:"mcpReviews"`
			}{MCPReviews: published.MCPReviews}); summaryErr != nil {
				writeError(stderr, summaryErr)
			}
		}
		writeError(stderr, err)
		return 1
	}
	if err := encodeJSON(stdout, generateOutput{FormatVersion: generationOutputFormatVersion, GenerationDigest: result.Prospective.GenerationDigest, Changed: published.Changed, Stale: published.Stale, Checked: published.Checked, NestedWrites: nested, MCPReviews: published.MCPReviews}); err != nil {
		writeError(stderr, err)
		return 1
	}
	return 0
}

// settlePublication prepares the module for a generation command before it
// resolves output, reads history or compiles. Publishing recovers an
// interrupted publication and holds no lock, since publication takes its own.
// Checking only reads: it fails while a publication is pending, and returns
// the shared lock that the caller releases when the check has finished.
func settlePublication(ctx context.Context, moduleDir string, mode publication.Mode) (*publication.SettledLock, error) {
	if mode == publication.ModeCheck {
		return publication.RequireSettled(ctx, moduleDir)
	}
	return nil, publication.Recover(ctx, moduleDir)
}

// errNoReviewedHistory reports that the module has no reviewed migration
// history to generate from.
var errNoReviewedHistory = errors.New("generated applications require a reviewed non-empty migration history for every declared provider; create the initial migration before generating")

// generationHistory loads the reviewed migration history and verifies that it
// matches the analysed schema, returning the migrations a generation embeds.
func generationHistory(ctx context.Context, moduleDir, migrationRoot string, analysis *pipeline.Analysis) ([]pipeline.ReviewedMigration, error) {
	state, err := loadGenerationHistory(ctx, moduleDir, migrationRoot, analysis)
	if err != nil {
		return nil, err
	}
	return reviewGenerationHistory(analysis, state)
}

// loadGenerationHistory loads the reviewed migration history of the analysed
// providers. It fails with errNoReviewedHistory when the module has none.
func loadGenerationHistory(ctx context.Context, moduleDir, migrationRoot string, analysis *pipeline.Analysis) (workflow.State, error) {
	exists, err := migrationPublicationExists(moduleDir, migrationRoot)
	if err != nil {
		return workflow.State{}, err
	}
	if !exists {
		return workflow.State{}, errNoReviewedHistory
	}
	providers, err := migrationProviders(analysis.Providers())
	if err != nil {
		return workflow.State{}, err
	}
	return workflow.Load(ctx, moduleDir, migrationRoot, providers)
}

// reviewGenerationHistory verifies that the loaded history's head matches the
// analysed model and every provider schema, and returns the migrations a
// generation embeds.
func reviewGenerationHistory(analysis *pipeline.Analysis, state workflow.State) ([]pipeline.ReviewedMigration, error) {
	storageFingerprint, err := analysis.MigrationModelFingerprint()
	if err != nil {
		return nil, err
	}
	if err := verifyGenerationHistory(storageFingerprint, analysis.Providers(), state); err != nil {
		return nil, err
	}
	return reviewedPipelineMigrations(state, analysis.Providers()), nil
}

func reviewedPipelineMigrations(state workflow.State, providers []pipeline.ProviderResult) []pipeline.ReviewedMigration {
	result := make([]pipeline.ReviewedMigration, 0, len(providers))
	for _, provider := range providers {
		history := state.Histories[provider.Provider.Provider]
		result = append(result, pipeline.ReviewedMigration{Manifest: history.Manifest, Files: history.Files, ModelSnapshot: state.HeadModelSnapshot})
	}
	return result
}

func verifyGenerationHistory(storageFingerprint ir.Fingerprint, providers []pipeline.ProviderResult, state workflow.State) error {
	if state.HeadModel == nil {
		return errors.New("reviewed migration history has no ModelIR head")
	}
	headFingerprint, err := ir.MigrationModelFingerprint(*state.HeadModel)
	if err != nil || headFingerprint != storageFingerprint {
		return errors.New("compiled ModelIR differs from the reviewed migration head; create a migration before generating")
	}
	for _, provider := range providers {
		history, exists := state.Histories[provider.Provider.Provider]
		if !exists || len(history.Manifest.Entries) == 0 {
			return fmt.Errorf("reviewed migration history is missing provider %s head", provider.Provider.Provider)
		}
		head := history.Manifest.Entries[len(history.Manifest.Entries)-1]
		if migration.Digest(provider.Fingerprint) != head.AfterPhysical {
			return fmt.Errorf("provider %s physical schema differs from the reviewed migration head; create a migration before generating", provider.Provider.Provider)
		}
		reviewedSystem, fingerprintErr := physical.SystemFingerprint(head.AfterSnapshot.Provider, head.AfterSnapshot.System)
		if fingerprintErr != nil || ir.Fingerprint(reviewedSystem.String()) != provider.SystemFingerprint {
			return fmt.Errorf("provider %s system schema differs from the reviewed migration head", provider.Provider.Provider)
		}
	}
	return nil
}

func pipelineRequest(directory string, options commonOptions, app modelcodegen.PackageSpec, previous *manifest.Manifest) pipeline.Request {
	return pipeline.Request{
		Compile:    compile.Config{Dir: directory, Pattern: options.schemaPattern, Root: options.root},
		AppPackage: app, PreviousManifest: previous,
		Lowerers:           []physical.Lowerer{sqliteTooling(), postgresqlTooling()},
		GraphQLExecutables: &graphqlcodegen.ExecutableCache{},
	}
}

func writeBuildFailure(stdout, stderr io.Writer, moduleDir string, err error) int {
	var diagnostics *pipeline.DiagnosticsError
	if errors.As(err, &diagnostics) {
		if encodeErr := encodeJSON(stdout, buildDiagnosticsOutput{
			FormatVersion: buildDiagnosticsOutputFormatVersion,
			Diagnostics:   renderDiagnostics(moduleDir, diagnostics.Diagnostics),
		}); encodeErr != nil {
			writeError(stderr, encodeErr)
		}
		if diagnostics.Cause != nil {
			writeError(stderr, diagnostics.Cause)
		}
		return 1
	}
	writeError(stderr, err)
	return 1
}

func encodeJSON(writer io.Writer, value any) error {
	encoder := json.NewEncoder(writer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}

type moduleIdentity struct {
	path      string
	directory string
}

func resolveModule(start string) (moduleIdentity, error) {
	directory, err := filepath.Abs(start)
	if err != nil {
		return moduleIdentity{}, err
	}
	for {
		goMod := filepath.Join(directory, "go.mod")
		content, readErr := os.ReadFile(goMod)
		if readErr == nil {
			modulePath := modfile.ModulePath(content)
			if modulePath == "" {
				return moduleIdentity{}, fmt.Errorf("module file %s has no module path", goMod)
			}
			return moduleIdentity{path: modulePath, directory: directory}, nil
		}
		if !os.IsNotExist(readErr) {
			return moduleIdentity{}, readErr
		}
		parent := filepath.Dir(directory)
		if parent == directory {
			return moduleIdentity{}, fmt.Errorf("cannot find go.mod from %s", start)
		}
		directory = parent
	}
}

func resolveApplicationPackage(base string, module moduleIdentity, output string) (modelcodegen.PackageSpec, error) {
	directory := output
	if !filepath.IsAbs(directory) {
		directory = filepath.Join(base, directory)
	}
	directory, err := filepath.Abs(directory)
	if err != nil {
		return modelcodegen.PackageSpec{}, err
	}
	relative, err := filepath.Rel(module.directory, directory)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return modelcodegen.PackageSpec{}, fmt.Errorf("application output %q must be inside module %s", output, module.directory)
	}
	importPath := module.path
	if relative != "." {
		importPath += "/" + filepath.ToSlash(relative)
	}
	packageName, err := packageName(directory)
	if err != nil {
		return modelcodegen.PackageSpec{}, err
	}
	return modelcodegen.PackageSpec{ImportPath: importPath, PackageName: packageName, Directory: directory}, nil
}

func packageName(directory string) (string, error) {
	entries, err := os.ReadDir(directory)
	if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	names := map[string]bool{}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		filename := filepath.Join(directory, entry.Name())
		parsed, parseErr := parser.ParseFile(token.NewFileSet(), filename, nil, parser.PackageClauseOnly)
		if parseErr != nil {
			return "", fmt.Errorf("read application package name from %s: %w", filename, parseErr)
		}
		names[parsed.Name.Name] = true
	}
	if len(names) > 1 {
		values := make([]string, 0, len(names))
		for name := range names {
			values = append(values, name)
		}
		sort.Strings(values)
		return "", fmt.Errorf("application output has conflicting package names %v", values)
	}
	for name := range names {
		return name, nil
	}
	name := filepath.Base(directory)
	if !token.IsIdentifier(name) || token.Lookup(name).IsKeyword() {
		return "", fmt.Errorf("application output directory %q does not imply a valid Go package name", directory)
	}
	return name, nil
}

func readPreviousManifest(moduleDir, value string) (*manifest.Manifest, error) {
	canonical, err := canonicalManifestPath(value)
	if err != nil {
		return nil, err
	}
	content, err := os.ReadFile(filepath.Join(moduleDir, filepath.FromSlash(canonical)))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	parsed, err := manifest.ParseHistorical(content)
	if err != nil {
		return nil, err
	}
	return &parsed, nil
}

func canonicalManifestPath(value string) (string, error) {
	if value == "" || filepath.IsAbs(value) || strings.Contains(value, `\`) {
		return "", fmt.Errorf("manifest path %q must be canonical and module-relative", value)
	}
	canonical := path.Clean(value)
	if canonical == "." || canonical == ".." || strings.HasPrefix(canonical, "../") || canonical != value {
		return "", fmt.Errorf("manifest path %q must be canonical and module-relative", value)
	}
	return canonical, nil
}
