package runtime

import (
	"fmt"
	"testing"
	"unsafe"

	"github.com/eleven-am/golem/go/internal/integration/testproviders"
	providerfault "github.com/eleven-am/golem/go/internal/provider/fault"

	mutationupsert "github.com/eleven-am/golem/go/internal/mutation/upsert"
	"github.com/jackc/pgx/v5/pgconn"
	ncrucsqlite "github.com/ncruces/go-sqlite3"
	moderncsqlite "modernc.org/sqlite"
)

type moderncSQLiteErrorLayout struct {
	msg  string
	code int
}

func moderncSQLiteError(t *testing.T, code int) *moderncsqlite.Error {
	t.Helper()
	message := fmt.Sprintf("modernc result code %d", code)
	layout := &moderncSQLiteErrorLayout{msg: message, code: code}
	err := (*moderncsqlite.Error)(unsafe.Pointer(layout))
	if err.Code() != code || err.Error() != message {
		t.Fatalf("modernc.org/sqlite error layout changed: code=%d message=%q", err.Code(), err.Error())
	}
	return err
}

func ncrucesSQLiteError(t *testing.T, code int32) error {
	t.Helper()
	err := ncrucsqlite.ExtendedErrorCode(code)
	if int32(err) != code || err.Code() != ncrucsqlite.ErrorCode(uint8(code)) {
		t.Fatalf("ncruces/go-sqlite3 error code changed: code=%d extended=%d", err.Code(), err)
	}
	return err
}

func ncrucesUniqueViolation(t *testing.T) error {
	t.Helper()
	database, err := ncrucsqlite.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := database.Exec(`CREATE TABLE unique_fault (id INTEGER PRIMARY KEY, name TEXT UNIQUE); INSERT INTO unique_fault (name) VALUES ('a')`); err != nil {
		t.Fatal(err)
	}
	err = database.Exec(`INSERT INTO unique_fault (name) VALUES ('a')`)
	if _, ok := err.(*ncrucsqlite.Error); !ok {
		t.Fatalf("ncruces/go-sqlite3 unique violation is %T, want *sqlite3.Error", err)
	}
	return err
}

type providerFaultCase struct {
	classifier providerfault.Classifier
	name       string
	err        error
	conflict   bool
	unique     bool
}

func providerFaultCases(t *testing.T) []providerFaultCase {
	t.Helper()
	pg, sqlite := testproviders.PostgreSQL(), testproviders.SQLite()
	return []providerFaultCase{
		{classifier: pg, name: "postgresql unique violation", err: &pgconn.PgError{Code: "23505"}, conflict: true, unique: true},
		{classifier: pg, name: "postgresql serialization failure", err: &pgconn.PgError{Code: "40001"}, conflict: true},
		{classifier: pg, name: "postgresql deadlock detected", err: &pgconn.PgError{Code: "40P01"}, conflict: true},
		{classifier: pg, name: "postgresql triggered data change violation", err: &pgconn.PgError{Code: "27000"}, conflict: true},
		{classifier: pg, name: "postgresql undefined table", err: &pgconn.PgError{Code: "42P01"}},
		{classifier: pg, name: "postgresql not null violation", err: &pgconn.PgError{Code: "23502"}},
		{classifier: sqlite, name: "ncruces driver unique violation", err: ncrucesUniqueViolation(t), conflict: true, unique: true},
		{classifier: sqlite, name: "ncruces constraint primarykey", err: ncrucesSQLiteError(t, 1555), conflict: true, unique: true},
		{classifier: sqlite, name: "ncruces constraint unique", err: ncrucesSQLiteError(t, 2067), conflict: true, unique: true},
		{classifier: sqlite, name: "ncruces busy", err: ncrucesSQLiteError(t, 5), conflict: true},
		{classifier: sqlite, name: "ncruces locked", err: ncrucesSQLiteError(t, 6), conflict: true},
		{classifier: sqlite, name: "ncruces busy recovery", err: ncrucesSQLiteError(t, 5|(1<<8)), conflict: true},
		{classifier: sqlite, name: "ncruces locked sharedcache", err: ncrucesSQLiteError(t, 6|(1<<8)), conflict: true},
		{classifier: sqlite, name: "ncruces constraint notnull", err: ncrucesSQLiteError(t, 1299)},
		{classifier: sqlite, name: "ncruces readonly", err: ncrucesSQLiteError(t, 8)},
		{classifier: sqlite, name: "modernc constraint primarykey", err: moderncSQLiteError(t, 1555)},
		{classifier: sqlite, name: "modernc constraint unique", err: moderncSQLiteError(t, 2067)},
		{classifier: sqlite, name: "modernc busy", err: moderncSQLiteError(t, 5)},
		{classifier: sqlite, name: "modernc locked", err: moderncSQLiteError(t, 6)},
		{classifier: sqlite, name: "modernc busy recovery", err: moderncSQLiteError(t, 5|(1<<8))},
		{classifier: sqlite, name: "modernc busy snapshot", err: moderncSQLiteError(t, 5|(2<<8))},
		{classifier: sqlite, name: "modernc locked sharedcache", err: moderncSQLiteError(t, 6|(1<<8))},
		{classifier: sqlite, name: "modernc constraint notnull", err: moderncSQLiteError(t, 1299)},
		{classifier: sqlite, name: "modernc generic constraint", err: moderncSQLiteError(t, 19)},
		{classifier: sqlite, name: "modernc readonly", err: moderncSQLiteError(t, 8)},
	}
}

func TestProviderConflictClassificationAgreesAcrossMutationEntryPoints(t *testing.T) {
	for _, testCase := range providerFaultCases(t) {
		t.Run(testCase.name, func(t *testing.T) {
			scalar := scalarMutationProviderFailureKind(testCase.err, testCase.classifier) == scalarMutationConflict
			nested := mutationupsert.RetryableInterference(testCase.err, testCase.classifier)
			if scalar != nested {
				t.Fatalf("entry points disagree: scalar conflict=%t upsert interference=%t", scalar, nested)
			}
			if scalar != testCase.conflict {
				t.Fatalf("conflict=%t want=%t", scalar, testCase.conflict)
			}
			if collision := mutationupsert.UniqueCollision(testCase.err, testCase.classifier); collision != testCase.unique {
				t.Fatalf("unique collision=%t want=%t", collision, testCase.unique)
			}
		})
	}
}

type untrustedProviderFailure struct{ cause error }

func (failure *untrustedProviderFailure) Error() string        { return failure.cause.Error() }
func (failure *untrustedProviderFailure) Unwrap() error        { return failure.cause }
func (failure *untrustedProviderFailure) UntrustedRetryCause() {}

func TestUntrustedCausesAreGatedOnlyByTheUpsertRetryEntryPoint(t *testing.T) {
	untrusted := &untrustedProviderFailure{cause: &pgconn.PgError{Code: "23505"}}
	if mutationupsert.ClassifyProviderFault(untrusted, testproviders.PostgreSQL()) != providerfault.UniqueCollision {
		t.Fatalf("owner classified an untrusted-wrapped unique violation as %d", mutationupsert.ClassifyProviderFault(untrusted, testproviders.PostgreSQL()))
	}
	if mutationupsert.RetryableInterference(untrusted, testproviders.PostgreSQL()) || mutationupsert.UniqueCollision(untrusted, testproviders.PostgreSQL()) {
		t.Fatal("upsert retry accepted an untrusted cause")
	}
	if scalarMutationProviderFailureKind(untrusted, testproviders.PostgreSQL()) != scalarMutationConflict {
		t.Fatal("scalar classification stopped honouring a trusted provider cause wrapped by a hook failure")
	}
}
