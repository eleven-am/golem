package pipeline

import (
	"strings"
	"testing"
)

func TestGeneratedMCPPDFExportUsesAppOwnedEffectAndDownload(t *testing.T) {
	runGeneratedDTOConsumer(t, "objecttypes", func(string) string {
		return strings.ReplaceAll(mcpPDFSchema, "§", "`")
	}, mcpPDFConsumer)
}

const mcpPDFSchema = `package app

import (
	"context"
	"encoding/base64"
	"errors"

	"github.com/eleven-am/golem/go/golem"
)

type Actor struct{ Principal string }

// Export holds an approved file request and its eventual content.
type Export struct {
	_ struct{} §golem:"model;id=mcppdf.Export;table=exports"§
	ID string §db:"id" golem:"pk"§
	Owner string §db:"owner" golem:"immutable"§
	Content string §db:"content"§
	Binding string §db:"binding"§
	Recorded bool §db:"recorded"§
}

func DefineSchema(schema *golem.Schema) {
	golem.SchemaName(schema, "mcp_pdf_acceptance")
	golem.Actor[Actor](schema)
	golem.Model[Export](schema)
	golem.Providers(schema, golem.SQLite)
}

func (Export) DefinePolicy(rules *golem.Rules[Export], actor Actor) {
	ownsExport := Exports.Owner.Eq(actor.Principal)
	rules.CanRead(ownsExport)
	rules.CanUpdate(ownsExport)
}

func (Export) GolemModel() golem.ModelSpec[Export] {
	return golem.DefineModel(golem.GraphQL[Export](golem.GraphQLHidden()))
}

// PDFArgs identifies the app-approved export request.
type PDFArgs struct {
	// ID is the application-issued export identifier.
	ID string §golem:"graphql=id"§
}

// ExportPDF renders a synthetic PDF and returns its application download path.
func ExportPDF(ctx context.Context, caller *Caller[string], args PDFArgs) (string, error) {
	const syntheticPDF = "%PDF-1.7\nsynthetic export fixture\n%%EOF\n"
	if _, err := caller.Exports.Update(ctx, Exports.ByID.Value(args.ID),
		Exports.Update(Exports.Content.Set(syntheticPDF))); err != nil {
		return "", err
	}
	return "/exports/" + args.ID, nil
}

// DownloadPDF resolves an app file reference under the principal's read policy.
func DownloadPDF(ctx context.Context, caller *Caller[string], id string) (string, error) {
	row, err := caller.Exports.FindUnique(ctx, Exports.ByID.Value(id))
	if err != nil {
		return "", err
	}
	content, _ := golem.Value(row, Exports.Content).Get()
	recorded, _ := golem.Value(row, Exports.Recorded).Get()
	if !recorded || content == "" {
		return "", errors.New("export is not ready")
	}
	return content, nil
}

// PDFView describes the embedded PDF and its downloadable metadata.
type PDFView struct {
	// Filename names the document.
	Filename string
	// MIMEType identifies the media type.
	MIMEType string §golem:"graphql=mime_type"§
	// SizeBytes counts the unencoded document bytes.
	SizeBytes int32 §golem:"graphql=size_bytes"§
	// Resource contains the embedded document.
	Resource PDFResource
}

// PDFResource carries one private PDF.
type PDFResource struct {
	// URI identifies the document.
	URI string §golem:"graphql=uri"§
	// MIMEType identifies the media type.
	MIMEType string §golem:"graphql=mimeType"§
	// Blob encodes the PDF bytes in base64.
	Blob string
}

// ReadPDF returns the caller's completed PDF as an embedded resource.
func ReadPDF(ctx context.Context, caller *Caller[string], args PDFArgs) (PDFView, error) {
	content, err := DownloadPDF(ctx, caller, args.ID)
	if err != nil { return PDFView{}, err }
	const mimeType = "application/pdf"
	return PDFView{
		Filename: "report.pdf", MIMEType: mimeType, SizeBytes: int32(len(content)),
		Resource: PDFResource{URI: "nabu://documents/" + args.ID, MIMEType: mimeType, Blob: base64.StdEncoding.EncodeToString([]byte(content))},
	}, nil
}

type NoArgs struct{}

// Health reports the application status.
func Health(context.Context, *Caller[string], NoArgs) (string, error) { return "ok", nil }

func DefineOperations(operations *golem.Operations) {
	golem.Query(operations, "health", Health, golem.ExposeGraphQL())
	golem.Output[PDFView](operations, "PDFView")
	golem.Output[PDFResource](operations, "PDFResource")
	golem.Query(operations, "readPdf", ReadPDF, golem.MCP(golem.MCPFlatResponse(), golem.MCPEmbeddedResource("application/pdf")), golem.MCPMetadata(golem.MCPToolMetadata{Title: "Download PDF", ReadOnlyHint: true, DestructiveHint: false, IdempotentHint: true, OpenWorldHint: false}))
	golem.Mutation(operations, "exportPdf", ExportPDF, golem.MCP(), golem.MCPMetadata(golem.MCPToolMetadata{Title: "Export PDF", ReadOnlyHint: false, DestructiveHint: false, IdempotentHint: false, OpenWorldHint: false}))
}
`

const mcpPDFConsumer = `package acceptance_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	app "example.test/home"
	"github.com/eleven-am/golem/go/events"
	"github.com/eleven-am/golem/go/golem"
	gql "github.com/eleven-am/golem/go/graphql"
	"github.com/eleven-am/golem/go/provider/sqlite"
)

func TestAppOwnedPDFExport(t *testing.T) {
	ctx := t.Context()
	db, err := sqlite.Open(ctx, sqlite.Config{DataSourceName: os.Getenv("GOLEM_OBJECT_DB")})
	if err != nil { t.Fatal(err) }
	defer db.Close()
	transport, err := events.NewMemoryTransport(events.MemoryLimits{})
	if err != nil { t.Fatal(err) }
	application, err := app.Open(ctx, app.Config[string]{
		Database: db, EventTransport: transport,
		ReportEventOperator: func(context.Context, events.OperatorAuditRecord) {},
		ResolvePrincipal: func(_ context.Context, principal string) (app.Actor, error) {
			return app.Actor{Principal: principal}, nil
		},
	})
	if err != nil { t.Fatal(err) }
	if _, err := db.UnsafeSQLX().ExecContext(ctx,
		"INSERT INTO exports (id, owner, content, binding, recorded) VALUES ('report', 'alice', '', '', FALSE)"); err != nil {
		t.Fatal(err)
	}

	const receipt = "export/report"
	records := 0
	lookup := func(ctx context.Context, tx *app.CallerTx[string]) (golem.Row[app.Export], error) {
		return app.SystemEscape(tx).Exports.FindUnique(ctx, app.Exports.ByID.Value("report"))
	}
	report := func(_ context.Context, err error) { t.Errorf("internal: %v", err) }
	backend, err := application.MCP(gql.Config[string]{ReportInternalError: report},
		gql.MCPWriteHooks[string, *app.CallerTx[string]]{
			Claim: func(ctx context.Context, principal string, tx *app.CallerTx[string], attempt gql.MCPWriteAttempt) (gql.MCPWriteClaim, error) {
				denied := gql.MCPWriteClaim{State: gql.MCPWriteDenied}
				row, err := lookup(ctx, tx)
				if err != nil { return denied, err }
				owner, _ := golem.Value(row, app.Exports.Owner).Get()
				binding, _ := golem.Value(row, app.Exports.Binding).Get()
				recorded, _ := golem.Value(row, app.Exports.Recorded).Get()
				if principal != owner || attempt.Tool != "export_pdf" || attempt.IdempotencyKey != "request-report" ||
					string(attempt.Arguments) != "{\"id\":\"report\"}" || attempt.OperationDigest == "" || attempt.CatalogDigest == "" {
					return denied, nil
				}
				digest := attempt.CatalogDigest + "/" + attempt.OperationDigest
				if recorded {
					if binding != digest { return denied, nil }
					return gql.MCPWriteClaim{State: gql.MCPWriteCommitted, Receipt: receipt}, nil
				}
				_, err = app.SystemEscape(tx).Exports.Update(ctx, app.Exports.ByID.Value("report"),
					app.Exports.Update(app.Exports.Binding.Set(digest)))
				return gql.MCPWriteClaim{Execute: true, Receipt: receipt}, err
			},
			Record: func(ctx context.Context, _ string, tx *app.CallerTx[string], _ gql.MCPWriteAttempt, gotReceipt string) error {
				row, err := lookup(ctx, tx)
				if err != nil { return err }
				content, _ := golem.Value(row, app.Exports.Content).Get()
				binding, _ := golem.Value(row, app.Exports.Binding).Get()
				if gotReceipt != receipt || binding == "" || !strings.HasPrefix(content, "%PDF-") {
					return errors.New("export did not create an app-owned PDF before recording the receipt")
				}
				records++
				_, err = app.SystemEscape(tx).Exports.Update(ctx, app.Exports.ByID.Value("report"),
					app.Exports.Update(app.Exports.Recorded.Set(true)))
				return err
			},
		})
	if err != nil { t.Fatal(err) }
	public, err := application.GraphQL(app.GraphQLConfig[string]{
		Introspection: true,
		PrincipalFromContext: func(context.Context) (string, bool) { return "alice", true },
		ReportInternalError: report,
	})
	if err != nil { t.Fatal(err) }
	defer public.Shutdown(context.Background())
	if strings.Contains(public.SDL(), "exportPdf(") || strings.Contains(public.SDL(), "readPdf") || strings.Contains(public.SDL(), "PDFResource") || !strings.Contains(public.SDL(), "health:") {
		t.Fatalf("unexpected public SDL: %s", public.SDL())
	}

	publicQuery := func(query string) string {
		t.Helper()
		payload, err := json.Marshal(map[string]string{"query":query})
		if err != nil { t.Fatal(err) }
		request := httptest.NewRequestWithContext(ctx, http.MethodPost, "/", strings.NewReader(string(payload)))
		request.Header.Set("Content-Type", "application/json")
		reply := httptest.NewRecorder()
		public.Handler().ServeHTTP(reply, request)
		return reply.Body.String()
	}
	if body := publicQuery("{ readPdf(id: \"report\") { resource { blob } } }"); !strings.Contains(body, "GRAPHQL_VALIDATION_FAILED") || strings.Contains(body, "\"blob\":") {
		t.Fatalf("public document was not refused: %s", body)
	}
	if body := publicQuery("{ __type(name: \"PDFResource\") { name } }"); !strings.Contains(body, "\"__type\":null") || strings.Contains(body, "\"errors\"") {
		t.Fatalf("private type reached public introspection: %s", body)
	}

	download := func(principal, path string) *httptest.ResponseRecorder {
		t.Helper()
		caller, err := application.ForPrincipal(ctx, principal)
		if err != nil { t.Fatal(err) }
		handler := http.NewServeMux()
		handler.HandleFunc("GET /exports/{id}", func(w http.ResponseWriter, r *http.Request) {
			content, err := app.DownloadPDF(r.Context(), caller, r.PathValue("id"))
			if err != nil { http.NotFound(w, r); return }
			w.Header().Set("Content-Type", "application/pdf")
			_, _ = io.WriteString(w, content)
		})
		reply := httptest.NewRecorder()
		handler.ServeHTTP(reply, httptest.NewRequestWithContext(ctx, http.MethodGet, path, nil))
		return reply
	}

	args := map[string]any{"id": "report"}
	execute := func(principal, key string, args map[string]any) gql.MCPWriteResult {
		return backend.ExecuteMCPWrite(ctx, principal, "export_pdf", key, args)
	}
	for _, attempt := range []gql.MCPWriteResult{
		execute("alice", "unapproved", args),
		execute("bob", "request-report", args),
		execute("alice", "request-report", map[string]any{"id": "altered"}),
	} {
		if attempt.State != gql.MCPWriteDenied || attempt.Receipt != "" || attempt.Response.Data != nil {
			t.Fatalf("unapproved export: %+v", attempt)
		}
	}
	var catalog struct { Tools []struct {
		Name string
		EmbeddedResourceMimeType string
		OutputSchema struct { Properties map[string]json.RawMessage }
	}}
	if err := json.Unmarshal(backend.MCPCatalog(), &catalog); err != nil { t.Fatal(err) }
	var pdfTool bool
	for _, tool := range catalog.Tools {
		if tool.Name == "read_pdf" {
			properties := tool.OutputSchema.Properties
			pdfTool = tool.EmbeddedResourceMimeType == "application/pdf" && len(properties) == 3 &&
				properties["filename"] != nil && properties["mime_type"] != nil && properties["size_bytes"] != nil
		}
	}
	if !pdfTool { t.Fatalf("unexpected embedded PDF catalog: %s", backend.MCPCatalog()) }
	attempt, failures := backend.PrepareMCPWrite(ctx, "export_pdf", "request-report", args)
	if len(failures) != 0 || attempt.Tool != "export_pdf" || string(attempt.Arguments) != "{\"id\":\"report\"}" || attempt.CatalogDigest == "" || attempt.OperationDigest == "" {
		t.Fatalf("preparation attempt=%+v failures=%+v", attempt, failures)
	}
	const path = "/exports/report"
	if reply := download("alice", path); reply.Code != http.StatusNotFound || records != 0 {
		t.Fatalf("export available before an approved tool call: HTTP %d, receipts=%d", reply.Code, records)
	}
	first := execute("alice", "request-report", args)
	if first.State != gql.MCPWriteCommitted || first.Receipt != receipt || len(first.Response.Errors) != 0 ||
		!reflect.DeepEqual(first.Response.Data, map[string]any{"exportPdf": path}) {
		t.Fatalf("approved export must return only the app file reference: %+v", first)
	}
	replay := execute("alice", "request-report", args)
	if replay.State != gql.MCPWriteCommitted || replay.Receipt != receipt || replay.Response.Data != nil || records != 1 {
		t.Fatalf("export was executed again on replay: %+v, receipts=%d", replay, records)
	}
	const pdf = "%PDF-1.7\nsynthetic export fixture\n%%EOF\n"
	embedded := backend.ExecuteMCPTool(ctx, "alice", "read_pdf", args)
	want := map[string]any{
		"filename": "report.pdf", "mime_type": "application/pdf", "size_bytes": float64(len(pdf)),
		"resource": map[string]any{"uri":"nabu://documents/report", "mimeType":"application/pdf", "blob":base64.StdEncoding.EncodeToString([]byte(pdf))},
	}
	gotJSON, _ := json.Marshal(embedded.Data)
	wantJSON, _ := json.Marshal(want)
	if len(embedded.Errors) != 0 || string(gotJSON) != string(wantJSON) {
		t.Fatalf("embedded PDF response = %+v, want %+v", embedded, want)
	}
	denied := backend.ExecuteMCPTool(ctx, "bob", "read_pdf", args)
	if len(denied.Errors) != 1 || denied.Errors[0].Extensions["code"] != "NOT_FOUND" ||
		!reflect.DeepEqual(denied.Data, map[string]any{"readPdf":nil}) {
		t.Fatalf("private read did not return the policy failure and a null result: %+v", denied)
	}
	if reply := download("bob", path); reply.Code != http.StatusNotFound {
		t.Fatalf("non-owner downloaded export: HTTP %d, body=%q", reply.Code, reply.Body.String())
	}
	if reply := download("alice", path); reply.Code != http.StatusOK || reply.Header().Get("Content-Type") != "application/pdf" ||
		reply.Body.String() != "%PDF-1.7\nsynthetic export fixture\n%%EOF\n" {
		t.Fatalf("owner download: HTTP %d, headers=%v, body=%q", reply.Code, reply.Header(), reply.Body.String())
	}
}
`
