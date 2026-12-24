package codegen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/mod/modfile"
)

func TestEmitGeneratesForAConsumerBuiltWithSerialFlagsAndALocalReplacement(t *testing.T) {
	framework := frameworkModule(t)
	frameworkSums, err := os.ReadFile(filepath.Join(framework, "go.sum"))
	if err != nil {
		t.Fatal(err)
	}
	consumer := t.TempDir()
	writeTreeFile(t, consumer, "go.mod", "module example.test/consumer\n\ngo 1.26.0\n\nrequire (\n\texample.test/imap v0.0.0\n\tgithub.com/eleven-am/golem/go v0.0.0\n)\n\nreplace (\n\texample.test/imap => ./third_party/imap\n\tgithub.com/eleven-am/golem/go => "+filepath.ToSlash(framework)+"\n)\n")
	writeTreeFile(t, consumer, "go.sum", string(frameworkSums))
	writeTreeFile(t, consumer, "consumer.go", "package consumer\n\nimport (\n\t_ \""+gqlgenGraphQLPackage+"\"\n\t_ \"example.test/imap\"\n\t_ \""+DefaultGraphQLImportPath+"\"\n)\n")
	writeTreeFile(t, consumer, "third_party/imap/go.mod", "module example.test/imap\n\ngo 1.26.0\n")
	writeTreeFile(t, consumer, "third_party/imap/imap.go", "package imap\n")
	t.Setenv("GOFLAGS", "-p=1 -mod=mod")
	t.Setenv("GOWORK", "off")
	t.Setenv("GOMAXPROCS", "1")

	request := customScalarListRequest(consumer)
	request.GraphQLImportPath = DefaultGraphQLImportPath
	module, err := resolvePrivateGQLGenModule(request, consumer)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := modfile.Parse("go.mod", module.source, nil)
	if err != nil {
		t.Fatalf("private module does not parse: %v\n%s", err, module.source)
	}
	replacements := map[string]string{}
	for _, replacement := range parsed.Replace {
		replacements[replacement.Old.Path] = replacement.New.Path
	}
	if replacements["github.com/eleven-am/golem/go"] != filepath.ToSlash(framework) {
		t.Errorf("private module does not carry the consumer's local framework replacement:\n%s", module.source)
	}
	if _, found := replacements["example.test/imap"]; found {
		t.Errorf("private module carries a replacement for a module no bind package imports:\n%s", module.source)
	}
	result, err := Emit(request)
	if err != nil {
		t.Fatalf("generation for a consumer built with serial flags and a local replacement: %v", err)
	}
	for _, file := range result.Files {
		if strings.Contains(string(file.Source), "interface{}") {
			t.Errorf("%s spells an empty interface as interface{}", file.Filename)
		}
	}
	unchanged, err := os.ReadFile(filepath.Join(consumer, "go.sum"))
	if err != nil || string(unchanged) != string(frameworkSums) {
		t.Errorf("generation rewrote the consumer's go.sum: %v", err)
	}
}
