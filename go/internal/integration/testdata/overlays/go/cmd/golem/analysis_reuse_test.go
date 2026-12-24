package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/tooling/gotoolchain"
)

var (
	commandSchemaLoad         = regexp.MustCompile(` :: list -e -json \S+$`)
	commandGQLGenWorkspace    = regexp.MustCompile(`/golemgqlgentmp[0-9]+ :: `)
	commandProspectiveModfile = regexp.MustCompile(`\.golem-prospective-[^ ]*\.mod`)
)

type commandStageCounts struct {
	schemaLoads         int
	gqlgenRuns          int
	prospectiveCompiles int
}

func TestGenerateCheckAndDoctorAnalyseOnceAndEmitOnlyTheReviewedGraph(t *testing.T) {
	module := writeSocialModule(t, false)
	createInitialReviewedMigration(t, module)
	log := recordCommandGoInvocations(t)

	single := runCountedGolem(t, module, log, []string{"migration", "plan"}, 0)
	if single.schemaLoads == 0 || single.gqlgenRuns != 1 {
		t.Fatalf("single-Build migration plan ran stages %+v", single)
	}
	for _, test := range []struct {
		name        string
		args        []string
		prospective int
		output      string
	}{
		{name: "generate", args: []string{"generate", "--schema", ".", "--app-out", "./app"}, prospective: 1, output: `"changed": [`},
		{name: "check", args: []string{"check", "--schema", ".", "--app-out", "./app"}, prospective: 1, output: `"checked": true`},
		{name: "doctor", args: []string{"doctor", "--provider", "sqlite", "--dsn", "file:" + filepath.Join(t.TempDir(), "doctor.db"), "--schema", "."}, prospective: 0, output: "generation: current"},
	} {
		var stdout, stderr bytes.Buffer
		code := runGolem(t, module, test.args, &stdout, &stderr)
		if test.name != "doctor" && code != 0 || !strings.Contains(stdout.String(), test.output) {
			t.Fatalf("%s code=%d stdout=%s stderr=%s", test.name, code, stdout.String(), stderr.String())
		}
		counts := commandInvocations(t, log)
		registry, err := os.ReadFile(filepath.Join(module, "app", "zz_golem_registry.gen.go"))
		if err != nil || strings.Count(string(registry), "GeneratedMigrationManifestDocument(") != 2 {
			t.Fatalf("%s left a registry without both reviewed migration histories: %v", test.name, err)
		}
		if counts.schemaLoads != single.schemaLoads || counts.gqlgenRuns != 1 || counts.prospectiveCompiles != test.prospective {
			t.Fatalf("%s ran stages %+v, want one analysis (%d schema loads), one gqlgen run, and %d prospective compiles", test.name, counts, single.schemaLoads, test.prospective)
		}
	}
}

func TestGenerateAndCheckReportBuildFailuresBeforeMissingHistory(t *testing.T) {
	module := writeSocialModule(t, false)
	if err := os.MkdirAll(filepath.Join(module, "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(module, "app", "broken.go"), []byte("package app\n\nvar Broken = UndefinedSymbol\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{"generate", "check"} {
		var stdout, stderr bytes.Buffer
		code := runGolem(t, module, []string{command, "--schema", ".", "--app-out", "./app"}, &stdout, &stderr)
		if code != 1 || !strings.Contains(stderr.String(), "prospective generated graph does not compile") || strings.Contains(stderr.String(), "migration history") {
			t.Fatalf("%s code=%d stdout=%s stderr=%s", command, code, stdout.String(), stderr.String())
		}
	}
}

// recordCommandGoInvocations makes every go command the golem processes of
// this test start append its directory and arguments to the returned log. The
// recorder is the go command of a GOROOT that mirrors the linked release's own
// and is first in PATH, so golem resolves it as the linked release and runs it
// for its own go commands and its libraries' package loads alike.
func recordCommandGoInvocations(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the go invocation recorder is a POSIX shell script")
	}
	linked := linkedGoRoot(t)
	directory := t.TempDir()
	log := filepath.Join(directory, "invocations.log")
	recordingRoot := filepath.Join(directory, "goroot")
	mirrorGoRoot(t, linked, recordingRoot)
	script := "#!/bin/sh\necho \"$(pwd) :: $*\" >> " + strconv.Quote(log) + "\nGOROOT=" + strconv.Quote(recordingRoot) + " exec " + strconv.Quote(filepath.Join(linked, "bin", "go")) + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(recordingRoot, "bin", "go"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Join(recordingRoot, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

func linkedGoRoot(t *testing.T) string {
	t.Helper()
	command, err := gotoolchain.Command(context.Background(), nil, "env", "GOROOT")
	if err != nil {
		t.Fatal(err)
	}
	output, err := command.Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(output))
}

func mirrorGoRoot(t *testing.T, goroot, mirror string) {
	t.Helper()
	entries, err := os.ReadDir(goroot)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(mirror, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() != "bin" {
			if err := os.Symlink(filepath.Join(goroot, entry.Name()), filepath.Join(mirror, entry.Name())); err != nil {
				t.Fatal(err)
			}
		}
	}
	tools, err := os.ReadDir(filepath.Join(goroot, "bin"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools {
		if tool.Name() != "go" {
			if err := os.Symlink(filepath.Join(goroot, "bin", tool.Name()), filepath.Join(mirror, "bin", tool.Name())); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func runCountedGolem(t *testing.T, module, log string, args []string, want int) commandStageCounts {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if code := runGolem(t, module, args, &stdout, &stderr); code != want {
		t.Fatalf("%s code=%d stdout=%s stderr=%s", strings.Join(args, " "), code, stdout.String(), stderr.String())
	}
	return commandInvocations(t, log)
}

func commandInvocations(t *testing.T, log string) commandStageCounts {
	t.Helper()
	content, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(log, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	workspaces := map[string]bool{}
	modfiles := map[string]bool{}
	counts := commandStageCounts{}
	for _, line := range strings.Split(string(content), "\n") {
		if location := commandGQLGenWorkspace.FindStringIndex(line); location != nil {
			workspaces[line[:location[1]]] = true
		}
		if commandSchemaLoad.MatchString(line) {
			counts.schemaLoads++
		}
		if modfile := commandProspectiveModfile.FindString(line); modfile != "" {
			modfiles[modfile] = true
		}
	}
	counts.gqlgenRuns, counts.prospectiveCompiles = len(workspaces), len(modfiles)
	return counts
}
