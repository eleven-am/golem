package gotoolchain

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const pathGoIs127 = `#!/bin/sh
if [ "$GOPROXY" != off ]; then
	echo "the lookup may download a toolchain" >&2
	exit 3
fi
case "$GOTOOLCHAIN" in
go1.27.5)
	printf '%s\n%s\n' go1.27.5 /toolchains/path
	;;
go1.26.12)
	printf '%s\n%s\n' go1.26.12 /toolchains/go1.26.12
	;;
*)
	echo "go: download $GOTOOLCHAIN for linux/amd64: toolchain not available" >&2
	exit 1
	;;
esac
`

func usePathGo(t *testing.T, script string) {
	t.Helper()
	directory := t.TempDir()
	if script != "" {
		if err := os.WriteFile(filepath.Join(directory, "go"), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", directory)
}

func TestLocateUsesThePathGoWhenItIsTheLinkedRelease(t *testing.T) {
	usePathGo(t, pathGoIs127)
	goroot, err := locate("go1.27.5")
	if err != nil || goroot != "/toolchains/path" {
		t.Fatalf("locate = %q, %v; want the PATH go's GOROOT", goroot, err)
	}
}

func TestLocateSwitchesToAnInstalledLinkedReleaseWithoutDownloading(t *testing.T) {
	usePathGo(t, pathGoIs127)
	goroot, err := locate("go1.26.12")
	if err != nil || goroot != "/toolchains/go1.26.12" {
		t.Fatalf("locate = %q, %v; want the installed go1.26.12 GOROOT", goroot, err)
	}
}

func TestLocateNamesTheReleaseAndTheRemediesWhenTheLinkedReleaseIsNotInstalled(t *testing.T) {
	usePathGo(t, pathGoIs127)
	goroot, err := locate("go1.26.3")
	if err == nil {
		t.Fatalf("locate = %q; want an error for a release that is not installed", goroot)
	}
	for _, want := range []string{"built with go1.26.3", "cannot find installed", "GOTOOLCHAIN=go1.26.3 go version", "rebuild golem with the go in PATH", "toolchain not available"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
}

func TestLocateRejectsReleasesOutsideTheSupportedSeries(t *testing.T) {
	usePathGo(t, pathGoIs127)
	for _, release := range []string{"go1.25.9", "go1.28.0"} {
		goroot, err := locate(release)
		if err == nil || !strings.Contains(err.Error(), "built with "+release) || !strings.Contains(err.Error(), "go1.26 and go1.27") {
			t.Errorf("locate(%q) = %q, %v; want an unsupported-release error", release, goroot, err)
		}
	}
}

func TestLocateRejectsVersionsThatAreNotGoReleases(t *testing.T) {
	usePathGo(t, pathGoIs127)
	for _, built := range []string{"go1.26.3 X:exp", "devel go1.27-0123abcd", "go1.26.3-bigcorp"} {
		goroot, err := locate(built)
		if err == nil || !strings.Contains(err.Error(), "not a Go release") || !strings.Contains(err.Error(), built) {
			t.Errorf("locate(%q) = %q, %v; want an error naming a version that is not a Go release", built, goroot, err)
		}
	}
}

func TestLocateFailsWhenPathHasNoGoCommand(t *testing.T) {
	usePathGo(t, "")
	goroot, err := locate("go1.26.12")
	if err == nil || !strings.Contains(err.Error(), "executable file not found") {
		t.Fatalf("locate = %q, %v; want an error naming the missing go command", goroot, err)
	}
}

func TestLocateFindsTheReleaseThatRunsThisTest(t *testing.T) {
	goroot, err := locate(runtime.Version())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(goroot, "bin")); err != nil {
		t.Fatalf("located GOROOT %q has no bin directory: %v", goroot, err)
	}
}

const pinChildMode = "GOLEM_GOTOOLCHAIN_PIN_CHILD"

func TestCommandRunsThePinnedReleaseAfterPathChanges(t *testing.T) {
	if os.Getenv(pinChildMode) == t.Name() {
		if _, err := PinnedEnvironment(nil); err != nil {
			t.Fatal(err)
		}
		usePathGo(t, "#!/bin/sh\necho go1.0.0\n")
		command, err := Command(context.Background(), []string{"GOTOOLCHAIN=go1.0.0"}, "env", "GOVERSION")
		if err != nil {
			t.Fatal(err)
		}
		output, err := Output(command)
		if err != nil {
			t.Fatal(err)
		}
		os.Stdout.WriteString("pinned go command: " + strings.TrimSpace(string(output)) + "\n")
		return
	}
	output := runPinChild(t, os.Getenv("PATH"))
	if want := "pinned go command: " + runtime.Version() + "\n"; !strings.Contains(output, want) {
		t.Fatalf("child process output:\n%s\nwant a line %q", output, want)
	}
}

func TestPinPutsTheLinkedReleaseFirstInPathForLibraries(t *testing.T) {
	if os.Getenv(pinChildMode) == t.Name() {
		if _, err := PinnedEnvironment(nil); err != nil {
			t.Fatal(err)
		}
		inPath, err := exec.LookPath("go")
		if err != nil {
			t.Fatal(err)
		}
		os.Stdout.WriteString("go in PATH: " + inPath + "\n")
		return
	}
	linked, err := locate(runtime.Version())
	if err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	script := "#!/bin/sh\ncase \"$GOTOOLCHAIN\" in\n" + runtime.Version() + ") printf '%s\\n%s\\n' " + runtime.Version() + " '" + linked + "' ;;\n*) exit 1 ;;\nesac\n"
	if err := os.WriteFile(filepath.Join(other, "go"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	output := runPinChild(t, other+string(os.PathListSeparator)+os.Getenv("PATH"))
	if want := "go in PATH: " + filepath.Join(linked, "bin", "go") + "\n"; !strings.Contains(output, want) {
		t.Fatalf("child process output:\n%s\nwant a line %q", output, want)
	}
}

func runPinChild(t *testing.T, path string) string {
	t.Helper()
	child := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$", "-test.count=1", "-test.v")
	child.Env = append(os.Environ(), pinChildMode+"="+t.Name(), "PATH="+path)
	output, err := child.CombinedOutput()
	if err != nil {
		t.Fatalf("pin in a child process: %v\n%s", err, output)
	}
	return string(output)
}

func TestLocateRejectsAGoCommandThatAnswersForAnotherRelease(t *testing.T) {
	usePathGo(t, "#!/bin/sh\nprintf '%s\\n%s\\n' go1.20.14 /toolchains/old\n")
	goroot, err := locate("go1.26.12")
	if err == nil {
		t.Fatalf("locate = %q; want an error for a go command that ignores the requested release", goroot)
	}
	for _, want := range []string{"built with go1.26.12", "go1.20.14", "GOTOOLCHAIN=go1.26.12 go version"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
}
