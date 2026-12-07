package integration

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/eleven-am/golem/go/internal/integration/testoverlay"
)

func TestWhiteBoxOverlayPreservesSourceIdentity(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	core := filepath.Join(root, "go", "core")
	tests := filepath.Join(root, "go", "internal", "integration", "testdata", "overlays", "go", "core")
	for _, path := range []string{core, tests} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	source := `package core

import (
 _ "embed"
 "os"
 "path/filepath"
 "runtime"
 "testing"
)

//go:embed fixture.txt
var fixture string

func TestRelocated(t *testing.T) {
 if privateValue != 9 { t.Fatal(privateValue) }
 _,source,_,ok:=runtime.Caller(0)
 if !ok || filepath.Dir(source)!=os.Getenv("EXPECTED_SOURCE") { t.Fatalf("source identity %q",source) }
 actual,err:=os.ReadFile(filepath.Join(filepath.Dir(source),"fixture.txt"))
 if err!=nil || string(actual)!=fixture || fixture!="physical package fixture" { t.Fatalf("fixture=%q error=%v",actual,err) }
}
`
	replacement := filepath.Join(root, "writer.go")
	for path, body := range map[string]string{
		filepath.Join(core, "go.mod"):            "module overlay.test/core\n\ngo 1.26.0\n",
		filepath.Join(core, "core.go"):           "package core\n\nconst privateValue = 7\n",
		filepath.Join(core, "fixture.txt"):       "physical package fixture",
		filepath.Join(tests, "whitebox_test.go"): source,
		replacement:                              "package core\n\nconst privateValue = 9\n",
	} {
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	extra := filepath.Join(root, "writer-overlay.json")
	payload, err := json.Marshal(testoverlay.Overlay{Replace: map[string]string{filepath.Join(core, "core.go"): replacement}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(extra, payload, 0600); err != nil {
		t.Fatal(err)
	}
	composed, err := testoverlay.Compose(root, extra)
	if err != nil {
		t.Fatal(err)
	}
	overlay := filepath.Join(root, "overlay.json")
	if err := testoverlay.Write(overlay, composed); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	command := exec.CommandContext(ctx, "go", "test", "-count=1", "-v", ".")
	command.Dir = core
	command.WaitDelay = 5 * time.Second
	command.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS="+strings.TrimSpace(os.Getenv("GOFLAGS")+" -overlay="+overlay), "EXPECTED_SOURCE="+core)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("white-box source overlay failed: %v\n%s", err, output)
	}
	if !strings.Contains(string(output), "--- PASS: TestRelocated") {
		t.Fatalf("relocated test did not execute:\n%s", output)
	}
}
