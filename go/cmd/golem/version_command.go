package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"regexp"
	"runtime/debug"

	"github.com/eleven-am/golem/go/internal/tooling/codegen/manifest"
)

const (
	diagnosticsFormatVersion uint16 = 1
	diagnosticsModule               = "github.com/eleven-am/golem/go/cmd/golem"
	unknownCommit                   = "0000000000000000000000000000000000000000"
)

// buildVersion and buildCommit are release-linker inputs. Their normalized
// values are deliberately closed below so malformed build metadata cannot
// become a diagnostic disclosure channel.
var (
	buildVersion  string
	buildCommit   string
	readBuildInfo = debug.ReadBuildInfo
)

var (
	releasePattern = regexp.MustCompile(`^v(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)(?:-[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$`)
	commitPattern  = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

type versionOutput struct {
	FormatVersion uint16 `json:"formatVersion"`
	Module        string `json:"module"`
	Version       string `json:"version"`
	Commit        string `json:"commit"`
	GeneratorABI  string `json:"generatorABI"`
	RuntimeABI    string `json:"runtimeABI"`
}

func currentVersion() versionOutput {
	version, commit := normalizedBuildProvenance()
	return versionOutput{
		FormatVersion: diagnosticsFormatVersion,
		Module:        diagnosticsModule,
		Version:       version,
		Commit:        commit,
		GeneratorABI:  manifest.GeneratorVersion,
		RuntimeABI:    manifest.TemplateABIVersion,
	}
}

// normalizedBuildProvenance returns the release and commit this binary
// reports. A release archive may bind both values using -X; one override is
// never combined with unrelated ambient build information.
func normalizedBuildProvenance() (string, string) {
	if buildVersion != "" || buildCommit != "" {
		if releasePattern.MatchString(buildVersion) {
			return buildVersion, normalizedDevelopmentCommit(buildCommit)
		}
		return "devel", normalizedDevelopmentCommit(buildCommit)
	}
	information, ok := readBuildInfo()
	if !ok || information == nil || information.Main.Path != diagnosticsModule {
		return "devel", unknownCommit
	}
	version := information.Main.Version
	commit := ""
	for _, setting := range information.Settings {
		if setting.Key == "vcs.revision" {
			commit = setting.Value
		}
	}
	if releasePattern.MatchString(version) {
		return version, normalizedDevelopmentCommit(commit)
	}
	return "devel", normalizedDevelopmentCommit(commit)
}

func normalizedDevelopmentCommit(value string) string {
	if commitPattern.MatchString(value) {
		return value
	}
	return unknownCommit
}

func runVersion(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("version", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	jsonOutput := flags.Bool("json", false, "emit versioned JSON")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		writeError(stderr, errors.New(usage))
		return 2
	}
	value := currentVersion()
	var err error
	if *jsonOutput {
		err = encodeJSON(stdout, value)
	} else {
		_, err = fmt.Fprintf(stdout, "golem %s (commit %s)\n", value.Version, value.Commit)
	}
	if err != nil {
		writeError(stderr, errors.New("diagnostic output failed"))
		return 1
	}
	return 0
}
