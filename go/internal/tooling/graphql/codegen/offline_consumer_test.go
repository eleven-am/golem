package codegen

import (
	"archive/zip"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/tooling/gotoolchain"
)

func TestEmitGeneratesOfflineForAConsumerThatSelectsANewerDependency(t *testing.T) {
	const dependency, newer = "github.com/vektah/gqlparser/v2", "v2.5.9999"
	hostDownloads := filepath.Join(goEnvironmentValue(t, "GOMODCACHE"), "cache", "download")
	proxy := t.TempDir()
	republishModule(t, hostDownloads, proxy, dependency, selectedVersion(t, dependency), newer)

	consumer := t.TempDir()
	writeTreeFile(t, consumer, "go.mod", "module example.test/consumer\n\ngo 1.26.0\n\nrequire (\n\tgithub.com/eleven-am/golem/go v0.0.0\n\t"+dependency+" "+newer+"\n)\n\nreplace github.com/eleven-am/golem/go => "+filepath.ToSlash(frameworkModule(t))+"\n")
	writeTreeFile(t, consumer, "consumer.go", "package consumer\n\nimport (\n\t_ \""+gqlgenGraphQLPackage+"\"\n\t_ \""+DefaultGraphQLImportPath+"\"\n)\n")
	moduleCache := t.TempDir()
	download, err := gotoolchain.Command(context.Background(), []string{
		"GOWORK=off", "GOFLAGS=-modcacherw", "GOSUMDB=off", "GOMODCACHE=" + moduleCache,
		"GOPROXY=file://" + filepath.ToSlash(proxy) + ",file://" + filepath.ToSlash(hostDownloads),
	}, "list", "-mod=mod", "-deps", "./...")
	if err != nil {
		t.Fatal(err)
	}
	download.Dir = consumer
	if output, err := download.CombinedOutput(); err != nil {
		t.Fatalf("fill the consumer's module cache: %v\n%s", err, output)
	}

	t.Setenv("GOMODCACHE", moduleCache)
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOSUMDB", "sum.golang.org")
	t.Setenv("GONOSUMDB", "")
	t.Setenv("GONOSUMCHECK", "")
	t.Setenv("GOPRIVATE", "")
	t.Setenv("GOFLAGS", "")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:9")
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:9")
	request := customScalarListRequest(consumer)
	request.Env = []string{"GOWORK=off"}
	result, err := Emit(request)
	if err != nil {
		t.Fatalf("offline generation for a consumer whose own build is complete: %v", err)
	}
	if len(result.Files) == 0 {
		t.Fatal("offline generation produced no executable files")
	}
}

func goEnvironmentValue(t *testing.T, name string) string {
	t.Helper()
	command, err := gotoolchain.Command(context.Background(), nil, "env", name)
	if err != nil {
		t.Fatal(err)
	}
	output, err := command.Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(output))
}

func selectedVersion(t *testing.T, modulePath string) string {
	t.Helper()
	command, err := gotoolchain.Command(context.Background(), nil, "list", "-m", "-f", "{{.Version}}", modulePath)
	if err != nil {
		t.Fatal(err)
	}
	output, err := command.Output()
	if err != nil {
		t.Fatalf("resolve the %s version this module selects: %v", modulePath, err)
	}
	return strings.TrimSpace(string(output))
}

func republishModule(t *testing.T, downloads, proxy, modulePath, version, as string) {
	t.Helper()
	published := filepath.Join(downloads, filepath.FromSlash(modulePath), "@v", version)
	moduleFile, err := os.ReadFile(published + ".mod")
	if err != nil {
		t.Fatal(err)
	}
	archive, err := zip.OpenReader(published + ".zip")
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	republished := filepath.Join(proxy, filepath.FromSlash(modulePath), "@v", as)
	writeTreeFile(t, proxy, modulePath+"/@v/"+as+".mod", string(moduleFile))
	writeTreeFile(t, proxy, modulePath+"/@v/"+as+".info", `{"Version":"`+as+`","Time":"2026-01-01T00:00:00Z"}`)
	target, err := os.Create(republished + ".zip")
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	writer := zip.NewWriter(target)
	for _, entry := range archive.File {
		name, found := strings.CutPrefix(entry.Name, modulePath+"@"+version+"/")
		if !found {
			t.Fatalf("module archive entry %s is outside %s@%s", entry.Name, modulePath, version)
		}
		content, err := entry.Open()
		if err != nil {
			t.Fatal(err)
		}
		copied, err := writer.Create(modulePath + "@" + as + "/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(copied, content); err != nil {
			t.Fatal(err)
		}
		if err := content.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
}
