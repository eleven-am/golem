package runtime

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/eleven-am/golem/go/embedding"
	"github.com/eleven-am/golem/go/golem"
	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/observeexec"
	"github.com/eleven-am/golem/go/internal/physical"
	policyir "github.com/eleven-am/golem/go/internal/policy/ir"
	policysql "github.com/eleven-am/golem/go/internal/policy/sql"
	readsql "github.com/eleven-am/golem/go/internal/read/sql"
	semantickey "github.com/eleven-am/golem/go/internal/semantic/key"
	semanticstorage "github.com/eleven-am/golem/go/internal/semantic/storage"
	sqlitevec "github.com/eleven-am/golem/go/internal/semantic/vector"
	"github.com/eleven-am/golem/go/observe"
	"github.com/jmoiron/sqlx"
)

// Manager owns refresh and nearest-neighbour storage operations. Refreshes of
// one index serialize, while unrelated indexes may advance concurrently.
type Manager struct {
	database           *sqlx.DB
	provider           ir.Provider
	schema             physical.PhysicalSchema
	indexes            []Index
	observer           observe.Observer
	mu                 sync.Mutex
	refreshLocks       map[string]*sync.Mutex
	livenessSpent      map[string]map[string]bool
	livenessCursor     map[string]string
	acquireWriter      func(context.Context) (func(), error)
	reviewedGeneration string
}

const MaximumResults = 1000

// semanticStaleProbe bounds how many marked records one drain pass claims, and
// semanticKeyChunk bounds how many record keys one statement binds.
const (
	semanticStaleProbe    = 256
	semanticReconcilePage = 256
	semanticKeyChunk      = 128
	semanticMarkChunk     = 128
	semanticMarkBinds     = 900
	semanticOutageBatches = 2

	semanticAmbiguousStrikeBound    = 5
	semanticLivenessProbes          = 3
	semanticLivenessSpent           = 12
	semanticIsolationCalls          = 8
	semanticUnclassifiedRefusalCode = "EMBEDDING_REFUSED_UNCLASSIFIED"
)

// IdentityScan decodes one ranked row's owner identity columns. The caller owns
// the typed scan slots so identity values mirrored into shadow storage decode
// exactly like the same columns read from the owner table.
type IdentityScan interface {
	Destinations() []any
	RawValues() []any
}

// Candidates is the authorized candidate subquery joined into one rank
// statement through the owner's real identity columns. Columns names the
// subquery projection in physical key order; ranking refuses any projection
// that does not match the shadow table's identity contract.
type Candidates struct {
	SQL                    string
	Args                   []any
	Columns                []string
	Model                  policyir.ModelID
	MaxStatementParameters int
	MaxStatementBytes      int
	MaxStatementAliases    int
	NewScan                func() IdentityScan
}

type Rank struct {
	Key      string
	Distance float64
	Identity []any
}

func NewManager(database *sqlx.DB, provider ir.Provider, schema physical.PhysicalSchema, inventory Inventory, observers ...observe.Observer) (*Manager, error) {
	return newManager(database, provider, schema, inventory, "", nil, observers...)
}

// NewReviewedManager creates a manager with the immutable generation
// admitted by reviewed runtime startup.
func NewReviewedManager(database *sqlx.DB, schema physical.PhysicalSchema, inventory Inventory, head string, acquireWriter func(context.Context) (func(), error), observers ...observe.Observer) (*Manager, error) {
	if head == "" {
		return nil, fmt.Errorf("P9_SEMANTIC_GENERATION: reviewed chain head is required")
	}
	return newManager(database, schema.Provider.Provider, schema, inventory, head, acquireWriter, observers...)
}

func newManager(database *sqlx.DB, provider ir.Provider, schema physical.PhysicalSchema, inventory Inventory, head string, acquireWriter func(context.Context) (func(), error), observers ...observe.Observer) (*Manager, error) {
	if database == nil || provider != ir.SQLite && provider != ir.PostgreSQL {
		return nil, fmt.Errorf("P9_SEMANTIC_RUNTIME: database and provider are required")
	}
	if len(observers) > 1 {
		return nil, fmt.Errorf("P9_SEMANTIC_RUNTIME: at most one observer is allowed")
	}
	var observer observe.Observer
	if len(observers) == 1 {
		observer = observers[0]
	}
	if provider == ir.SQLite {
		for _, index := range inventory.Indexes() {
			if err := sqlitevec.RequireExactVectors(string(index.Descriptor.ModelID)+"."+index.Descriptor.Name, index.Descriptor.StateVersion); err != nil {
				return nil, err
			}
		}
	}
	indexes := inventory.Indexes()
	if head != "" {
		for position := range indexes {
			index := &indexes[position]
			digest := sha256.Sum256([]byte("golem-semantic-job-generation:v1\x00" + index.projection + "\x00" + head))
			index.projection = hex.EncodeToString(digest[:])
		}
	}
	return &Manager{database: database, provider: provider, schema: schema, indexes: indexes, observer: observer, refreshLocks: make(map[string]*sync.Mutex), reviewedGeneration: head, acquireWriter: acquireWriter}, nil
}

// DrainJobType and ReconcileJobType name the durable job types Golem registers
// for its own index maintenance. They are exported so the write path enqueues
// by symbol rather than by a string literal that could drift from the handler
// it is meant to wake. Applications never register or enqueue them.
const (
	DrainJobType     = "semantic.drain"
	ReconcileJobType = "semantic.reconcile"
)

// IndexRef names one declared semantic index. It is the runtime's handle for
// scheduling work against an index without exposing the embedding provider or
// the physical storage behind it.
type IndexRef struct {
	Model      ir.ModelID
	Name       string
	Projection string
}

func (manager *Manager) IndexFields(model ir.ModelID, name string) ([]ir.FieldID, bool) {
	if manager == nil {
		return nil, false
	}
	index, ok := manager.index(model, name)
	if !ok {
		return nil, false
	}
	return append([]ir.FieldID(nil), index.Descriptor.Fields...), true
}

func (manager *Manager) IndexRefs() []IndexRef {
	if manager == nil {
		return nil
	}
	result := make([]IndexRef, 0, len(manager.indexes))
	for _, index := range manager.indexes {
		result = append(result, IndexRef{Model: index.Descriptor.ModelID, Name: index.Descriptor.Name, Projection: index.projection})
	}
	return result
}

// RecoverPending invalidates stored vectors from an obsolete embedding space
// and returns the indexes with durable work to drain. A restart can pick up
// pending records even when their original drain no longer exists.
func (manager *Manager) RecoverPending(ctx context.Context) ([]IndexRef, error) {
	if manager == nil || ctx == nil {
		return nil, fmt.Errorf("P9_SEMANTIC_RUNTIME: context and manager are required")
	}
	if len(manager.indexes) != 0 {
		if err := manager.checkGeneration(ctx, manager.database); err != nil {
			return nil, err
		}
	}
	pending := make([]IndexRef, 0, len(manager.indexes))
	for _, index := range manager.indexes {
		if err := manager.markSpaceChange(ctx, index); err != nil {
			return nil, err
		}
		var exists bool
		status := manager.quote("status")
		query := "SELECT EXISTS(SELECT 1 FROM " + manager.hidden(index, "_state") +
			" WHERE " + status + "<>'ready' AND " + status + "<>'failed')"
		if err := manager.database.GetContext(ctx, &exists, query); err != nil {
			return nil, fmt.Errorf("P9_SEMANTIC_REFRESH: pending work check failed")
		}
		if exists {
			pending = append(pending, IndexRef{Model: index.Descriptor.ModelID, Name: index.Descriptor.Name, Projection: index.projection})
		}
	}
	return pending, nil
}

func (manager *Manager) markSpaceChange(ctx context.Context, index Index) error {
	fingerprint := hex.EncodeToString(index.SpaceFingerprint[:])
	var exists bool
	query := "SELECT EXISTS(SELECT 1 FROM " + manager.hidden(index, "_state") + " WHERE " + manager.quote("space_fingerprint") + "<>" + manager.placeholder(1) + ")"
	if err := manager.database.GetContext(ctx, &exists, query, fingerprint); err != nil {
		return fmt.Errorf("P9_SEMANTIC_REFRESH: space invalidation check failed")
	}
	if !exists {
		return nil
	}
	assignments := manager.quote("status") + "='pending'," +
		manager.quote("attempt_count") + "=0," +
		manager.quote("error_code") + "=NULL," +
		manager.quote("updated_at") + "=" + manager.quote("updated_at") + "+1"
	if manager.tracksStrikes(index) {
		assignments += "," + manager.quote("ambiguous_strikes") + "=0"
	}
	statement := "UPDATE " + manager.hidden(index, "_state") + " SET " + assignments +
		" WHERE " + manager.quote("space_fingerprint") + "<>" + manager.placeholder(1)
	if err := manager.execStateWrite(ctx, statement, fingerprint); err != nil {
		return semanticWriteError(err, "P9_SEMANTIC_REFRESH: space invalidation failed")
	}
	return nil
}

func (manager *Manager) RefreshAll(ctx context.Context) error {
	if manager == nil || ctx == nil {
		return fmt.Errorf("P9_SEMANTIC_RUNTIME: context and manager are required")
	}
	return manager.reconcileIndexes(ctx, manager.indexes)
}

func (manager *Manager) Refresh(ctx context.Context, model ir.ModelID, name string) error {
	if manager == nil || ctx == nil || model == "" || name == "" {
		return fmt.Errorf("P9_SEMANTIC_RUNTIME: context, manager, model, and index are required")
	}
	selected, ok := manager.index(model, name)
	if !ok {
		return fmt.Errorf("P9_SEMANTIC_SCHEMA: semantic index is absent")
	}
	return manager.reconcileIndexes(ctx, []Index{selected})
}

// Drain advances one index towards its sources without reading the owner table
// as a whole. It reports whether stale records remained once the pass finished:
// the queue coalesces an enqueue against the job that is still holding its
// lease, so a mark committed during the pass can only reach a worker if this
// pass hands its own successor forward.
func (manager *Manager) Drain(ctx context.Context, model ir.ModelID, name string) (bool, error) {
	if manager == nil || ctx == nil || model == "" || name == "" {
		return false, fmt.Errorf("P9_SEMANTIC_RUNTIME: context, manager, model, and index are required")
	}
	selected, ok := manager.index(model, name)
	if !ok {
		return false, fmt.Errorf("P9_SEMANTIC_SCHEMA: semantic index is absent")
	}
	deferred := observeexec.NewDeferredObserver(manager.observer)
	var pending bool
	err := func() error {
		lock := manager.indexLock(selected)
		lock.Lock()
		defer lock.Unlock()
		observed := semanticObservationModel(selected.Descriptor.ModelID)
		drainContext, drainSpan := observeexec.Begin(ctx, deferred, golem.Provider(manager.provider), observed, observe.KindSemantic, observe.OperationSemanticRefresh, observe.PhaseFinish)
		remaining, drainErr := manager.refresh(drainContext, selected, drainSpan)
		finishSemanticObservation(drainSpan, drainErr)
		pending = remaining
		return drainErr
	}()
	deferred.Flush()
	return pending, err
}

func (manager *Manager) reconcileIndexes(ctx context.Context, indexes []Index) error {
	deferred := observeexec.NewDeferredObserver(manager.observer)
	err := func() error {
		for _, index := range indexes {
			if err := manager.reconcileIndex(ctx, deferred, index); err != nil {
				return err
			}
		}
		return nil
	}()
	deferred.Flush()
	return err
}

func (manager *Manager) reconcileIndex(ctx context.Context, observer observe.Observer, index Index) error {
	lock := manager.indexLock(index)
	lock.Lock()
	defer lock.Unlock()
	model := semanticObservationModel(index.Descriptor.ModelID)
	refreshContext, refreshSpan := observeexec.Begin(ctx, observer, golem.Provider(manager.provider), model, observe.KindSemantic, observe.OperationSemanticRefresh, observe.PhaseFinish)
	err := manager.reconcile(refreshContext, index, refreshSpan)
	finishSemanticObservation(refreshSpan, err)
	return err
}

func (manager *Manager) indexLock(index Index) *sync.Mutex {
	key := string(index.Descriptor.ModelID) + "\x00" + index.Descriptor.Name
	manager.mu.Lock()
	defer manager.mu.Unlock()
	if manager.refreshLocks == nil {
		manager.refreshLocks = make(map[string]*sync.Mutex)
	}
	lock := manager.refreshLocks[key]
	if lock == nil {
		lock = &sync.Mutex{}
		manager.refreshLocks[key] = lock
	}
	return lock
}

func (manager *Manager) index(model ir.ModelID, name string) (Index, bool) {
	for _, index := range manager.indexes {
		if index.Descriptor.ModelID == model && index.Descriptor.Name == name {
			return index, true
		}
	}
	return Index{}, false
}

func (manager *Manager) Query(ctx context.Context, model ir.ModelID, name, query string, candidates Candidates, take int) (result []Rank, resultErr error) {
	if manager == nil {
		return nil, embedding.Failf(embedding.CodeInvalidInput, nil, "semantic manager is not configured")
	}
	return manager.QueryOn(ctx, manager.database, model, name, query, candidates, take)
}

// QueryOn executes semantic ranking through the supplied queryer. Transaction
// clients use this seam so candidate authorization and vector ranking observe
// the same database snapshot as their ordinary reads and writes.
func (manager *Manager) QueryOn(ctx context.Context, queryer sqlx.QueryerContext, model ir.ModelID, name, query string, candidates Candidates, take int) (result []Rank, resultErr error) {
	if manager == nil {
		return nil, embedding.Failf(embedding.CodeInvalidInput, nil, "semantic manager is not configured")
	}
	if queryer == nil {
		return nil, embedding.Failf(embedding.CodeInvalidInput, nil, "semantic query executor is not configured")
	}
	invalidContext := ctx == nil
	ctx, rankSpan := observeexec.Begin(ctx, manager.observer, golem.Provider(manager.provider), semanticObservationModel(model), observe.KindSemantic, observe.OperationSemanticRank, observe.PhaseFinish)
	defer func() { finishSemanticObservation(rankSpan, resultErr) }()
	if invalidContext {
		return nil, embedding.Failf(embedding.CodeInvalidInput, nil, "semantic query requires a non-nil context")
	}
	if name == "" {
		return nil, embedding.Failf(embedding.CodeInvalidInput, nil, "semantic query requires an index name")
	}
	if query == "" {
		return nil, embedding.Failf(embedding.CodeInvalidInput, nil, "semantic query text is empty")
	}
	selected, err := manager.rankIndex(model, name, candidates, take)
	if err != nil {
		return nil, err
	}
	input, err := embedding.NewQueryInput("query", query)
	if err != nil {
		return nil, embedding.Failf(embedding.CodeInvalidInput, err, "semantic query text of %d bytes is not a valid embedding input", len(query))
	}
	vectors, invalid, err := manager.embed(ctx, semanticObservationModel(model), selected.Provider, selected.Specification, []embedding.Input{input})
	if err != nil {
		return nil, err
	}
	if cause, rejected := invalid[0]; rejected {
		return nil, cause
	}
	vector, err := manager.vectorValue(vectors[0])
	if err != nil {
		return nil, embedding.Failf(embedding.CodeProvider, err, "provider vector of %d dimensions could not be encoded for storage", vectors[0].Dimensions())
	}
	ranks, err := manager.rankVectorOn(ctx, queryer, selected, vector, candidates, "", take)
	if err != nil {
		return nil, err
	}
	rankSpan.SetAggregateCount(int64(len(ranks)))
	return ranks, nil
}

// QueryVectorOn ranks a prepared vector without calling an embedding provider.
// The supplied queryer keeps ranking inside the caller's transaction snapshot.
func (manager *Manager) QueryVectorOn(ctx context.Context, queryer sqlx.QueryerContext, model ir.ModelID, name string, query embedding.QueryVector, candidates Candidates, take int) (result []Rank, resultErr error) {
	if manager == nil {
		return nil, embedding.Failf(embedding.CodeInvalidInput, nil, "semantic manager is not configured")
	}
	if queryer == nil {
		return nil, embedding.Failf(embedding.CodeInvalidInput, nil, "semantic query executor is not configured")
	}
	invalidContext := ctx == nil
	ctx, rankSpan := observeexec.Begin(ctx, manager.observer, golem.Provider(manager.provider), semanticObservationModel(model), observe.KindSemantic, observe.OperationSemanticRank, observe.PhaseFinish)
	defer func() { finishSemanticObservation(rankSpan, resultErr) }()
	if invalidContext {
		return nil, embedding.Failf(embedding.CodeInvalidInput, nil, "semantic vector search requires a non-nil context")
	}
	selected, err := manager.rankIndex(model, name, candidates, take)
	if err != nil {
		return nil, err
	}
	if err := query.Validate(); err != nil {
		return nil, embedding.Failf(embedding.CodeInvalidInput, err, "semantic query vector is invalid")
	}
	if query.Specification() != selected.Specification {
		return nil, embedding.Failf(embedding.CodeInvalidInput, nil, "semantic query vector does not match the index embedding specification")
	}
	vector, err := manager.vectorValue(query.Vector())
	if err != nil {
		return nil, embedding.Failf(embedding.CodeInvalidInput, err, "semantic query vector cannot be encoded for exact cosine distance")
	}
	ranks, err := manager.rankVectorOn(ctx, queryer, selected, vector, candidates, "", take)
	if err != nil {
		return nil, err
	}
	rankSpan.SetAggregateCount(int64(len(ranks)))
	return ranks, nil
}

func (manager *Manager) rankIndex(model ir.ModelID, name string, candidates Candidates, take int) (Index, error) {
	if take < 1 || take > MaximumResults {
		return Index{}, embedding.Failf(embedding.CodeInvalidInput, nil, "semantic result limit is %d, outside 1..%d", take, MaximumResults)
	}
	selected, ok := manager.index(model, name)
	if !ok {
		return Index{}, embedding.Failf(embedding.CodeInvalidInput, nil, "the requested model has no semantic index with the requested name")
	}
	if err := validateCandidates(selected, candidates); err != nil {
		return Index{}, err
	}
	return selected, nil
}

func validateCandidates(index Index, candidates Candidates) error {
	if candidates.SQL == "" {
		return embedding.Failf(embedding.CodeInvalidInput, nil, "semantic candidate set carries no SQL")
	}
	if candidates.NewScan == nil {
		return embedding.Failf(embedding.CodeInvalidInput, nil, "semantic candidate set carries no row scanner")
	}
	if len(index.Descriptor.Identity) == 0 {
		return embedding.Failf(embedding.CodeInvalidInput, nil, "semantic index declares no identity columns")
	}
	if len(candidates.Columns) != len(index.Descriptor.Identity) {
		return embedding.Failf(embedding.CodeInvalidInput, nil, "semantic candidate set projects %d columns but the index identifies rows by %d", len(candidates.Columns), len(index.Descriptor.Identity))
	}
	for position, column := range index.Descriptor.Identity {
		if candidates.Columns[position] != string(column.Name) {
			return embedding.Failf(embedding.CodeInvalidInput, nil, "semantic candidate column %d does not match the index identity column at that position", position)
		}
	}
	return nil
}

// QueryByKey ranks candidates against a stored vector rather than an embedded
// query. The source vector is read from managed storage, so a similarity
// request performs no embedding-provider call and compares vectors that were
// produced under the same canonical document framing.
func (manager *Manager) QueryByKey(ctx context.Context, model ir.ModelID, name, sourceKey string, source, candidates Candidates, take int) (result []Rank, resultErr error) {
	if manager == nil {
		return nil, embedding.Failf(embedding.CodeInvalidInput, nil, "semantic manager is not configured")
	}
	return manager.QueryByKeyOn(ctx, manager.database, model, name, sourceKey, source, candidates, take)
}

// QueryByKeyOn executes similarity ranking through the supplied queryer.
func (manager *Manager) QueryByKeyOn(ctx context.Context, queryer sqlx.QueryerContext, model ir.ModelID, name, sourceKey string, source, candidates Candidates, take int) (result []Rank, resultErr error) {
	if manager == nil {
		return nil, embedding.Failf(embedding.CodeInvalidInput, nil, "semantic manager is not configured")
	}
	if queryer == nil {
		return nil, embedding.Failf(embedding.CodeInvalidInput, nil, "semantic query executor is not configured")
	}
	invalidContext := ctx == nil
	ctx, rankSpan := observeexec.Begin(ctx, manager.observer, golem.Provider(manager.provider), semanticObservationModel(model), observe.KindSemantic, observe.OperationSemanticRank, observe.PhaseFinish)
	defer func() { finishSemanticObservation(rankSpan, resultErr) }()
	if invalidContext {
		return nil, embedding.Failf(embedding.CodeInvalidInput, nil, "semantic similarity search requires a non-nil context")
	}
	if name == "" {
		return nil, embedding.Failf(embedding.CodeInvalidInput, nil, "semantic similarity search requires an index name")
	}
	if sourceKey == "" {
		return nil, embedding.Failf(embedding.CodeInvalidInput, nil, "semantic similarity source key is empty")
	}
	selected, err := manager.rankIndex(model, name, candidates, take)
	if err != nil {
		return nil, err
	}
	if err := validateCandidates(selected, source); err != nil {
		return nil, err
	}
	vector, err := manager.sourceVectorOn(ctx, queryer, selected, sourceKey, source)
	if err != nil {
		return nil, err
	}
	ranks, err := manager.rankVectorOn(ctx, queryer, selected, vector, candidates, sourceKey, take)
	if err != nil {
		return nil, err
	}
	rankSpan.SetAggregateCount(int64(len(ranks)))
	return ranks, nil
}

func (manager *Manager) sourceVector(ctx context.Context, index Index, sourceKey string, source Candidates) (any, error) {
	return manager.sourceVectorOn(ctx, manager.database, index, sourceKey, source)
}

type statementObservingQueryer interface {
	GolemRecordsStatements()
}

func recordQueryerStatement(ctx context.Context, queryer sqlx.QueryerContext) {
	if _, alreadyObserved := queryer.(statementObservingQueryer); !alreadyObserved {
		observeexec.RecordStatement(ctx)
	}
}

func (manager *Manager) sourceVectorOn(ctx context.Context, queryer sqlx.QueryerContext, index Index, sourceKey string, source Candidates) (any, error) {
	vectorProjection := "golem_sv.embedding"
	if manager.provider == ir.PostgreSQL {
		vectorProjection = "golem_sv.embedding::text"
	}
	policyProvider := policyir.ProviderSQLite
	if manager.provider == ir.PostgreSQL {
		policyProvider = policyir.ProviderPostgreSQL
	}
	sourceSQL := policysql.RebasePlaceholders(source.SQL, 2, policyProvider)
	joins := make([]string, len(index.Descriptor.Identity))
	for position, column := range index.Descriptor.Identity {
		joins[position] = "golem_source." + manager.quote(column.Name) + "=golem_ss." + manager.quote(column.Name)
	}
	statement := "SELECT " + vectorProjection +
		" FROM " + manager.hidden(index, "_vec") + " AS golem_sv" +
		" JOIN " + manager.hidden(index, "_state") + " AS golem_ss ON golem_ss.record_key=golem_sv.record_key" +
		" JOIN (" + sourceSQL + ") AS golem_source ON " + strings.Join(joins, " AND ") +
		" WHERE golem_sv.record_key=" + manager.placeholder(1) +
		" AND golem_ss.space_fingerprint=" + manager.placeholder(2) +
		" AND golem_ss.status='ready'"
	fingerprint := hex.EncodeToString(index.SpaceFingerprint[:])
	arguments := make([]any, 0, len(source.Args)+2)
	arguments = append(arguments, sourceKey, fingerprint)
	arguments = append(arguments, source.Args...)
	recordQueryerStatement(ctx, queryer)
	if manager.reviewedGeneration != "" {
		arguments = append(arguments, manager.reviewedGeneration)
		guard := manager.generationMatchesSQL(len(arguments))
		var result struct {
			Current bool   `db:"current_generation"`
			Vector  []byte `db:"vector"`
		}
		query := "SELECT " + guard + " AS current_generation, CASE WHEN " + guard + " THEN (" + statement + ") END AS vector"
		if err := sqlx.GetContext(ctx, queryer, &result, query, arguments...); err != nil {
			if generationErr := manager.checkGeneration(ctx, queryer); errors.Is(generationErr, ErrStaleGeneration) {
				return nil, generationErr
			}
			return classifySourceVector(result.Vector, err)
		}
		if !result.Current {
			return nil, ErrStaleGeneration
		}
		if result.Vector == nil {
			return classifySourceVector(result.Vector, sql.ErrNoRows)
		}
		if manager.provider == ir.PostgreSQL {
			return classifySourceVector(string(result.Vector), nil)
		}
		return classifySourceVector(result.Vector, nil)
	}
	if manager.provider == ir.SQLite {
		var encoded []byte
		err := sqlx.GetContext(ctx, queryer, &encoded, statement, arguments...)
		return classifySourceVector(encoded, err)
	}
	var text string
	err := sqlx.GetContext(ctx, queryer, &text, statement, arguments...)
	return classifySourceVector(text, err)
}

func classifySourceVector[Vector ~string | ~[]byte](vector Vector, err error) (any, error) {
	switch {
	case errors.Is(err, context.Canceled):
		return nil, fmt.Errorf("P9_SEMANTIC_QUERY: semantic source vector read cancelled: %w", context.Canceled)
	case errors.Is(err, context.DeadlineExceeded):
		return nil, fmt.Errorf("P9_SEMANTIC_QUERY: semantic source vector read timed out: %w", context.DeadlineExceeded)
	case errors.Is(err, sql.ErrNoRows):
		return nil, fmt.Errorf("P9_SEMANTIC_QUERY: semantic source vector is unavailable")
	case err != nil:
		return nil, fmt.Errorf("P9_SEMANTIC_QUERY: semantic source vector read failed")
	case len(vector) == 0:
		return nil, fmt.Errorf("P9_SEMANTIC_QUERY: semantic source vector is empty")
	}
	return vector, nil
}

func (manager *Manager) rankVector(ctx context.Context, index Index, vector any, candidates Candidates, exclude string, take int) ([]Rank, error) {
	return manager.rankVectorOn(ctx, manager.database, index, vector, candidates, exclude, take)
}

func (manager *Manager) rankVectorOn(ctx context.Context, queryer sqlx.QueryerContext, index Index, vector any, candidates Candidates, exclude string, take int) ([]Rank, error) {
	statement := manager.exactSQLiteRankStatement(index, candidates, exclude != "")
	if manager.provider == ir.PostgreSQL {
		statement = manager.exactPostgreSQLRankStatement(index, candidates, exclude != "")
	}
	if err := readsql.ValidateStatementComplexity(candidates.Model, statement, candidates.MaxStatementBytes, candidates.MaxStatementAliases); err != nil {
		return nil, embedding.Failf(embedding.CodeInvalidInput, err, "semantic ranking statement exceeds configured complexity")
	}
	return manager.rankExactOn(ctx, queryer, index, statement, vector, candidates, exclude, take)
}

func (manager *Manager) rankExactOn(ctx context.Context, queryer sqlx.QueryerContext, index Index, statement string, vector any, candidates Candidates, exclude string, take int) ([]Rank, error) {
	arguments := make([]any, 0, len(candidates.Args)+4)
	arguments = append(arguments, vector)
	arguments = append(arguments, candidates.Args...)
	arguments = append(arguments, hex.EncodeToString(index.SpaceFingerprint[:]))
	if exclude != "" {
		arguments = append(arguments, exclude)
	}
	arguments = append(arguments, take)
	return manager.queryRanksOn(ctx, queryer, statement, arguments, take, candidates)
}

func (manager *Manager) queryRanksOn(ctx context.Context, queryer sqlx.QueryerContext, statement string, arguments []any, take int, candidates Candidates) ([]Rank, error) {
	guarded := manager.reviewedGeneration != ""
	if guarded {
		arguments = append(arguments, manager.reviewedGeneration)
		guard := manager.generationMatchesSQL(len(arguments))
		statement = "WITH generation AS (SELECT " + guard + " AS active), ranked AS (" + statement +
			") SELECT ranked.* FROM generation CROSS JOIN ranked WHERE generation.active UNION ALL SELECT NULL" +
			strings.Repeat(",NULL", len(candidates.Columns)+1) + " FROM generation WHERE NOT generation.active ORDER BY 2,1"
	}
	recordQueryerStatement(ctx, queryer)
	rows, err := queryer.QueryxContext(ctx, statement, arguments...)
	if err != nil {
		if guarded {
			if generationErr := manager.checkGeneration(ctx, queryer); errors.Is(generationErr, ErrStaleGeneration) {
				return nil, generationErr
			}
		}
		return nil, fmt.Errorf("P9_SEMANTIC_QUERY: ranking failed")
	}
	defer rows.Close()
	return decodeRanksGuarded(rows, take, candidates, guarded)
}

func (manager *Manager) exactPostgreSQLRankStatement(index Index, candidates Candidates, exclude bool) string {
	vectors, state := manager.hidden(index, "_vec"), manager.hidden(index, "_state")
	identity := make([]string, len(index.Descriptor.Identity))
	joins := make([]string, len(index.Descriptor.Identity))
	for position, column := range index.Descriptor.Identity {
		identity[position] = "golem_ss." + manager.quote(column.Name)
		joins[position] = "golem_sq." + manager.quote(column.Name) + "=golem_ss." + manager.quote(column.Name)
	}
	distance := "(golem_sv.embedding <=> " + manager.placeholder(1) + "::vector)"
	candidateSQL := policysql.RebasePlaceholders(candidates.SQL, 1, policyir.ProviderPostgreSQL)
	statement := "SELECT golem_sv.record_key COLLATE \"C\" AS record_key," + distance + "::double precision AS distance," + strings.Join(identity, ",") +
		" FROM " + vectors + " AS golem_sv" +
		" JOIN " + state + " AS golem_ss ON golem_ss.record_key=golem_sv.record_key" +
		" JOIN (" + candidateSQL + ") AS golem_sq ON " + strings.Join(joins, " AND ")
	position := len(candidates.Args) + 2
	statement += " WHERE golem_ss.space_fingerprint=" + manager.placeholder(position) + " AND golem_ss.status='ready'"
	if exclude {
		position++
		statement += " AND golem_sv.record_key<>" + manager.placeholder(position)
	}
	return statement + " ORDER BY (" + distance + "+0.0),golem_sv.record_key COLLATE \"C\" LIMIT " + manager.placeholder(position+1)
}

func (manager *Manager) exactSQLiteRankStatement(index Index, candidates Candidates, exclude bool) string {
	vectors, state := manager.hidden(index, "_vec"), manager.hidden(index, "_state")
	identity := make([]string, len(index.Descriptor.Identity))
	joins := make([]string, len(index.Descriptor.Identity))
	for position, column := range index.Descriptor.Identity {
		identity[position] = "golem_ss." + manager.quote(column.Name)
		joins[position] = "golem_sq." + manager.quote(column.Name) + "=golem_ss." + manager.quote(column.Name)
	}
	distance := "vec1_cos_distance(golem_sv.embedding," + manager.placeholder(1) + ")"
	candidateSQL := policysql.RebasePlaceholders(candidates.SQL, 1, policyir.ProviderSQLite)
	statement := "SELECT golem_sv.record_key," + distance + " AS distance," + strings.Join(identity, ",") +
		" FROM (" + candidateSQL + ") AS golem_sq" +
		" CROSS JOIN " + state + " AS golem_ss" +
		" CROSS JOIN " + vectors + " AS golem_sv"
	position := len(candidates.Args) + 2
	statement += " WHERE " + strings.Join(joins, " AND ") +
		" AND golem_sv.record_key=golem_ss.record_key" +
		" AND golem_ss.space_fingerprint=" + manager.placeholder(position) + " AND golem_ss.status='ready'"
	if exclude {
		position++
		statement += " AND golem_sv.record_key<>" + manager.placeholder(position)
	}
	return statement + " ORDER BY distance,golem_sv.record_key LIMIT " + manager.placeholder(position+1)
}

// placeholder mirrors the provider policy dialects, which both emit ordinal
// placeholders. The rank statement reuses the query vector, so its binds cannot
// be positional.
func (manager *Manager) placeholder(position int) string {
	if manager.provider == ir.PostgreSQL {
		return "$" + strconv.Itoa(position)
	}
	return "?" + strconv.Itoa(position)
}

const cosineDistanceRounding = 1e-6

func roundedCosineDistance(distance float64) (float64, bool) {
	if math.IsNaN(distance) || distance < -cosineDistanceRounding || distance > 2+cosineDistanceRounding {
		return 0, false
	}
	return math.Max(distance, 0), true
}

func decodeRanks(rows *sqlx.Rows, capacity int, candidates Candidates) ([]Rank, error) {
	return decodeRanksGuarded(rows, capacity, candidates, false)
}

func decodeRanksGuarded(rows *sqlx.Rows, capacity int, candidates Candidates, guarded bool) ([]Rank, error) {
	result := make([]Rank, 0, capacity)
	var key sql.NullString
	var probe []any
	if guarded {
		probe = make([]any, len(candidates.Columns)+2)
		probe[0] = &key
		for i := 1; i < len(probe); i++ {
			probe[i] = discardedRankColumn{}
		}
	}
	for rows.Next() {
		if guarded {
			if err := rows.Scan(probe...); err != nil {
				return nil, fmt.Errorf("P9_SEMANTIC_QUERY: ranking generation decode failed")
			}
			if !key.Valid {
				return nil, ErrStaleGeneration
			}
		}
		var rank Rank
		scan := candidates.NewScan()
		destinations := make([]any, 0, len(candidates.Columns)+2)
		destinations = append(destinations, &rank.Key, &rank.Distance)
		destinations = append(destinations, scan.Destinations()...)
		if len(destinations) != len(candidates.Columns)+2 {
			return nil, fmt.Errorf("P9_SEMANTIC_QUERY: ranking identity projection mismatch")
		}
		if err := rows.Scan(destinations...); err != nil {
			return nil, fmt.Errorf("P9_SEMANTIC_QUERY: ranking decode failed")
		}
		distance, valid := roundedCosineDistance(rank.Distance)
		if !valid {
			return nil, fmt.Errorf("P9_SEMANTIC_QUERY: invalid cosine distance")
		}
		rank.Distance = distance
		rank.Identity = scan.RawValues()
		result = append(result, rank)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("P9_SEMANTIC_QUERY: ranking stream failed")
	}
	sort.SliceStable(result, func(left, right int) bool {
		if result[left].Distance == result[right].Distance {
			return result[left].Key < result[right].Key
		}
		return result[left].Distance < result[right].Distance
	})
	return result, nil
}

type discardedRankColumn struct{}

func (discardedRankColumn) Scan(any) error { return nil }

type sourceRecord struct {
	key       string
	text      string
	hash      [32]byte
	identity  []any
	updatedAt int64
}

type stateRecord struct {
	hash        []byte
	fingerprint string
	status      string
	updatedAt   int64
}

type keyedStateRecord struct {
	key string
	stateRecord
}

type staleRecord struct {
	key         string
	hash        []byte
	fingerprint string
	updatedAt   int64
}

// observedRecord names one shadow state row by the updated_at value the pass
// actually read. Every state write a pass makes is conditioned on that value: a
// mark rewrites updated_at inside the writing transaction, so a record marked
// again while the pass was calling the embedding provider no longer matches its
// guard and is left stale for the next probe instead of being flipped back to
// ready under the vector the pass computed from the older content.
type observedRecord struct {
	key       string
	updatedAt int64
}

// semanticUnobserved guards a record whose state row the pass never read.
// updated_at is CHECKed non-negative, so it matches no stored row: a state row
// that appeared during the pass keeps whatever the writer put there.
const semanticUnobserved = -1

// MarkRecord is one record a write touched. Identity carries the record's
// primary key as LOGICAL values in physical primary-key order — [16]byte for
// UUID, int64, string, []byte, time.Time — and the Manager converts them to
// each index's mirrored identity columns. Key is the caller's own encoding of
// that identity; it is cross-checked rather than trusted, because a key that
// disagrees with the identity would mark a record that no drain can ever find.
type MarkRecord struct {
	Key      string
	Identity []any
}

type markRow struct {
	key      string
	identity []any
}

// MarkStale records that the write path changed these records, on the caller's
// executor so the marks commit and roll back with the write itself. A record
// that has been indexed before keeps its stored source hash, space fingerprint,
// and mirrored identity untouched: the drain re-derives the document and flips
// an unchanged record back to ready without an embedding-provider call. A
// record that has never been indexed is inserted with an EMPTY source hash,
// which no real document hash can equal, so the drain must embed it.
func (manager *Manager) MarkStale(ctx context.Context, executor sqlx.ExecerContext, model ir.ModelID, maximumParameters int, records []MarkRecord) error {
	if manager == nil || ctx == nil || executor == nil {
		return fmt.Errorf("P9_SEMANTIC_MARK: context, manager, and executor are required")
	}
	if len(records) == 0 {
		return nil
	}
	selected := make([]Index, 0, len(manager.indexes))
	for _, index := range manager.indexes {
		if index.Descriptor.ModelID == model {
			selected = append(selected, index)
		}
	}
	if len(selected) == 0 {
		return nil
	}
	if err := manager.requireGeneration(ctx, executor); err != nil {
		return err
	}
	for _, index := range selected {
		rows, err := manager.markRows(index, records)
		if err != nil {
			return err
		}
		if err := manager.markIndex(ctx, executor, index, maximumParameters, rows); err != nil {
			return err
		}
	}
	return nil
}

// markRows converts every record's logical identity into the index's mirrored
// physical representation, re-derives the record key from those converted
// values, and refuses any record whose caller-supplied key disagrees. Deriving
// from the converted values is what keeps one encoder between this path and the
// refresh scan: the values bound here are the values that column yields when
// read back. Rows are deduplicated and ordered by key so concurrent writers
// take shadow-row locks in one order.
func (manager *Manager) markRows(index Index, records []MarkRecord) ([]markRow, error) {
	width := len(index.Descriptor.Identity)
	result := make([]markRow, 0, len(records))
	seen := make(map[string]bool, len(records))
	for _, record := range records {
		if len(record.Identity) != width || width == 0 {
			return nil, fmt.Errorf("P9_SEMANTIC_MARK: identity width does not match the shadow contract")
		}
		identity := make([]any, width)
		for position, column := range index.Descriptor.Identity {
			converted, err := manager.markIdentityValue(column, record.Identity[position])
			if err != nil {
				return nil, err
			}
			identity[position] = converted
		}
		key, err := semantickey.Encode(identity)
		if err != nil {
			return nil, fmt.Errorf("P9_SEMANTIC_MARK: identity is not encodable")
		}
		if record.Key != key {
			return nil, fmt.Errorf("P9_SEMANTIC_MARK: record key does not match its primary identity")
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		result = append(result, markRow{key: key, identity: identity})
	}
	sort.Slice(result, func(left, right int) bool { return result[left].key < result[right].key })
	return result, nil
}

// markIdentityValue converts one logical primary-key value into the physical
// representation the owner column actually stores. This is not cosmetic: the
// drain reaches owner rows by joining the shadow table's mirrored identity
// columns, so a value in the wrong representation joins nothing, is classified
// as an absent owner, and has its vector deleted. Every combination this cannot
// convert with certainty is refused rather than bound approximately.
func (manager *Manager) markIdentityValue(column semanticstorage.IdentityColumn, value any) (any, error) {
	if value == nil {
		return nil, fmt.Errorf("P9_SEMANTIC_MARK: identity column %q is null", column.Name)
	}
	unsupported := fmt.Errorf("P9_SEMANTIC_MARK: identity column %q cannot bind %T into %s storage", column.Name, value, column.Storage.Kind)
	switch column.Storage.Kind {
	case physical.StorageSQLiteText, physical.StoragePostgreSQLText, physical.StoragePostgreSQLVarchar, physical.StoragePostgreSQLUUID:
		switch typed := value.(type) {
		case string:
			return typed, nil
		case [16]byte:
			return markUUIDText(typed), nil
		}
		return nil, unsupported
	case physical.StorageSQLiteInteger:
		switch typed := value.(type) {
		case int64:
			return typed, nil
		case time.Time:
			return typed.UTC().UnixMicro(), nil
		}
		return nil, unsupported
	case physical.StoragePostgreSQLBoolean:
		if typed, ok := value.(bool); ok {
			return typed, nil
		}
		return nil, unsupported
	case physical.StoragePostgreSQLBigInt:
		if typed, ok := value.(int64); ok {
			return typed, nil
		}
		return nil, unsupported
	case physical.StoragePostgreSQLInteger:
		if typed, ok := value.(int64); ok {
			if typed > math.MaxInt32 || typed < math.MinInt32 {
				return nil, fmt.Errorf("P9_SEMANTIC_MARK: identity column %q is outside integer storage range", column.Name)
			}
			return int32(typed), nil
		}
		return nil, unsupported
	case physical.StoragePostgreSQLSmallInt:
		if typed, ok := value.(int64); ok {
			if typed > math.MaxInt16 || typed < math.MinInt16 {
				return nil, fmt.Errorf("P9_SEMANTIC_MARK: identity column %q is outside smallint storage range", column.Name)
			}
			return int16(typed), nil
		}
		return nil, unsupported
	case physical.StorageSQLiteBlob, physical.StoragePostgreSQLBytea:
		if typed, ok := value.([]byte); ok {
			return typed, nil
		}
		return nil, unsupported
	case physical.StoragePostgreSQLTimestampTZ:
		// Both providers store instants at microsecond resolution, so a caller's
		// nanoseconds are not part of the stored identity and must not be part of
		// the key derived from it.
		if typed, ok := value.(time.Time); ok {
			return typed.UTC().Truncate(time.Microsecond), nil
		}
		return nil, unsupported
	}
	return nil, unsupported
}

func markUUIDText(value [16]byte) string {
	encoded := hex.EncodeToString(value[:])
	return encoded[:8] + "-" + encoded[8:12] + "-" + encoded[12:16] + "-" + encoded[16:20] + "-" + encoded[20:]
}

// markIndex writes one statement per chunk. The conflict arm deliberately
// leaves source_hash, space_fingerprint, and the mirrored identity columns
// alone: a record that has been indexed before already carries the identity
// storeBatch copied out of the owner table, which is more trustworthy than any
// conversion performed here.
func (manager *Manager) markIndex(ctx context.Context, executor sqlx.ExecerContext, index Index, maximumParameters int, rows []markRow) error {
	if len(rows) == 0 {
		return nil
	}
	width := len(index.Descriptor.Identity)
	columns := ""
	for _, column := range index.Descriptor.Identity {
		columns += "," + manager.quote(column.Name)
	}
	empty := "x''"
	if manager.provider == ir.PostgreSQL {
		empty = "''::bytea"
	}
	fingerprint := hex.EncodeToString(index.SpaceFingerprint[:])
	generation := manager.quote("updated_at") + "+1"
	if manager.provider == ir.PostgreSQL {
		generation = manager.hidden(index, "_state") + "." + manager.quote("updated_at") + "+1"
	}
	chunk := semanticMarkChunkSize(maximumParameters, width)
	if chunk < 1 {
		return fmt.Errorf("P9_SEMANTIC_MARK: identity is too wide to mark")
	}
	strikes := manager.tracksStrikes(index)
	strikeColumn, strikeReset := "", ""
	if strikes {
		strikeColumn = "," + manager.quote("ambiguous_strikes")
		strikeReset = "," + manager.quote("ambiguous_strikes") + "=0"
	}
	for offset := 0; offset < len(rows); offset += chunk {
		end := offset + chunk
		if end > len(rows) {
			end = len(rows)
		}
		arguments := make([]any, 0, 2+(end-offset)*(1+width))
		arguments = append(arguments, fingerprint, time.Now().UTC().UnixMicro())
		tuples := make([]string, 0, end-offset)
		for _, row := range rows[offset:end] {
			slots := make([]string, 0, width)
			arguments = append(arguments, row.key)
			keySlot := manager.placeholder(len(arguments))
			for _, value := range row.identity {
				arguments = append(arguments, value)
				slots = append(slots, manager.placeholder(len(arguments)))
			}
			tuple := "(" + keySlot + "," + empty + "," + manager.placeholder(1) + ",'pending',0,NULL," + manager.placeholder(2)
			if width > 0 {
				tuple += "," + strings.Join(slots, ",")
			}
			if strikes {
				tuple += ",0"
			}
			tuples = append(tuples, tuple+")")
		}
		statement := "INSERT INTO " + manager.hidden(index, "_state") +
			" (" + manager.quote("record_key") + "," + manager.quote("source_hash") + "," + manager.quote("space_fingerprint") + "," +
			manager.quote("status") + "," + manager.quote("attempt_count") + "," + manager.quote("error_code") + "," + manager.quote("updated_at") + columns + strikeColumn + ")" +
			" VALUES " + strings.Join(tuples, ",") +
			" ON CONFLICT(" + manager.quote("record_key") + ") DO UPDATE SET " +
			manager.quote("status") + "='pending'," + manager.quote("updated_at") + "=" + generation + strikeReset
		observeexec.RecordStatement(ctx)
		if _, err := executor.ExecContext(ctx, statement, arguments...); err != nil {
			return fmt.Errorf("P9_SEMANTIC_MARK: stale mark failed")
		}
	}
	return nil
}

func semanticMarkChunkSize(maximumParameters, width int) int {
	if maximumParameters > semanticMarkBinds {
		maximumParameters = semanticMarkBinds
	}
	capacity := (maximumParameters - 2) / (1 + width)
	if capacity < semanticMarkChunk {
		return capacity
	}
	return semanticMarkChunk
}

// refresh advances one index by exactly the records the write path marked
// stale. The owner table is never read as a whole: the stale partial index
// names the records, and their owner rows are reached through the identity
// columns the shadow state table mirrors.
func (manager *Manager) refresh(ctx context.Context, index Index, span *observeexec.Span) (bool, error) {
	if err := manager.checkGeneration(ctx, manager.database); err != nil {
		return false, err
	}
	table, ok := semanticOwnerTable(manager.schema, index.Descriptor.ModelID)
	if !ok || table.PrimaryKey == nil || len(table.PrimaryKey.Columns) == 0 {
		return false, fmt.Errorf("P9_SEMANTIC_SCHEMA: semantic model has no physical primary identity")
	}
	stale, err := manager.scanStale(ctx, index, semanticStaleProbe)
	if err != nil {
		return false, fmt.Errorf("P9_SEMANTIC_REFRESH: stale probe failed")
	}
	if err := manager.applyStale(ctx, index, table, stale, span); err != nil {
		return false, err
	}
	remaining, err := manager.scanStale(ctx, index, 1)
	if err != nil {
		return false, fmt.Errorf("P9_SEMANTIC_REFRESH: stale probe failed")
	}
	return len(remaining) > 0, nil
}

// livenessExhausted names the candidates whose most recent probe failed, so the
// next pass draws different ones. Rotation cannot be expressed as a cursor: a
// record key is length prefixed, so its order is not the order a source scan
// visits records in, and a cursor would exclude a viable candidate for good.
// A candidate that answers clears the set, because a failure during an outage
// says nothing about the candidate itself.
func (manager *Manager) livenessExhausted(index Index) map[string]bool {
	key := string(index.Descriptor.ModelID) + "\x00" + index.Descriptor.Name
	manager.mu.Lock()
	defer manager.mu.Unlock()
	exhausted := make(map[string]bool, len(manager.livenessSpent[key]))
	for candidate := range manager.livenessSpent[key] {
		exhausted[candidate] = true
	}
	return exhausted
}

func (manager *Manager) spendLivenessCandidate(index Index, record string) {
	key := string(index.Descriptor.ModelID) + "\x00" + index.Descriptor.Name
	manager.mu.Lock()
	defer manager.mu.Unlock()
	if manager.livenessSpent == nil {
		manager.livenessSpent = make(map[string]map[string]bool)
	}
	spent := manager.livenessSpent[key]
	if spent == nil {
		spent = make(map[string]bool, semanticLivenessSpent)
		manager.livenessSpent[key] = spent
	}
	if len(spent) >= semanticLivenessSpent {
		for candidate := range spent {
			delete(spent, candidate)
			break
		}
	}
	spent[record] = true
}

// livenessCursorFor walks the draw through record-key order, which is the order
// the draw itself selects in, so progress past a candidate that yields nothing
// is monotonic and does not depend on remembering it. The exclusion set cannot
// do that job: it is bounded, and an index can hold more useless candidates
// than it has room for.
func (manager *Manager) livenessCursorFor(index Index) string {
	key := string(index.Descriptor.ModelID) + "\x00" + index.Descriptor.Name
	manager.mu.Lock()
	defer manager.mu.Unlock()
	return manager.livenessCursor[key]
}

func (manager *Manager) advanceLivenessCursor(index Index, record string) {
	key := string(index.Descriptor.ModelID) + "\x00" + index.Descriptor.Name
	manager.mu.Lock()
	defer manager.mu.Unlock()
	if manager.livenessCursor == nil {
		manager.livenessCursor = make(map[string]string)
	}
	manager.livenessCursor[key] = record
}

func (manager *Manager) clearLivenessCandidates(index Index) {
	key := string(index.Descriptor.ModelID) + "\x00" + index.Descriptor.Name
	manager.mu.Lock()
	defer manager.mu.Unlock()
	delete(manager.livenessSpent, key)
}

// livenessCandidates draws a bounded set of already-stored documents for the
// drain to probe. It starts from the candidate that last answered and wraps, so
// a record the provider has stopped accepting is tried at most once per pass
// and stops being the first choice as soon as another one answers.
func (manager *Manager) livenessCandidates(ctx context.Context, index Index, table physical.PhysicalTable) ([]livenessProbe, error) {
	cursor := manager.livenessCursorFor(index)
	for attempt := 0; attempt < semanticLivenessProbes; attempt++ {
		keys, err := manager.readyKeys(ctx, index, cursor, semanticLivenessProbes)
		if err != nil {
			return nil, err
		}
		if len(keys) == 0 {
			if cursor == "" {
				return nil, nil
			}
			cursor = ""
			manager.advanceLivenessCursor(index, "")
			continue
		}
		stale := make([]staleRecord, 0, len(keys))
		for _, key := range keys {
			stale = append(stale, staleRecord{key: key})
		}
		owners, err := manager.scanOwners(ctx, table, index, stale)
		if err != nil {
			return nil, err
		}
		candidates := make([]livenessProbe, 0, len(keys))
		for _, key := range keys {
			cursor = key
			manager.advanceLivenessCursor(index, key)
			source, exists := owners[key]
			if !exists {
				continue
			}
			candidates = append(candidates, livenessProbe{key: key, text: source.text})
		}
		if len(candidates) != 0 {
			return candidates, nil
		}
	}
	return nil, nil
}

func (manager *Manager) readyKeys(ctx context.Context, index Index, after string, limit int) ([]string, error) {
	if limit <= 0 {
		return nil, nil
	}
	query := "SELECT " + manager.quote("record_key") + " FROM " + manager.hidden(index, "_state") +
		" WHERE " + manager.quote("status") + "='ready'"
	arguments := []any{}
	if after != "" {
		query += " AND " + manager.quote("record_key") + ">" + manager.placeholder(1)
		arguments = append(arguments, after)
	}
	query += " ORDER BY " + manager.quote("record_key") + " LIMIT " + strconv.Itoa(limit)
	observeexec.RecordStatement(ctx)
	var keys []string
	if err := manager.database.SelectContext(ctx, &keys, query, arguments...); err != nil {
		return nil, fmt.Errorf("P9_SEMANTIC_REFRESH: liveness candidate scan failed")
	}
	return keys, nil
}

// applyStale sorts one probed page into the three outcomes a mark can have.
// A mark carries no evidence that the document actually changed, so the
// recomputed content hash decides: an unchanged document is flipped back to
// ready without reaching the embedding provider at all, which is what makes
// marking every write affordable and what contains a mark that lies.
func (manager *Manager) applyStale(ctx context.Context, index Index, table physical.PhysicalTable, stale []staleRecord, span *observeexec.Span) error {
	if len(stale) == 0 {
		span.SetAggregateCount(0)
		return nil
	}
	owners, err := manager.scanOwners(ctx, table, index, stale)
	if err != nil {
		return fmt.Errorf("P9_SEMANTIC_REFRESH: source fetch failed")
	}
	fingerprint := hex.EncodeToString(index.SpaceFingerprint[:])
	dirty := make([]sourceRecord, 0, len(stale))
	unchanged := make([]observedRecord, 0, len(stale))
	absent := make([]observedRecord, 0, len(stale))
	pass := &embedPass{spent: manager.livenessExhausted(index), table: table}
	for _, record := range stale {
		observed := observedRecord{key: record.key, updatedAt: record.updatedAt}
		source, exists := owners[record.key]
		if !exists {
			absent = append(absent, observed)
			continue
		}
		if len(record.hash) == sha256.Size && record.fingerprint == fingerprint && equalBytes(record.hash, source.hash[:]) {
			unchanged = append(unchanged, observed)
			pass.considerLiveness(livenessProbe{key: record.key, text: source.text})
			continue
		}
		source.updatedAt = record.updatedAt
		dirty = append(dirty, source)
	}
	span.SetAggregateCount(int64(len(dirty) + len(unchanged) + len(absent)))
	// Every write below happens after the provider round trip, so all three
	// outcomes are guarded against the same window: whatever the pass decided
	// about a record only lands while that record still looks the way it did
	// when the pass read it.
	if err := manager.embedDirty(ctx, index, fingerprint, dirty, pass); err != nil {
		return err
	}
	if err := manager.markReady(ctx, index, unchanged); err != nil {
		return semanticWriteError(err, "P9_SEMANTIC_REFRESH: unchanged record flip failed")
	}
	if err := manager.deleteRecords(ctx, index, absent); err != nil {
		return semanticWriteError(err, "P9_SEMANTIC_REFRESH: stale vector cleanup failed")
	}
	if err := manager.isolateRefusedBatches(ctx, index, fingerprint, pass); err != nil {
		return err
	}
	if err := manager.strikeRefusals(ctx, index, pass); err != nil {
		return err
	}
	return pass.finish(ctx, index)
}

func (manager *Manager) reconcile(ctx context.Context, index Index, span *observeexec.Span) error {
	if err := manager.checkGeneration(ctx, manager.database); err != nil {
		return err
	}
	table, ok := semanticOwnerTable(manager.schema, index.Descriptor.ModelID)
	if !ok || table.PrimaryKey == nil || len(table.PrimaryKey.Columns) == 0 {
		return fmt.Errorf("P9_SEMANTIC_SCHEMA: semantic model has no physical primary identity")
	}
	fingerprint := hex.EncodeToString(index.SpaceFingerprint[:])
	var aggregate int64
	pass := &embedPass{spent: manager.livenessExhausted(index), table: table}
	var sourceCursor []any
	dirtyPending := make([]sourceRecord, 0, index.Specification.MaximumBatch())
	for {
		records, err := manager.scanSourcePage(ctx, table, index, sourceCursor, semanticReconcilePage)
		if err != nil {
			return fmt.Errorf("P9_SEMANTIC_REFRESH: source scan failed")
		}
		if len(records) == 0 {
			break
		}
		states, err := manager.scanStatesForSources(ctx, index, records)
		if err != nil {
			return fmt.Errorf("P9_SEMANTIC_REFRESH: state scan failed")
		}
		dirty := make([]sourceRecord, 0, len(records))
		unchanged := make([]observedRecord, 0, len(records))
		for _, record := range records {
			state, exists := states[record.key]
			record.updatedAt = semanticUnobserved
			if exists {
				record.updatedAt = state.updatedAt
			}
			if !exists || len(state.hash) != sha256.Size || state.fingerprint != fingerprint || !equalBytes(state.hash, record.hash[:]) {
				dirty = append(dirty, record)
				continue
			}
			if state.status == "ready" {
				pass.considerLiveness(livenessProbe{key: record.key, text: record.text})
			}
			if state.status != "ready" {
				unchanged = append(unchanged, observedRecord{key: record.key, updatedAt: state.updatedAt})
			}
		}
		aggregate += int64(len(dirty) + len(unchanged))
		dirtyPending = append(dirtyPending, dirty...)
		flush := len(dirtyPending) / index.Specification.MaximumBatch() * index.Specification.MaximumBatch()
		if flush != 0 {
			if err := manager.embedDirty(ctx, index, fingerprint, dirtyPending[:flush], pass); err != nil {
				return err
			}
			copy(dirtyPending, dirtyPending[flush:])
			dirtyPending = dirtyPending[:len(dirtyPending)-flush]
		}
		if err := manager.markReady(ctx, index, unchanged); err != nil {
			return semanticWriteError(err, "P9_SEMANTIC_REFRESH: unchanged record flip failed")
		}
		sourceCursor = append(sourceCursor[:0], records[len(records)-1].identity...)
		if len(records) < semanticReconcilePage {
			break
		}
	}
	if err := manager.embedDirty(ctx, index, fingerprint, dirtyPending, pass); err != nil {
		return err
	}
	if err := manager.isolateRefusedBatches(ctx, index, fingerprint, pass); err != nil {
		return err
	}

	stateCursor := ""
	for {
		states, err := manager.scanStatePage(ctx, index, stateCursor, semanticReconcilePage)
		if err != nil {
			return fmt.Errorf("P9_SEMANTIC_REFRESH: state scan failed")
		}
		if len(states) == 0 {
			break
		}
		stale := make([]staleRecord, len(states))
		for position, state := range states {
			stale[position] = staleRecord{key: state.key, updatedAt: state.updatedAt}
		}
		owners, err := manager.scanOwners(ctx, table, index, stale)
		if err != nil {
			return fmt.Errorf("P9_SEMANTIC_REFRESH: stale source probe failed")
		}
		absent := make([]observedRecord, 0, len(states))
		for _, state := range states {
			if _, present := owners[state.key]; present {
				continue
			}
			aggregate++
			absent = append(absent, observedRecord{key: state.key, updatedAt: state.updatedAt})
		}
		if err := manager.deleteRecords(ctx, index, absent); err != nil {
			return semanticWriteError(err, "P9_SEMANTIC_REFRESH: stale vector cleanup failed")
		}
		stateCursor = states[len(states)-1].key
		if len(states) < semanticReconcilePage {
			break
		}
	}
	span.SetAggregateCount(aggregate)
	if err := manager.strikeRefusals(ctx, index, pass); err != nil {
		return err
	}
	return pass.finish(ctx, index)
}

type embedPass struct {
	table       physical.PhysicalTable
	unreachable bool
	deferred    error
	consecutive int
	pending     int
	succeeded   bool
	refused     []sourceRecord
	spent       map[string]bool
	exhausted   bool
	probed      bool
	isolating   bool
	isolateErr  error
	isolate     [][]sourceRecord
	isolated    int
	after       []livenessProbe
	before      []livenessProbe
}

func (pass *embedPass) considerLiveness(probe livenessProbe) {
	if !pass.spent[probe.key] && len(pass.after) < semanticLivenessProbes {
		pass.after = append(pass.after, probe)
		return
	}
	if len(pass.before) < semanticLivenessProbes {
		pass.before = append(pass.before, probe)
	}
}

func (pass *embedPass) adoptLiveness(candidates []livenessProbe) {
	pass.after = candidates
	pass.before = nil
}

func (pass *embedPass) hasLiveness() bool {
	return len(pass.after)+len(pass.before) > 0
}

// livenessSet prefers candidates whose last probe did not fail. Falling back to
// spent ones means the index has nothing else to offer, so the pass reports
// that and the record of past failures is forgotten: it has stopped narrowing
// the choice and would otherwise pin the next pass to the same candidates.
func (pass *embedPass) livenessSet() []livenessProbe {
	pass.exhausted = len(pass.after) == 0 && len(pass.before) != 0
	set := make([]livenessProbe, 0, semanticLivenessProbes)
	for _, probe := range append(append([]livenessProbe{}, pass.after...), pass.before...) {
		if len(set) == semanticLivenessProbes {
			break
		}
		set = append(set, probe)
	}
	return set
}

// livenessProbe is one already-stored document a pass may re-embed to decide
// whether the provider is answering. A probe that fails is evidence about the
// candidate as much as about the provider, so a pass never reuses one and the
// next pass starts from whichever candidate last answered.
type livenessProbe struct {
	key  string
	text string
}

func (pass *embedPass) settled() {
	pass.consecutive = 0
}

func (pass *embedPass) note(err error) {
	pass.deferred = cmp.Or(pass.deferred, err)
}

func (pass *embedPass) deferCall(err error) {
	pass.note(err)
	pass.consecutive++
}

func (pass *embedPass) deferBatch(err error, batch []sourceRecord) {
	pass.deferCall(err)
	pass.pending += len(batch)
}

// refuse records a record the provider named on its own. Outside isolation the
// call that refused it is the pass's own attempt and counts against the outage
// budget, which is the only thing bounding a provider whose maximum batch is
// one. Inside isolation it must not: the pass has already established that the
// provider answers, and counting there is what starved the records behind a
// culprit.
func (pass *embedPass) refuse(err error, record sourceRecord) {
	pass.note(err)
	pass.pending++
	if !pass.isolating {
		pass.consecutive++
	}
	pass.refused = append(pass.refused, record)
}

// deferIsolation accounts for records a refused batch left behind: those the
// pass never isolated, and those isolation ran out of budget for. A batch whose
// records all embed on their own leaves nothing here, so the pass reports no
// pending work and no error for it.
func (pass *embedPass) deferIsolation(batches [][]sourceRecord) {
	for _, batch := range batches {
		if len(batch) == 0 {
			continue
		}
		pass.note(pass.isolateErr)
		pass.pending += len(batch)
	}
}

func (pass *embedPass) finish(ctx context.Context, index Index) error {
	if pass.deferred == nil {
		return nil
	}
	_, span := observeexec.BeginChild(ctx, semanticObservationModel(index.Descriptor.ModelID), observe.KindSemantic, observe.OperationSemanticRefresh, observe.PhaseRetry)
	span.SetAggregateCount(int64(pass.pending))
	observeexec.Finish(span, observe.OutcomeRetrying, observe.ReasonProvider)
	return pass.deferred
}

func (manager *Manager) tracksStrikes(index Index) bool {
	return index.Descriptor.StateVersion >= semanticstorage.StateVersionStrikes
}

// isolateRefusedBatches finds the culprit in each batch the pass could not
// place while the provider was silent. It runs only once something has
// succeeded, and spends a bounded number of calls, so a batch larger than that
// budget is finished by later passes rather than in one.
func (manager *Manager) isolateRefusedBatches(ctx context.Context, index Index, fingerprint string, pass *embedPass) error {
	if len(pass.isolate) == 0 {
		return nil
	}
	proven, err := manager.proveLiveness(ctx, index, pass)
	if err != nil {
		return err
	}
	if !proven && pass.hasLiveness() {
		// The provider answered nothing and this index has documents that could
		// have shown otherwise, so the batch waits. An index with nothing stored
		// has no such evidence to offer, and there isolation is the experiment.
		pass.deferIsolation(pass.isolate)
		pass.isolate = nil
		return nil
	}
	// The batches that were deferred are what raised the outage streak, and the
	// evidence the streak stands in for has now arrived, so it no longer
	// describes anything. Leaving it would close the pass to its own isolation.
	pass.settled()
	batches := pass.isolate
	pass.isolate = nil
	pass.isolating = true
	defer func() { pass.isolating = false }()
	for remaining, batch := range batches {
		for position, record := range batch {
			if pass.isolated >= semanticIsolationCalls {
				pass.deferIsolation(append([][]sourceRecord{batch[position:]}, batches[remaining+1:]...))
				return nil
			}
			pass.isolated++
			if err := manager.embedDirty(ctx, index, fingerprint, []sourceRecord{record}, pass); err != nil {
				return err
			}
		}
	}
	return nil
}

// embedDirty embeds dirty in batches the provider accepts, storing what it
// returns and deferring or quarantining the rest. After semanticOutageBatches
// consecutive failed calls it runs a fresh liveness probe. While probes show
// the provider answering, the failures belong to those batches, the count
// starts again and the records behind them go on, so a pass spends at most one
// probe per semanticOutageBatches failed batches. The first probe that finds
// no answer stops the pass's calls to the provider.
func (manager *Manager) embedDirty(ctx context.Context, index Index, fingerprint string, dirty []sourceRecord, pass *embedPass) error {
	maximum := index.Specification.MaximumBatch()
	for offset := 0; offset < len(dirty); offset += maximum {
		end := offset + maximum
		if end > len(dirty) {
			end = len(dirty)
		}
		batch := make([]sourceRecord, 0, end-offset)
		inputs := make([]embedding.Input, 0, end-offset)
		for position, record := range dirty[offset:end] {
			// Provider results are positional. Use a batch-local correlation key so
			// the provider never receives the canonical database identity retained
			// by Golem's private state and vector tables.
			input, inputErr := embedding.NewDocumentInput("source-"+strconv.Itoa(position), record.text)
			if inputErr != nil {
				if err := manager.quarantine(ctx, index, record, embedding.Failf(embedding.CodeInvalidInput, inputErr, "indexed document text of %d bytes is not a valid embedding input", len(record.text))); err != nil {
					return err
				}
				continue
			}
			batch = append(batch, record)
			inputs = append(inputs, input)
		}
		if len(batch) == 0 {
			continue
		}
		if pass.consecutive >= semanticOutageBatches {
			if !pass.unreachable {
				proven, err := manager.probeLiveness(ctx, index, pass)
				if err != nil {
					return err
				}
				pass.unreachable = !proven
			}
			if pass.unreachable {
				pass.pending += len(batch)
				continue
			}
			pass.settled()
		}
		vectors, invalid, embedErr := manager.embed(ctx, semanticObservationModel(index.Descriptor.ModelID), index.Provider, index.Specification, inputs)
		if embedErr != nil {
			if ctx.Err() != nil {
				return embedErr
			}
			if code, ok := embedding.CodeOf(embedErr); !ok || code != embedding.CodeInvalidInput {
				if ok && code == embedding.CodeUnavailable {
					pass.deferBatch(providerDeferral{err: embedErr}, batch)
					continue
				}
				if len(batch) > 1 {
					// Isolating a batch decides which record is at fault, and a
					// pass may not reach a verdict about a record before the
					// provider has answered: on a dead provider every singleton
					// fails, which says nothing. The batch waits until something
					// in this pass succeeds, so the records behind it are still
					// reached and can supply that evidence.
					pass.consecutive++
					pass.isolateErr = cmp.Or(pass.isolateErr, error(providerDeferral{err: embedErr}))
					pass.isolate = append(pass.isolate, batch)
					continue
				}
				pass.refuse(providerDeferral{err: embedErr}, batch[0])
				continue
			}
			pass.settled()
			if len(batch) > 1 {
				for _, record := range batch {
					if err := manager.embedDirty(ctx, index, fingerprint, []sourceRecord{record}, pass); err != nil {
						return err
					}
				}
				continue
			}
			if err := manager.quarantine(ctx, index, batch[0], embedErr); err != nil {
				return err
			}
			continue
		}
		pass.settled()
		pass.succeeded = true
		stored := make([]sourceRecord, 0, len(batch))
		storedVectors := make([]embedding.Vector, 0, len(vectors))
		for position, record := range batch {
			if cause, rejected := invalid[position]; rejected {
				if err := manager.quarantine(ctx, index, record, cause); err != nil {
					return err
				}
				continue
			}
			stored = append(stored, record)
			storedVectors = append(storedVectors, vectors[position])
		}
		if len(stored) == 0 {
			continue
		}
		if err := manager.storeBatch(ctx, index, fingerprint, stored, storedVectors); err != nil {
			return semanticWriteError(err, "P9_SEMANTIC_REFRESH: vector storage failed")
		}
	}
	return nil
}

// strikeRefusals charges one strike to each record the provider refused alone
// for an unclassified reason. Isolation happens inside the pass's existing call
// budget, so a provider that is down is still contacted no more often than
// before and never causes a strike.
func (manager *Manager) strikeRefusals(ctx context.Context, index Index, pass *embedPass) error {
	refused := pass.refused
	pass.refused = nil
	if len(refused) == 0 {
		return nil
	}
	proven, err := manager.proveLiveness(ctx, index, pass)
	if err != nil {
		return err
	}
	if pass.exhausted {
		manager.clearLivenessCandidates(index)
	}
	if !proven {
		return nil
	}
	for _, record := range refused {
		if err := manager.recordAmbiguousRefusal(ctx, index, record); err != nil {
			return err
		}
	}
	return nil
}

// proveLiveness re-embeds documents this index already stored until one of
// them answers. Only a provider call that succeeds here can turn a refusal into
// a strike, so an outage can never spend a strike a healthy pass earned
// earlier. A candidate that fails is spent, so later passes skip it, and the
// candidate that answers becomes the next pass's first choice, so a document
// the provider has stopped accepting cannot pin the probe. Results are
// discarded: the records are already stored and unchanged. A pass that
// already succeeded or probed is answered without a call; otherwise it runs
// probeLiveness.
func (manager *Manager) proveLiveness(ctx context.Context, index Index, pass *embedPass) (bool, error) {
	if pass.succeeded || pass.probed {
		return pass.succeeded, nil
	}
	return manager.probeLiveness(ctx, index, pass)
}

// probeLiveness runs a fresh liveness probe, whatever succeeded before it,
// loading candidates first when the pass has none. It reports
// whether a candidate answered, which also marks the pass succeeded; an error
// loading candidates is returned.
func (manager *Manager) probeLiveness(ctx context.Context, index Index, pass *embedPass) (bool, error) {
	if !pass.hasLiveness() {
		candidates, err := manager.livenessCandidates(ctx, index, pass.table)
		if err != nil {
			return false, err
		}
		pass.adoptLiveness(candidates)
	}
	pass.probed = true
	for _, candidate := range pass.livenessSet() {
		input, inputErr := embedding.NewDocumentInput("source-0", candidate.text)
		if inputErr != nil {
			continue
		}
		if _, _, err := manager.embed(ctx, semanticObservationModel(index.Descriptor.ModelID), index.Provider, index.Specification, []embedding.Input{input}); err != nil {
			if ctx.Err() != nil {
				return false, nil
			}
			manager.spendLivenessCandidate(index, candidate.key)
			continue
		}
		pass.succeeded = true
		return true, nil
	}
	return false, nil
}

func (manager *Manager) recordAmbiguousRefusal(ctx context.Context, index Index, record sourceRecord) error {
	if !manager.tracksStrikes(index) {
		return nil
	}
	strikes := manager.quote("ambiguous_strikes")
	reached := strikes + "+1>=" + strconv.Itoa(semanticAmbiguousStrikeBound)
	now := time.Now().UTC().UnixMicro()
	if record.updatedAt == semanticUnobserved {
		columns := ""
		values := ""
		arguments := []any{record.key, []byte{}, hex.EncodeToString(index.SpaceFingerprint[:]), now}
		for position, column := range index.Descriptor.Identity {
			columns += "," + manager.quote(column.Name)
			arguments = append(arguments, record.identity[position])
			values += "," + manager.placeholder(len(arguments))
		}
		statement := "INSERT INTO " + manager.hidden(index, "_state") +
			" (" + manager.quote("record_key") + "," + manager.quote("source_hash") + "," + manager.quote("space_fingerprint") + "," +
			manager.quote("status") + "," + manager.quote("attempt_count") + "," + manager.quote("error_code") + "," + manager.quote("updated_at") + columns + "," + strikes + ")" +
			" VALUES (" + manager.placeholder(1) + "," + manager.placeholder(2) + "," + manager.placeholder(3) + ",'pending',0,NULL," + manager.placeholder(4) + values + ",1)" +
			" ON CONFLICT(" + manager.quote("record_key") + ") DO NOTHING"
		observeexec.RecordStatement(ctx)
		if err := manager.execStateWrite(ctx, statement, arguments...); err != nil {
			return semanticWriteError(err, "P9_SEMANTIC_REFRESH: strike accounting failed")
		}
		return nil
	}
	statement := "UPDATE " + manager.hidden(index, "_state") +
		" SET " + strikes + "=" + strikes + "+1," +
		manager.quote("status") + "=CASE WHEN " + reached + " THEN 'failed' ELSE " + manager.quote("status") + " END," +
		manager.quote("error_code") + "=CASE WHEN " + reached + " THEN " + manager.placeholder(1) + " ELSE " + manager.quote("error_code") + " END," +
		manager.quote("attempt_count") + "=CASE WHEN " + reached + " THEN " + manager.quote("attempt_count") + "+1 ELSE " + manager.quote("attempt_count") + " END," +
		manager.quote("updated_at") + "=" + manager.placeholder(2) +
		" WHERE " + manager.quote("record_key") + "=" + manager.placeholder(3) +
		" AND " + manager.quote("updated_at") + "=" + manager.placeholder(4)
	observeexec.RecordStatement(ctx)
	if err := manager.execStateWrite(ctx, statement, semanticUnclassifiedRefusalCode, now, record.key, record.updatedAt); err != nil {
		return semanticWriteError(err, "P9_SEMANTIC_REFRESH: strike accounting failed")
	}
	return nil
}

type providerDeferral struct{ err error }

func (deferral providerDeferral) Error() string { return deferral.err.Error() }

func (deferral providerDeferral) Unwrap() error { return deferral.err }

func ProviderDeferred(err error) bool {
	var deferral providerDeferral
	return errors.As(err, &deferral)
}

// quarantine parks one record no provider call can settle. Its stored hash and
// its vector are left alone, so it keeps ranking on whatever it was last
// embedded with, and only the closed failure code is recorded — never the
// provider's own message. A quarantined record is invisible to the stale probe:
// it is retried when a write marks it again, or when a reconcile compares its
// document against the stored hash. Nothing re-probes it on its own, so a
// document the provider will never accept cannot spend the budget twice.
func (manager *Manager) quarantine(ctx context.Context, index Index, record sourceRecord, cause error) error {
	code := string(embedding.CodeProvider)
	if value, ok := embedding.CodeOf(cause); ok {
		code = string(value)
	}
	if record.updatedAt == semanticUnobserved {
		columns := ""
		values := ""
		arguments := []any{record.key, []byte{}, hex.EncodeToString(index.SpaceFingerprint[:]), code, time.Now().UTC().UnixMicro()}
		for position, column := range index.Descriptor.Identity {
			columns += "," + manager.quote(column.Name)
			arguments = append(arguments, record.identity[position])
			values += "," + manager.placeholder(len(arguments))
		}
		statement := "INSERT INTO " + manager.hidden(index, "_state") +
			" (" + manager.quote("record_key") + "," + manager.quote("source_hash") + "," + manager.quote("space_fingerprint") + "," +
			manager.quote("status") + "," + manager.quote("attempt_count") + "," + manager.quote("error_code") + "," + manager.quote("updated_at") + columns + ")" +
			" VALUES (" + manager.placeholder(1) + "," + manager.placeholder(2) + "," + manager.placeholder(3) + ",'failed',1," + manager.placeholder(4) + "," + manager.placeholder(5) + values + ")" +
			" ON CONFLICT(" + manager.quote("record_key") + ") DO NOTHING"
		observeexec.RecordStatement(ctx)
		if err := manager.execStateWrite(ctx, statement, arguments...); err != nil {
			return semanticWriteError(err, "P9_SEMANTIC_REFRESH: quarantine failed")
		}
		return nil
	}
	statement := "UPDATE " + manager.hidden(index, "_state") +
		" SET " + manager.quote("status") + "='failed'," + manager.quote("error_code") + "=" + manager.placeholder(1) + "," +
		manager.quote("attempt_count") + "=" + manager.quote("attempt_count") + "+1," +
		manager.quote("updated_at") + "=" + manager.placeholder(2) +
		" WHERE " + manager.quote("record_key") + "=" + manager.placeholder(3) +
		" AND " + manager.quote("updated_at") + "=" + manager.placeholder(4)
	observeexec.RecordStatement(ctx)
	if err := manager.execStateWrite(ctx, statement, code, time.Now().UTC().UnixMicro(), record.key, record.updatedAt); err != nil {
		return semanticWriteError(err, "P9_SEMANTIC_REFRESH: quarantine failed")
	}
	return nil
}

func (manager *Manager) markReady(ctx context.Context, index Index, records []observedRecord) error {
	for offset := 0; offset < len(records); offset += semanticKeyChunk {
		end := offset + semanticKeyChunk
		if end > len(records) {
			end = len(records)
		}
		arguments := make([]any, 0, 2*(end-offset)+1)
		arguments = append(arguments, time.Now().UTC().UnixMicro())
		marks := make([]string, 0, end-offset)
		for _, record := range records[offset:end] {
			arguments = append(arguments, record.key, record.updatedAt)
			marks = append(marks, "("+manager.quote("record_key")+"="+manager.placeholder(len(arguments)-1)+
				" AND "+manager.quote("updated_at")+"="+manager.placeholder(len(arguments))+")")
		}
		if len(marks) == 0 {
			continue
		}
		statement := "UPDATE " + manager.hidden(index, "_state") +
			" SET " + manager.quote("status") + "='ready'," + manager.quote("error_code") + "=NULL," + manager.quote("updated_at") + "=" + manager.placeholder(1) +
			" WHERE " + strings.Join(marks, " OR ")
		observeexec.RecordStatement(ctx)
		if err := manager.execStateWrite(ctx, statement, arguments...); err != nil {
			return err
		}
	}
	return nil
}

type sourceProjection struct {
	selected  []ir.FieldID
	positions map[ir.FieldID]int
	columns   map[ir.FieldID]physical.PhysicalColumn
	order     []string
}

func (manager *Manager) projection(table physical.PhysicalTable, index Index) (sourceProjection, error) {
	columns := make(map[ir.FieldID]physical.PhysicalColumn, len(table.Columns))
	for _, column := range table.Columns {
		columns[column.ID] = column
	}
	result := sourceProjection{positions: make(map[ir.FieldID]int), columns: columns}
	appendField := func(field ir.FieldID) error {
		if _, exists := result.positions[field]; exists {
			return nil
		}
		if _, exists := columns[field]; !exists {
			return fmt.Errorf("field is absent")
		}
		result.positions[field] = len(result.selected)
		result.selected = append(result.selected, field)
		return nil
	}
	for _, field := range table.PrimaryKey.Columns {
		if err := appendField(field); err != nil {
			return sourceProjection{}, err
		}
	}
	for _, field := range index.Descriptor.Fields {
		if err := appendField(field); err != nil {
			return sourceProjection{}, err
		}
	}
	result.order = make([]string, len(table.PrimaryKey.Columns))
	for position, field := range table.PrimaryKey.Columns {
		result.order[position] = manager.quote(columns[field].Name)
	}
	return result, nil
}

func (manager *Manager) projectionList(projection sourceProjection, prefix string) string {
	names := make([]string, len(projection.selected))
	for position, field := range projection.selected {
		column := projection.columns[field]
		names[position] = prefix + manager.quote(column.Name)
	}
	return strings.Join(names, ",")
}

func (manager *Manager) scanSourcePage(ctx context.Context, table physical.PhysicalTable, index Index, after []any, limit int) ([]sourceRecord, error) {
	projection, err := manager.projection(table, index)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > semanticReconcilePage || len(after) != 0 && len(after) != len(projection.order) {
		return nil, fmt.Errorf("semantic source page is invalid")
	}
	query := "SELECT " + manager.projectionList(projection, "") + " FROM " + manager.table(table.Name)
	arguments := make([]any, 0, len(after))
	if len(after) != 0 {
		marks := make([]string, len(after))
		for position, value := range after {
			marks[position] = manager.placeholder(position + 1)
			arguments = append(arguments, value)
		}
		if len(projection.order) == 1 {
			query += " WHERE " + projection.order[0] + ">" + marks[0]
		} else {
			query += " WHERE (" + strings.Join(projection.order, ",") + ")>(" + strings.Join(marks, ",") + ")"
		}
	}
	query += " ORDER BY " + strings.Join(projection.order, ",") + " LIMIT " + strconv.Itoa(limit)
	return manager.decodeSources(ctx, table, index, projection, query, arguments...)
}

func (manager *Manager) scanStatesForSources(ctx context.Context, index Index, records []sourceRecord) (map[string]stateRecord, error) {
	result := make(map[string]stateRecord, len(records))
	for offset := 0; offset < len(records); offset += semanticKeyChunk {
		end := offset + semanticKeyChunk
		if end > len(records) {
			end = len(records)
		}
		marks := make([]string, 0, end-offset)
		arguments := make([]any, 0, end-offset)
		for position, record := range records[offset:end] {
			marks = append(marks, manager.placeholder(position+1))
			arguments = append(arguments, record.key)
		}
		query := "SELECT " + manager.quote("record_key") + "," + manager.quote("space_fingerprint") + "," + manager.quote("status") + "," + manager.quote("updated_at") + "," + manager.quote("source_hash") +
			" FROM " + manager.hidden(index, "_state") + " WHERE " + manager.quote("record_key") + " IN (" + strings.Join(marks, ",") + ")"
		observeexec.RecordStatement(ctx)
		rows, err := manager.database.QueryxContext(ctx, query, arguments...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var key, fingerprint, status string
			var hash []byte
			var updatedAt int64
			if err := rows.Scan(&key, &fingerprint, &status, &updatedAt, &hash); err != nil {
				_ = rows.Close()
				return nil, err
			}
			result[key] = stateRecord{hash: append([]byte(nil), hash...), fingerprint: fingerprint, status: status, updatedAt: updatedAt}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}
	return result, nil
}

// scanOwners reads exactly the marked records' owner rows. The join predicate
// is the owner's own primary key, mirrored onto the shadow state table when the
// record was last stored, so the stale partial index drives the read and the
// owner table is only ever touched by identity.
func (manager *Manager) scanOwners(ctx context.Context, table physical.PhysicalTable, index Index, stale []staleRecord) (map[string]sourceRecord, error) {
	projection, err := manager.projection(table, index)
	if err != nil {
		return nil, err
	}
	if len(index.Descriptor.Identity) != len(table.PrimaryKey.Columns) {
		return nil, fmt.Errorf("identity width does not match the owner primary key")
	}
	joins := make([]string, len(index.Descriptor.Identity))
	for position, column := range index.Descriptor.Identity {
		joins[position] = "golem_so." + manager.quote(column.Name) + "=golem_ss." + manager.quote(column.Name)
	}
	result := make(map[string]sourceRecord, len(stale))
	for offset := 0; offset < len(stale); offset += semanticKeyChunk {
		end := offset + semanticKeyChunk
		if end > len(stale) {
			end = len(stale)
		}
		arguments := make([]any, 0, end-offset)
		marks := make([]string, 0, end-offset)
		for position, record := range stale[offset:end] {
			marks = append(marks, manager.placeholder(position+1))
			arguments = append(arguments, record.key)
		}
		query := "SELECT " + manager.projectionList(projection, "golem_so.") +
			" FROM " + manager.table(table.Name) + " AS golem_so" +
			" JOIN " + manager.hidden(index, "_state") + " AS golem_ss ON " + strings.Join(joins, " AND ") +
			" WHERE golem_ss." + manager.quote("record_key") + " IN (" + strings.Join(marks, ",") + ")"
		records, decodeErr := manager.decodeSources(ctx, table, index, projection, query, arguments...)
		if decodeErr != nil {
			return nil, decodeErr
		}
		for _, record := range records {
			result[record.key] = record
		}
	}
	return result, nil
}

func (manager *Manager) decodeSources(ctx context.Context, table physical.PhysicalTable, index Index, projection sourceProjection, query string, arguments ...any) ([]sourceRecord, error) {
	observeexec.RecordStatement(ctx)
	rows, err := manager.database.QueryxContext(ctx, query, arguments...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]sourceRecord, 0)
	for rows.Next() {
		values := make([]any, len(projection.selected))
		destinations := make([]any, len(projection.selected))
		for position := range values {
			destinations[position] = &values[position]
		}
		if err := rows.Scan(destinations...); err != nil {
			return nil, err
		}
		keys := make([]any, len(table.PrimaryKey.Columns))
		for position, field := range table.PrimaryKey.Columns {
			keys[position] = values[projection.positions[field]]
		}
		key, err := semantickey.Encode(keys)
		if err != nil {
			return nil, err
		}
		var canonical strings.Builder
		canonical.WriteString(semanticEmbeddingContract)
		var document strings.Builder
		for _, field := range index.Descriptor.Fields {
			text, present, err := semanticText(values[projection.positions[field]])
			if err != nil {
				return nil, err
			}
			fmt.Fprintf(&canonical, "\x00%s\x00%t\x00%d:", field, present, len(text))
			canonical.WriteString(text)
			if present {
				if document.Len() != 0 {
					document.WriteByte('\n')
				}
				document.WriteString(text)
			}
		}
		if document.Len() == 0 {
			document.WriteByte(' ')
		}
		result = append(result, sourceRecord{key: key, text: document.String(), hash: sha256.Sum256([]byte(canonical.String())), identity: keys})
	}
	return result, rows.Err()
}

// scanStale claims one page of marked records. A quarantined record is not part
// of that page, and the leading term is the partial stale index's own predicate
// so excluding it still reads through that index. The drain chains a successor
// whenever anything remains stale, so a record the provider refuses would
// otherwise be probed, refused, and chained again for as long as the deployment
// lives.
//
// source_hash is projected last on purpose. A record that has been marked but
// never embedded stores an empty hash, and the embedded SQLite driver zeroes
// every column scanned after an empty blob, which would silently hand the pass
// an updated_at of 0 and a guard that can never match.
func (manager *Manager) scanStale(ctx context.Context, index Index, limit int) ([]staleRecord, error) {
	query := "SELECT " + manager.quote("record_key") + "," + manager.quote("space_fingerprint") + "," + manager.quote("updated_at") + "," + manager.quote("source_hash") +
		" FROM " + manager.hidden(index, "_state") +
		" WHERE " + manager.quote("status") + "<>'ready' AND " + manager.quote("status") + "<>'failed'" +
		" ORDER BY " + manager.quote("record_key") + " LIMIT " + strconv.Itoa(limit)
	observeexec.RecordStatement(ctx)
	rows, err := manager.database.QueryxContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]staleRecord, 0, limit)
	for rows.Next() {
		var record staleRecord
		var hash []byte
		if err := rows.Scan(&record.key, &record.fingerprint, &record.updatedAt, &hash); err != nil {
			return nil, err
		}
		record.hash = append([]byte(nil), hash...)
		result = append(result, record)
	}
	return result, rows.Err()
}

// scanStatePage projects source_hash last for the reason scanStale does.
func (manager *Manager) scanStatePage(ctx context.Context, index Index, after string, limit int) ([]keyedStateRecord, error) {
	if limit <= 0 || limit > semanticReconcilePage {
		return nil, fmt.Errorf("semantic state page is invalid")
	}
	query := "SELECT " + manager.quote("record_key") + "," + manager.quote("space_fingerprint") + "," + manager.quote("status") + "," + manager.quote("updated_at") + "," + manager.quote("source_hash") + " FROM " + manager.hidden(index, "_state")
	arguments := []any(nil)
	if after != "" {
		query += " WHERE " + manager.quote("record_key") + ">" + manager.placeholder(1)
		arguments = append(arguments, after)
	}
	query += " ORDER BY " + manager.quote("record_key") + " LIMIT " + strconv.Itoa(limit)
	observeexec.RecordStatement(ctx)
	rows, err := manager.database.QueryxContext(ctx, query, arguments...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]keyedStateRecord, 0, limit)
	for rows.Next() {
		var key, fingerprint, status string
		var hash []byte
		var updatedAt int64
		if err := rows.Scan(&key, &fingerprint, &status, &updatedAt, &hash); err != nil {
			return nil, err
		}
		result = append(result, keyedStateRecord{key: key, stateRecord: stateRecord{hash: append([]byte(nil), hash...), fingerprint: fingerprint, status: status, updatedAt: updatedAt}})
	}
	return result, rows.Err()
}

func (manager *Manager) storeBatch(ctx context.Context, index Index, fingerprint string, records []sourceRecord, vectors []embedding.Vector) error {
	if len(records) != len(vectors) {
		return fmt.Errorf("semantic record and vector counts differ")
	}
	transaction, release, err := manager.beginStateWrite(ctx)
	if err != nil {
		return err
	}
	defer release()
	if err := manager.requireGeneration(ctx, transaction); err != nil {
		return err
	}
	width := len(index.Descriptor.Identity)
	chunk := semanticMarkBinds / (width + 6)
	if chunk < 1 {
		return fmt.Errorf("P9_SEMANTIC_REFRESH: identity is too wide to store")
	}
	for offset := 0; offset < len(records); offset += chunk {
		end := offset + chunk
		if end > len(records) {
			end = len(records)
		}
		if err := manager.storeChunk(ctx, transaction, index, fingerprint, records[offset:end], vectors[offset:end]); err != nil {
			return err
		}
	}
	return transaction.Commit()
}

func (manager *Manager) storeChunk(ctx context.Context, transaction *sqlx.Tx, index Index, fingerprint string, records []sourceRecord, vectors []embedding.Vector) error {
	observed := make([]sourceRecord, 0, len(records))
	unobserved := make([]sourceRecord, 0, len(records))
	for _, record := range records {
		if len(record.identity) != len(index.Descriptor.Identity) {
			return fmt.Errorf("P9_SEMANTIC_REFRESH: identity width does not match the shadow contract")
		}
		if record.updatedAt == semanticUnobserved {
			unobserved = append(unobserved, record)
		} else {
			observed = append(observed, record)
		}
	}
	accepted := make(map[string]struct{}, len(records))
	now := time.Now().UTC().UnixMicro()
	if len(observed) != 0 {
		statement, arguments := manager.updateObservedState(index, fingerprint, now, observed)
		if err := collectStoredKeys(ctx, transaction, accepted, statement, arguments); err != nil {
			return err
		}
	}
	if len(unobserved) != 0 {
		statement, arguments := manager.insertUnobservedState(index, fingerprint, now, unobserved)
		if err := collectStoredKeys(ctx, transaction, accepted, statement, arguments); err != nil {
			return err
		}
	}
	keys := make([]string, 0, len(accepted))
	values := make([]any, 0, len(accepted)*2)
	vectorTuples := make([]string, 0, len(accepted))
	for position, record := range records {
		if _, ok := accepted[record.key]; !ok {
			continue
		}
		encoded, err := manager.vectorValue(vectors[position])
		if err != nil {
			return err
		}
		keys = append(keys, record.key)
		values = append(values, record.key, encoded)
		first := manager.placeholder(len(values) - 1)
		second := manager.placeholder(len(values))
		if manager.provider == ir.PostgreSQL {
			second += "::vector"
		}
		vectorTuples = append(vectorTuples, "("+first+","+second+")")
	}
	if len(keys) == 0 {
		return nil
	}
	vectorTable := manager.hidden(index, "_vec")
	observeexec.RecordStatement(ctx)
	_, err := transaction.ExecContext(ctx, "INSERT INTO "+vectorTable+" (record_key,embedding) VALUES "+strings.Join(vectorTuples, ",")+" ON CONFLICT(record_key) DO UPDATE SET embedding=excluded.embedding", values...)
	return err
}

// Previously observed state can only be updated. An upsert could recreate it
// after retirement, deletion or a physical rebuild removed the original row.
func (manager *Manager) updateObservedState(index Index, fingerprint string, now int64, records []sourceRecord) (string, []any) {
	state := manager.hidden(index, "_state")
	arguments := make([]any, 0, len(records)*3+2)
	tuples := make([]string, 0, len(records))
	for _, record := range records {
		first := len(arguments) + 1
		arguments = append(arguments, record.key, record.hash[:], record.updatedAt)
		key, hash, observed := manager.placeholder(first), manager.placeholder(first+1), manager.placeholder(first+2)
		if manager.provider == ir.PostgreSQL {
			key += "::text"
			hash += "::bytea"
			observed += "::bigint"
		}
		tuples = append(tuples, "("+key+","+hash+","+observed+")")
	}
	arguments = append(arguments, fingerprint, now)
	statement := "WITH incoming(matched_key,new_hash,observed_at) AS (VALUES " + strings.Join(tuples, ",") + ") UPDATE " + state +
		" AS stored SET source_hash=incoming.new_hash,space_fingerprint=" + manager.placeholder(len(arguments)-1) +
		",status='ready',attempt_count=stored.attempt_count+1,error_code=NULL,updated_at=" + manager.placeholder(len(arguments))
	if manager.tracksStrikes(index) {
		statement += ",ambiguous_strikes=0"
	}
	return statement + " FROM incoming WHERE stored.record_key=incoming.matched_key AND stored.updated_at=incoming.observed_at RETURNING record_key", arguments
}

func (manager *Manager) insertUnobservedState(index Index, fingerprint string, now int64, records []sourceRecord) (string, []any) {
	columns := []string{"record_key", "source_hash", "space_fingerprint", "status", "attempt_count", "error_code", "updated_at"}
	for _, column := range index.Descriptor.Identity {
		columns = append(columns, manager.quote(column.Name))
	}
	var arguments []any
	bind := func(value any) string {
		arguments = append(arguments, value)
		return manager.placeholder(len(arguments))
	}
	tuples := make([]string, 0, len(records))
	for _, record := range records {
		row := []string{bind(record.key), bind(record.hash[:]), bind(fingerprint), "'ready'", "1", "NULL", bind(now)}
		for _, value := range record.identity {
			row = append(row, bind(value))
		}
		tuples = append(tuples, "("+strings.Join(row, ",")+")")
	}
	return "INSERT INTO " + manager.hidden(index, "_state") + " (" + strings.Join(columns, ",") + ") VALUES " + strings.Join(tuples, ",") +
		" ON CONFLICT(record_key) DO NOTHING RETURNING record_key", arguments
}

func collectStoredKeys(ctx context.Context, transaction *sqlx.Tx, accepted map[string]struct{}, statement string, arguments []any) error {
	observeexec.RecordStatement(ctx)
	rows, err := transaction.QueryxContext(ctx, statement, arguments...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return err
		}
		accepted[key] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return rows.Close()
}

func (manager *Manager) deleteRecords(ctx context.Context, index Index, records []observedRecord) error {
	if len(records) == 0 {
		return nil
	}
	transaction, release, err := manager.beginStateWrite(ctx)
	if err != nil {
		return err
	}
	defer release()
	if err := manager.requireGeneration(ctx, transaction); err != nil {
		return err
	}
	for offset := 0; offset < len(records); offset += semanticKeyChunk {
		end := offset + semanticKeyChunk
		if end > len(records) {
			end = len(records)
		}
		arguments := make([]any, 0, (end-offset)*2)
		predicates := make([]string, 0, end-offset)
		for _, record := range records[offset:end] {
			arguments = append(arguments, record.key, record.updatedAt)
			predicates = append(predicates, "("+manager.quote("record_key")+"="+manager.placeholder(len(arguments)-1)+" AND "+manager.quote("updated_at")+"="+manager.placeholder(len(arguments))+")")
		}
		observeexec.RecordStatement(ctx)
		rows, err := transaction.QueryxContext(ctx, "DELETE FROM "+manager.hidden(index, "_state")+" WHERE "+strings.Join(predicates, " OR ")+" RETURNING "+manager.quote("record_key"), arguments...)
		if err != nil {
			return err
		}
		keys := make([]string, 0, end-offset)
		for rows.Next() {
			var key string
			if err := rows.Scan(&key); err != nil {
				_ = rows.Close()
				return err
			}
			keys = append(keys, key)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if len(keys) == 0 {
			continue
		}
		marks := make([]string, len(keys))
		keyArguments := make([]any, len(keys))
		for position, key := range keys {
			marks[position] = manager.placeholder(position + 1)
			keyArguments[position] = key
		}
		observeexec.RecordStatement(ctx)
		if _, err := transaction.ExecContext(ctx, "DELETE FROM "+manager.hidden(index, "_vec")+" WHERE "+manager.quote("record_key")+" IN ("+strings.Join(marks, ",")+")", keyArguments...); err != nil {
			return err
		}
	}
	return transaction.Commit()
}

func (manager *Manager) vectorValue(vector embedding.Vector) (any, error) {
	if manager.provider == ir.SQLite {
		return sqlitevec.Serialize(vector.Values(), vector.Dimensions())
	}
	values := vector.Values()
	if err := sqlitevec.ValidateVector(values, vector.Dimensions()); err != nil {
		return nil, err
	}
	parts := make([]string, len(values))
	for index, value := range values {
		parts[index] = strconv.FormatFloat(float64(value), 'g', -1, 32)
	}
	return "[" + strings.Join(parts, ",") + "]", nil
}

func (manager *Manager) quote(name physical.PhysicalName) string {
	return `"` + strings.ReplaceAll(string(name), `"`, `""`) + `"`
}
func (manager *Manager) table(name physical.PhysicalName) string {
	if manager.provider == ir.PostgreSQL {
		return manager.quote(manager.schema.Namespace.Name) + "." + manager.quote(name)
	}
	return manager.quote(name)
}
func (manager *Manager) hidden(index Index, suffix string) string {
	return manager.table(physical.PhysicalName(string(index.Descriptor.Storage) + suffix))
}

func semanticOwnerTable(schema physical.PhysicalSchema, model ir.ModelID) (physical.PhysicalTable, bool) {
	for _, table := range schema.Tables {
		if table.ID == model {
			return table, true
		}
	}
	return physical.PhysicalTable{}, false
}

func semanticText(value any) (string, bool, error) {
	switch typed := value.(type) {
	case nil:
		return "", false, nil
	case string:
		return typed, true, nil
	case []byte:
		return string(typed), true, nil
	default:
		return "", false, fmt.Errorf("semantic source value is not text")
	}
}

func equalBytes(left, right []byte) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

// errProviderTimeout is the closed cause of a provider call that timed out on
// its own. It is not context.DeadlineExceeded, so the caller's request is not
// taken to have expired; only the semantic observation reads it.
var errProviderTimeout = errors.New("embedding provider timed out")

// callEmbeddingProvider embeds inputs with provider. A failure or panic is
// returned closed, carrying only its embedding code, and errProviderTimeout
// for a provider that timed out.
func callEmbeddingProvider(ctx context.Context, provider embedding.Provider, inputs []embedding.Input) (vectors []embedding.Vector, err error) {
	defer func() {
		if recover() != nil {
			vectors = nil
			err = fmt.Errorf("embedding provider panicked")
		}
	}()
	vectors, err = provider.Embed(ctx, inputs)
	if err != nil {
		// Provider implementations are private application infrastructure. Their
		// errors may contain credentials, request bodies, model names, or remote
		// payloads, so even embedding.Error.Unwrap must see only this closed cause.
		code := embedding.CodeProvider
		if classified, ok := embedding.CodeOf(err); ok {
			code = classified
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, embedding.NewError(code, errProviderTimeout)
		}
		return nil, embedding.NewError(code, fmt.Errorf("embedding provider failed"))
	}
	return vectors, nil
}

func (manager *Manager) embed(ctx context.Context, model golem.ModelID, provider embedding.Provider, specification embedding.Specification, inputs []embedding.Input) ([]embedding.Vector, map[int]error, error) {
	_, span := observeexec.BeginChild(ctx, model, observe.KindSemantic, observe.OperationSemanticProvider, observe.PhaseAttempt)
	span.SetAggregateCount(int64(len(inputs)))
	vectors, err := callEmbeddingProvider(ctx, provider, inputs)
	var invalid map[int]error
	if err == nil {
		invalid, err = validateEmbeddingResult(specification, inputs, vectors)
	}
	if err != nil {
		code := embedding.CodeProvider
		if classified, ok := embedding.CodeOf(err); ok {
			code = classified
		}
		err = embedding.Failf(code, err, "embedding provider did not return a valid result for a batch of %d inputs", len(inputs))
	}
	finishSemanticObservation(span, err)
	return vectors, invalid, err
}

func validateEmbeddingResult(specification embedding.Specification, inputs []embedding.Input, vectors []embedding.Vector) (map[int]error, error) {
	if len(vectors) != len(inputs) {
		return nil, embedding.ValidateResult(specification, inputs, vectors)
	}
	invalid := map[int]error{}
	validInputs := make([]embedding.Input, 0, len(inputs))
	validVectors := make([]embedding.Vector, 0, len(vectors))
	for position, vector := range vectors {
		if vector.Dimensions() == specification.Dimensions() {
			if err := sqlitevec.ValidateVector(vector.Values(), vector.Dimensions()); err != nil {
				invalid[position] = embedding.Failf(embedding.CodeProvider, err, "SEMANTIC_VECTOR_INVALID: embedding provider returned a vector whose Euclidean norm is outside [%g, %g]", sqlitevec.MinimumNorm, sqlitevec.MaximumNorm)
				continue
			}
		}
		validInputs = append(validInputs, inputs[position])
		validVectors = append(validVectors, vector)
	}
	if len(validInputs) == 0 {
		return invalid, specification.Validate()
	}
	return invalid, embedding.ValidateResult(specification, validInputs, validVectors)
}

func semanticObservationModel(model ir.ModelID) golem.ModelID {
	var result golem.ModelID
	decoded, err := hex.DecodeString(string(model))
	if err == nil && len(decoded) == len(result) {
		copy(result[:], decoded)
	}
	return result
}

func finishSemanticObservation(span *observeexec.Span, err error) {
	outcome, reason := observe.OutcomeSuccess, observe.ReasonNone
	if err != nil {
		outcome, reason = observe.OutcomeFailure, observe.ReasonProvider
		if errors.Is(err, ErrStaleGeneration) {
			outcome, reason = observe.OutcomeRefused, observe.ReasonMigrationHistory
		} else if errors.Is(err, context.Canceled) {
			outcome, reason = observe.OutcomeCancelled, observe.ReasonNone
		} else if errors.Is(err, context.DeadlineExceeded) {
			outcome, reason = observe.OutcomeCancelled, observe.ReasonTimeout
		} else if errors.Is(err, errProviderTimeout) {
			reason = observe.ReasonTimeout
		} else if code, ok := embedding.CodeOf(err); ok && code == embedding.CodeInvalidInput {
			outcome, reason = observe.OutcomeRefused, observe.ReasonInvalidInput
		}
	}
	observeexec.Finish(span, outcome, reason)
}
