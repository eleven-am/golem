package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/tooling/codegen/manifest"
)

func TestVersionHumanAndJSONGolden(t *testing.T) {
	previousVersion, previousCommit := buildVersion, buildCommit
	buildVersion = "v1.2.3"
	buildCommit = "0123456789abcdef0123456789abcdef01234567"
	t.Cleanup(func() {
		buildVersion, buildCommit = previousVersion, previousCommit
	})

	const commit = "0123456789abcdef0123456789abcdef01234567"
	humanGolden := "golem v1.2.3 (commit " + commit + ")\n"
	jsonGolden := fmt.Sprintf(`{
  "formatVersion": 1,
  "module": %q,
  "version": "v1.2.3",
  "commit": %q,
  "generatorABI": %q,
  "runtimeABI": %q
}
`, diagnosticsModule, commit, manifest.GeneratorVersion, manifest.TemplateABIVersion)

	for _, format := range []struct {
		name string
		args []string
		want string
	}{
		{name: "human", args: []string{"version"}, want: humanGolden},
		{name: "json", args: []string{"version", "--json"}, want: jsonGolden},
	} {
		t.Run(format.name, func(t *testing.T) {
			for iteration := 0; iteration < 2; iteration++ {
				var stdout, stderr bytes.Buffer
				if code := run(context.Background(), t.TempDir(), format.args, &stdout, &stderr); code != 0 {
					t.Fatalf("iteration %d code=%d stderr=%s", iteration, code, stderr.String())
				}
				if stderr.Len() != 0 || stdout.String() != format.want {
					t.Fatalf("iteration %d stdout=%q stderr=%q; want stdout=%q", iteration, stdout.String(), stderr.String(), format.want)
				}
			}
		})
	}
}

func TestVersionNormalizesUntrustedBuildMetadata(t *testing.T) {
	previousVersion, previousCommit := buildVersion, buildCommit
	buildVersion = "secret-release-value"
	buildCommit = "secret-commit-value"
	t.Cleanup(func() {
		buildVersion, buildCommit = previousVersion, previousCommit
	})

	var stdout, stderr bytes.Buffer
	if code := run(context.Background(), t.TempDir(), []string{"version", "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("version code=%d stderr=%s", code, stderr.String())
	}
	if strings.Contains(stdout.String(), "secret") {
		t.Fatalf("version disclosed untrusted build metadata: %s", stdout.String())
	}
	var output versionOutput
	if err := json.Unmarshal(stdout.Bytes(), &output); err != nil {
		t.Fatal(err)
	}
	if output.Version != "devel" || output.Commit != unknownCommit {
		t.Fatalf("normalized version = %#v", output)
	}
}

func TestVersionModuleReleaseAllowsUnknownRevision(t *testing.T) {
	previousVersion, previousCommit := buildVersion, buildCommit
	buildVersion = "v1.2.3"
	buildCommit = unknownCommit
	t.Cleanup(func() {
		buildVersion, buildCommit = previousVersion, previousCommit
	})

	if output := currentVersion(); output.Version != "v1.2.3" || output.Commit != unknownCommit {
		t.Fatalf("module release provenance = %#v", output)
	}
}

func TestVersionUsesModuleBuildInfoWithoutVCSRevision(t *testing.T) {
	previousVersion, previousCommit, previousRead := buildVersion, buildCommit, readBuildInfo
	buildVersion, buildCommit = "", ""
	readBuildInfo = func() (*debug.BuildInfo, bool) {
		return &debug.BuildInfo{Main: debug.Module{Path: diagnosticsModule, Version: "v2.3.4"}}, true
	}
	t.Cleanup(func() {
		buildVersion, buildCommit, readBuildInfo = previousVersion, previousCommit, previousRead
	})
	if output := currentVersion(); output.Version != "v2.3.4" || output.Commit != unknownCommit {
		t.Fatalf("module-cache provenance = %#v", output)
	}
}

func TestVersionSubprocessLinkerProvenance(t *testing.T) {
	root := commandModuleRoot
	binary := filepath.Join(t.TempDir(), "golem")
	commit := "0123456789abcdef0123456789abcdef01234567"
	linker := "-X main.buildVersion=v1.2.3 -X main.buildCommit=" + commit
	command := exec.Command("go", "build", "-o", binary, "-ldflags", linker, "./cmd/golem")
	command.Dir = root
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("build version subprocess: %v\n%s", err, output)
	}
	encoded, err := exec.Command(binary, "version", "--json").CombinedOutput()
	if err != nil {
		t.Fatalf("run version subprocess: %v\n%s", err, encoded)
	}
	var output versionOutput
	if err := json.Unmarshal(encoded, &output); err != nil {
		t.Fatal(err)
	}
	if output.Version != "v1.2.3" || output.Commit != commit || output.Module != diagnosticsModule || output.GeneratorABI == "" || output.RuntimeABI == "" {
		t.Fatalf("subprocess version = %#v", output)
	}
}
