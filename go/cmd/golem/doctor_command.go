package main

import (
	"context"
	"errors"
	"flag"
	"io"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/tooling/generate/pipeline"
	"github.com/eleven-am/golem/go/internal/tooling/generate/publication"
	"github.com/eleven-am/golem/go/internal/tooling/migration/workflow"
)

type doctorOptions struct {
	schemaPattern string
	root          string
	migrations    string
	provider      ir.Provider
	dsn           string
	profile       sqliteProfile
	json          bool
}

// runDoctor diagnoses the application in directory against one provider
// database without writing to either: its schema compile, reviewed migration
// history, generated publication, database ledger and database schema. It
// writes the report and exits 0 when every area is current, 1 when one is not,
// and 2 for invalid arguments.
func runDoctor(ctx context.Context, directory string, args []string, stdout, stderr io.Writer) int {
	options, err := parseDoctorOptions(args)
	if err != nil {
		writeError(stderr, err)
		return 2
	}
	output := newDoctorOutput(string(options.provider))
	diagnoseApplication(ctx, &output, directory, options)
	return emitDoctorOutput(stdout, stderr, output, options.json)
}

func parseDoctorOptions(args []string) (doctorOptions, error) {
	flags := flag.NewFlagSet("doctor", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	schemaPattern := flags.String("schema", ".", "Go package pattern containing the schema root")
	root := flags.String("root", "DefineSchema", "schema root function name")
	migrations := flags.String("migrations", workflow.DefaultRoot, "module-relative migration history root")
	providerName := flags.String("provider", "", "database provider")
	dsn := flags.String("dsn", "", "explicit provider data source name")
	sqliteProfileName := flags.String("sqlite-profile", string(sqliteProfileLocal), sqliteProfileHelp)
	jsonOutput := flags.Bool("json", false, "emit versioned JSON")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 || *schemaPattern == "" || *root == "" || *dsn == "" || (*providerName != string(ir.SQLite) && *providerName != string(ir.PostgreSQL)) {
		return doctorOptions{}, errors.New(usage)
	}
	provider := ir.Provider(*providerName)
	profile, err := parseSQLiteProfile(provider, *sqliteProfileName)
	if err != nil {
		return doctorOptions{}, err
	}
	return doctorOptions{schemaPattern: *schemaPattern, root: *root, migrations: *migrations, provider: provider, dsn: *dsn, profile: profile, json: *jsonOutput}, nil
}

// diagnoseApplication runs the doctor stages in order, each reporting into
// output, and stops at the first stage that leaves nothing for the next.
func diagnoseApplication(ctx context.Context, output *doctorOutput, directory string, options doctorOptions) {
	module, err := resolveModule(directory)
	if err != nil {
		output.add("GOLEM_DOCTOR_MODULE_INVALID", "error")
		return
	}
	output.moduleDir = module.directory
	settled, err := publication.RequireSettled(ctx, module.directory)
	if err != nil {
		output.addUnsettledPublication(err)
		return
	}
	defer settled.Release()
	migrationRoot, err := canonicalMigrationRoot(options.migrations)
	if err != nil {
		output.invalidHistory()
		return
	}
	head, err := workflow.ReadModelHead(module.directory, migrationRoot)
	if err != nil {
		output.invalidHistory()
	}
	generation := readDoctorGeneration(module)
	analysis, analysed := analyzeDoctorSchema(ctx, output, directory, options, generation, head)
	if !analysed {
		return
	}
	expected, declared := doctorProviderResult(analysis.Providers(), options.provider)
	if !declared {
		output.add("GOLEM_DOCTOR_PROVIDER_UNDECLARED", "error")
		return
	}
	history := diagnoseHistory(ctx, output, module.directory, migrationRoot, analysis, options.provider)
	built, mismatch, buildable := buildDoctorGeneration(ctx, output, analysis, history)
	if !buildable {
		return
	}
	diagnoseGeneration(output, module, built, mismatch, generation)
	diagnoseDatabase(ctx, output, options, expected, history.selected)
}

// addUnsettledPublication reports why doctor cannot read the published
// generation: GOLEM_DOCTOR_PUBLICATION_INTERRUPTED for a pending interrupted
// publication, and GOLEM_DOCTOR_MODULE_INVALID for any other reason, such as
// a publication in progress.
func (output *doctorOutput) addUnsettledPublication(err error) {
	code := "GOLEM_DOCTOR_MODULE_INVALID"
	if errors.Is(err, publication.ErrInterrupted) {
		code = "GOLEM_DOCTOR_PUBLICATION_INTERRUPTED"
	}
	output.addDetail(doctorDiagnostic{Code: code, Severity: "error", Message: err.Error()})
}

func doctorProviderResult(providers []pipeline.ProviderResult, provider ir.Provider) (pipeline.ProviderResult, bool) {
	for _, candidate := range providers {
		if candidate.Provider.Provider == provider {
			return candidate, true
		}
	}
	return pipeline.ProviderResult{}, false
}
