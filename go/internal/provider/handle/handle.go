// Package handle owns the sealed, provider-verified database state used by the
// public provider packages. It is internal so applications cannot construct or
// classify provider handles through this implementation boundary.
package handle

import (
	"errors"
	"sort"
	"sync"
	"time"

	"github.com/eleven-am/golem/go/golem"
	"github.com/eleven-am/golem/go/observe"
	"github.com/jmoiron/sqlx"
)

type Code string

const (
	CodeConfig            Code = "PROVIDER_CONFIG"
	CodeOpen              Code = "PROVIDER_OPEN"
	CodeClose             Code = "PROVIDER_CLOSE"
	CodeMaintenance       Code = "PROVIDER_MAINTENANCE"
	CodeSnapshotPublished Code = "PROVIDER_SNAPSHOT_PUBLISHED"
	CodeRestorePublished  Code = "PROVIDER_RESTORE_PUBLISHED"
)

type providerError struct {
	code    Code
	message string
	cause   error
}

func Failure(code Code, message string) error {
	return &providerError{code: code, message: message}
}

func FailureWithCause(code Code, message string, cause error) error {
	return &providerError{code: code, message: message, cause: cause}
}

func (failure *providerError) Error() string {
	if failure == nil {
		return "provider operation failed"
	}
	if failure.cause != nil {
		return failure.message + ": " + failure.cause.Error()
	}
	return failure.message
}

func (failure *providerError) Unwrap() error {
	if failure == nil {
		return nil
	}
	return failure.cause
}

func CodeOf(err error) (Code, bool) {
	var classified *providerError
	if !errors.As(err, &classified) {
		return "", false
	}
	return classified.code, classified.code == CodeConfig || classified.code == CodeOpen || classified.code == CodeClose || classified.code == CodeMaintenance || classified.code == CodeSnapshotPublished || classified.code == CodeRestorePublished
}

type Version struct {
	Major uint32
	Minor uint32
	Patch uint32
}

type Capabilities struct {
	provider golem.Provider
	version  Version
	features []string
}

func (value Capabilities) Provider() golem.Provider { return value.provider }
func (value Capabilities) ServerVersion() Version   { return value.version }
func (value Capabilities) Features() []string       { return append([]string(nil), value.features...) }

type PoolStatus struct {
	maximumOpen               int
	maximumIdle               int
	connectionMaximumLifetime time.Duration
	connectionMaximumIdleTime time.Duration
}

func (value PoolStatus) MaximumOpen() int { return value.maximumOpen }
func (value PoolStatus) MaximumIdle() int { return value.maximumIdle }
func (value PoolStatus) ConnectionMaximumLifetime() time.Duration {
	return value.connectionMaximumLifetime
}
func (value PoolStatus) ConnectionMaximumIdleTime() time.Duration {
	return value.connectionMaximumIdleTime
}

// Database is exported only across Golem's internal package boundary. Public
// provider.Database is a distinct defined type over this representation.
type Database struct {
	state *databaseState
}

type Metadata struct {
	Provider                  golem.Provider
	Version                   Version
	Features                  []string
	MaximumOpen               int
	MaximumIdle               int
	ConnectionMaximumLifetime time.Duration
	ConnectionMaximumIdleTime time.Duration
}

type databaseState struct {
	database     *sqlx.DB
	provider     golem.Provider
	capabilities Capabilities
	pool         PoolStatus
	testOnly     bool
	backend      Operations
	closeOnce    sync.Once
	closeErr     error
	closed       chan struct{}
	closeDone    chan struct{}
}

func AttachMaintenanceObserver(database *Database, observer observe.Observer) {
	if database == nil || database.state == nil || observer == nil {
		return
	}
	if owner, ok := database.state.backend.(interface{ AttachMaintenanceObserver(observe.Observer) }); ok {
		owner.AttachMaintenanceObserver(observer)
	}
}

func Verified(database *sqlx.DB, metadata Metadata, backend Backend) (*Database, error) {
	if database == nil || backend == nil || backend.Kind() != metadata.Provider || metadata.MaximumOpen < 1 || metadata.MaximumIdle < 1 || metadata.MaximumIdle > metadata.MaximumOpen {
		return nil, Failure(CodeConfig, "verified provider state is invalid")
	}
	result := newDatabase(database, metadata.Provider, metadata.Version, metadata.Features, PoolStatus{
		maximumOpen:               metadata.MaximumOpen,
		maximumIdle:               metadata.MaximumIdle,
		connectionMaximumLifetime: metadata.ConnectionMaximumLifetime,
		connectionMaximumIdleTime: metadata.ConnectionMaximumIdleTime,
	})
	result.state.backend = backend
	return result, nil
}

func (database *Database) Backend() Operations {
	if database == nil || database.state == nil {
		return nil
	}
	return database.state.backend
}

func (database *Database) ClosedSuccessfully() bool {
	return database != nil && database.state != nil && database.state.closeCompleted()
}

func (database *Database) IsClosed() bool {
	return database == nil || database.state == nil || database.state.isClosed()
}

func newDatabase(database *sqlx.DB, kind golem.Provider, version Version, features []string, pool PoolStatus) *Database {
	canonical := append([]string(nil), features...)
	sort.Strings(canonical)
	canonical = compactStrings(canonical)
	return &Database{state: &databaseState{
		database: database,
		provider: kind,
		capabilities: Capabilities{
			provider: kind,
			version:  version,
			features: canonical,
		},
		pool:      pool,
		closed:    make(chan struct{}),
		closeDone: make(chan struct{}),
	}}
}

// AdoptUnverifiedForTest wraps an already traced test pool with shared close
// ownership. It performs no provider, capability, schema, or pool proof and
// must never be used by generated or production code. Runtime Open is expected
// to reprove the live capabilities and physical schema of adopted test pools.
func AdoptUnverifiedForTest(database *sqlx.DB, metadata Metadata, backend Operations) *Database {
	if backend != nil && backend.Kind() != metadata.Provider {
		return nil
	}
	result := newDatabase(database, metadata.Provider, metadata.Version, metadata.Features, PoolStatus{
		maximumOpen:               metadata.MaximumOpen,
		maximumIdle:               metadata.MaximumIdle,
		connectionMaximumLifetime: metadata.ConnectionMaximumLifetime,
		connectionMaximumIdleTime: metadata.ConnectionMaximumIdleTime,
	})
	if result != nil && result.state != nil {
		result.state.testOnly = true
		result.state.backend = backend
	}
	return result
}

// IsUnverifiedForTest is visible only inside Golem's internal import boundary.
// It lets runtime fixtures preserve traced custom drivers without creating a
// public escape from reviewed migration-ledger startup verification.
func (database *Database) IsUnverifiedForTest() bool {
	return database != nil && database.state != nil && database.state.testOnly
}

func (database *Database) MaintenanceObserverForTest() observe.Observer {
	if database == nil || database.state == nil {
		return nil
	}
	if source, ok := database.state.backend.(interface{ MaintenanceObserverForTest() observe.Observer }); ok {
		return source.MaintenanceObserverForTest()
	}
	return nil
}

func compactStrings(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	result := values[:1]
	for _, value := range values[1:] {
		if value != result[len(result)-1] {
			result = append(result, value)
		}
	}
	return result
}

func (database *Database) Provider() golem.Provider {
	if database == nil || database.state == nil {
		return ""
	}
	return database.state.provider
}

func (database *Database) Capabilities() Capabilities {
	if database == nil || database.state == nil {
		return Capabilities{}
	}
	value := database.state.capabilities
	value.features = append([]string(nil), value.features...)
	return value
}

func (database *Database) Pool() PoolStatus {
	if database == nil || database.state == nil {
		return PoolStatus{}
	}
	return database.state.pool
}

func (database *Database) UnsafeSQLX() *sqlx.DB {
	if database == nil || database.state == nil || database.state.database == nil || database.state.isClosed() {
		return nil
	}
	return database.state.database
}

func (database *Database) Close() error {
	if database == nil || database.state == nil {
		return nil
	}
	database.state.closeOnce.Do(func() {
		defer close(database.state.closeDone)
		if database.state.closed != nil {
			close(database.state.closed)
		}
		if owner, ok := database.state.backend.(Backend); ok && !database.state.testOnly {
			if err := owner.Close(); err != nil {
				database.state.closeErr = Failure(CodeClose, "provider close failed")
			}
		} else if database.state.database != nil {
			if err := database.state.database.Close(); err != nil {
				database.state.closeErr = Failure(CodeClose, "provider close failed")
			}
		}
	})
	return database.state.closeErr
}

func (state *databaseState) isClosed() bool {
	if state == nil || state.closed == nil {
		return false
	}
	select {
	case <-state.closed:
		return true
	default:
		return false
	}
}

func (state *databaseState) closeCompleted() bool {
	if state == nil || state.closeDone == nil {
		return false
	}
	select {
	case <-state.closeDone:
		return state.closeErr == nil
	default:
		return false
	}
}
