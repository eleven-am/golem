// Package gotoolchain owns the Go release that runs golem's go commands.
//
// Golem reads application source with the go/types and golang.org/x/tools
// packages linked into its binary, and asks the go command for the package
// graph and export data those packages consume. The two only agree when they
// are the same Go release, so every go command golem starts runs
// runtime.Version(), whichever go comes first in PATH.
package gotoolchain

import (
	"fmt"
	"go/version"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strings"
)

var supportedSeries = []string{"go1.26", "go1.27"}

var releaseVersion = regexp.MustCompile(`^go[0-9]+\.[0-9]+(\.[0-9]+|rc[0-9]+)$`)

// LanguageVersion returns the language version of the Go release linked into
// this binary, such as "1.26", in the form a go.mod go line takes.
func LanguageVersion() string {
	return strings.TrimPrefix(version.Lang(runtime.Version()), "go")
}

// locate returns the GOROOT of an installed copy of release, the Go release
// linked into this binary, as the go command in PATH selects it with
// GOTOOLCHAIN=release: that go command itself when it is the release, and
// otherwise a copy it already has in PATH or in the module cache. A go command
// that answers for another release, because it predates toolchain selection
// or wraps a fixed release, is an error naming both releases. It never
// downloads a toolchain: the lookup runs with GOPROXY=off, so a release that
// is not installed, or a PATH without a go command, is an error naming the
// release and the remedies. A version string that is not a Go release, such as
// a development build or one carrying GOEXPERIMENT settings, and a release
// outside the supported series are errors.
func locate(release string) (string, error) {
	if !releaseVersion.MatchString(release) {
		return "", fmt.Errorf("golem is built with %q, which is not a Go release: rebuild golem with a Go %s release", release, strings.Join(supportedSeries, " or "))
	}
	if !slices.Contains(supportedSeries, version.Lang(release)) {
		return "", fmt.Errorf("golem is built with %s, and generation supports only %s: rebuild golem with a supported Go release", release, strings.Join(supportedSeries, " and "))
	}
	command := exec.Command("go", "env", "GOVERSION", "GOROOT")
	command.Env = append(os.Environ(), "GOTOOLCHAIN="+release, "GOPROXY=off")
	output, err := Output(command)
	if err != nil {
		return "", fmt.Errorf("golem is built with %[1]s, which the go command in PATH cannot find installed: install it with `GOTOOLCHAIN=%[1]s go version`, or rebuild golem with the go in PATH: %[2]w", release, err)
	}
	selected, goroot, _ := strings.Cut(strings.TrimSpace(string(output)), "\n")
	if selected = strings.TrimSpace(selected); selected != release {
		return "", fmt.Errorf("golem is built with %[1]s, but the go command in PATH answers for %[2]s when asked for %[1]s, so it does not select toolchains: put a go command of Go 1.21 or newer first in PATH and install %[1]s with `GOTOOLCHAIN=%[1]s go version`, or rebuild golem with %[2]s", release, selected)
	}
	return strings.TrimSpace(goroot), nil
}
