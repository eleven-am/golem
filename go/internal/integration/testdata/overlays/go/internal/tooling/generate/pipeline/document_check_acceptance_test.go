package pipeline

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestFreshGeneratedDocumentChecks(t *testing.T) {
	clientRoot := os.Getenv("GOLEM_GENERATED_CLIENT_ROOT")
	if clientRoot == "" {
		t.Skip("requires explicit installed GOLEM_GENERATED_CLIENT_ROOT")
	}
	if !filepath.IsAbs(clientRoot) {
		t.Fatal("client root must be absolute")
	}
	cli := filepath.Join(t.TempDir(), "golem")
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	command := exec.CommandContext(ctx, "go", "build", "-p=1", "-o", cli, "./cmd/golem")
	command.Dir = moduleRoot(t)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("build checking CLI: %v\n%s", err, output)
	}
	t.Setenv("GOLEM_DOCUMENT_CHECK_CLI", cli)
	runGeneratedDTOConsumer(t, "documentchecks", nil, documentCheckConsumerTest)
}

const documentCheckConsumerTest = `package acceptance_test

import (
 "context"
 "encoding/json"
 "os"
 "os/exec"
 "path/filepath"
 "testing"
 "time"

 app "example.test/home"
 gql "github.com/eleven-am/golem/go/graphql"
)

func TestDocumentChecks(t *testing.T) {
 checker, err := gql.NewGeneratedDocumentChecker(gql.GeneratedDocumentCheckConfig{Bundle: app.GolemGeneratedSchemaBundle(), Limits: gql.Limits{MaxComplexity: 1000}})
 if err != nil { t.Fatal(err) }
 profile, err := json.Marshal(checker.Profile())
 if err != nil { t.Fatal(err) }
 directory, err := os.Getwd()
 if err != nil { t.Fatal(err) }
 profilePath := filepath.Join(directory, "profile.json")
 if err := os.WriteFile(profilePath, profile, 0600); err != nil { t.Fatal(err) }
 program := filepath.Join(directory, "prepare.mjs")
 if err := os.WriteFile(program, []byte(documentClientProgram), 0600); err != nil { t.Fatal(err) }
 nodeContext, cancelNode := context.WithTimeout(t.Context(), 45*time.Second)
 defer cancelNode()
 node := exec.CommandContext(nodeContext, "node", program, os.Getenv("GOLEM_GENERATED_CLIENT_ROOT"), directory)
 node.WaitDelay = 5*time.Second
 node.Env = append(os.Environ(), "NODE_OPTIONS=--max-old-space-size=384", "UV_THREADPOOL_SIZE=1")
 if output, err := node.CombinedOutput(); err != nil { t.Fatalf("prepare actual SDK cases: %v\n%s", err, output) }
 requestsPath := filepath.Join(directory, "requests.json")
 encoded, err := os.ReadFile(requestsPath)
 if err != nil { t.Fatal(err) }
 batch, err := gql.ParseDocumentCheckBatch(encoded)
 if err != nil { t.Fatal(err) }
 expected, err := checker.CheckBatch(batch)
 if err != nil { t.Fatal(err) }
 cliContext, cancelCLI := context.WithTimeout(t.Context(), 15*time.Second)
 defer cancelCLI()
 command := exec.CommandContext(cliContext, os.Getenv("GOLEM_DOCUMENT_CHECK_CLI"), "check-documents", "--profile", profilePath, "--requests", requestsPath, "--json")
 command.WaitDelay = 5*time.Second
 output, err := command.Output()
 if failure, ok := err.(*exec.ExitError); !ok || failure.ExitCode() != 1 { t.Fatalf("CLI must refuse the expensive cases: %v\n%s", err, output) }
 var report gql.DocumentCheckReport
 if err := json.Unmarshal(output, &report); err != nil { t.Fatal(err) }
 canonical, err := json.Marshal(expected)
 if err != nil { t.Fatal(err) }
 actual, err := json.Marshal(report)
 if err != nil { t.Fatal(err) }
 if string(canonical) != string(actual) { t.Fatalf("CLI/profile lost parity\n%s\n%s", canonical, actual) }
 found := map[string]bool{}
 for _, result := range report.Cases {
   found[result.Name] = true
   if result.Cost == nil { t.Fatalf("unknown generated request cost: %+v", result) }
   if result.Name == "Expensive/read" {
     if result.OK() || *result.Cost != 8101 || result.Errors[0].Extensions["code"] != "QUERY_LIMIT_EXCEEDED" { t.Fatalf("live computed bound lost: %+v", result) }
   } else if result.Name == "ExpensiveStatic/read" {
     if result.OK() || *result.Cost != 2041 || result.Errors[0].Extensions["code"] != "QUERY_LIMIT_EXCEEDED" { t.Fatalf("static computed bound lost: %+v", result) }
   } else if !result.OK() { t.Fatalf("normal generated request refused: %+v", result) }
   if result.Name == "Live/read" && *result.Cost != 9 { t.Fatalf("live injected fields omitted: %+v", result) }
   if result.Name == "Static/read" && *result.Cost != 3 { t.Fatalf("static request enriched: %+v", result) }
 }
 for _, name := range []string{"Live/read", "Live/stream/0", "Static/read", "Infinite/page/0", "StaticInfinite/page/0", "Feed/read", "Feed/page/0", "Expensive/read", "ExpensiveStatic/read"} {
   if !found[name] { t.Fatalf("missing prepared case %s", name) }
 }
}

const documentClientProgram = ` + "`" + `
import { createRequire } from 'node:module';
import { writeFile } from 'node:fs/promises';
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';
const [clientRoot, directory] = process.argv.slice(2);
const require = createRequire(join(clientRoot, 'package.json'));
const { createServer } = await import(pathToFileURL(require.resolve('vite')));
const { graphql } = await import(pathToFileURL(require.resolve('gql.tada')));
const server = await createServer({ root: clientRoot, configFile: false, server: { middlewareMode: true, hmr: false, watch: null, fs: { allow: [clientRoot, directory] } }, appType: 'custom' });
try {
 const { prepareDocumentChecks } = await server.ssrLoadModule(join(clientRoot, 'core/src/index.ts'));
 const { golemClientManifest: manifest } = await server.ssrLoadModule(join(directory, 'zz_golem_client.gen.ts'));
 const document = graphql('query Entries($take: Int!) { entries(take: $take) { title } }');
 const cursor = { [manifest.models.Entry.cursorSelector]: '00000000-0000-0000-0000-000000000001' };
 const expensive = graphql('{ entries(take: 20) { title related { title } } }');
 const batch = prepareDocumentChecks(manifest, [
  { name: 'Live', document, variables: { take: 2 } },
  { name: 'Static', mode: 'static', document, variables: { take: 2 } },
  { name: 'Infinite', mode: 'infinite', document, variables: { take: 2 }, pageParams: [cursor] },
  { name: 'StaticInfinite', mode: 'staticInfinite', document, variables: { take: 2 }, pageParams: [cursor] },
  { name: 'Feed', mode: 'staticContinuation', document: graphql('{ feed(take: 25) { items { title } } }'), pageParams: ['representative-token'] },
  { name: 'Expensive', document: expensive },
  { name: 'ExpensiveStatic', mode: 'static', document: expensive },
 ]);
 await writeFile(join(directory, 'requests.json'), JSON.stringify(batch));
} finally { await server.close(); }
` + "`" + `
`
