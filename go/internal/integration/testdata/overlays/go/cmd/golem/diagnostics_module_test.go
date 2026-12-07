package main

import (
	"runtime/debug"
	"testing"
)

func TestVersionReportsStandaloneCLIModuleProvenance(t *testing.T) {
	previousRead, previousVersion, previousCommit := readBuildInfo, buildVersion, buildCommit
	t.Cleanup(func() { readBuildInfo, buildVersion, buildCommit = previousRead, previousVersion, previousCommit })
	buildVersion, buildCommit = "", ""
	const commit = "1234567890123456789012345678901234567890"
	readBuildInfo = func() (*debug.BuildInfo, bool) {
		return &debug.BuildInfo{Main: debug.Module{Path: "github.com/eleven-am/golem/go/cmd/golem", Version: "v0.10.0"}, Settings: []debug.BuildSetting{{Key: "vcs.revision", Value: commit}}}, true
	}
	actual := currentVersion()
	if actual.Module != "github.com/eleven-am/golem/go/cmd/golem" || actual.Version != "v0.10.0" || actual.Commit != commit {
		t.Fatalf("standalone CLI provenance=%+v", actual)
	}
}
