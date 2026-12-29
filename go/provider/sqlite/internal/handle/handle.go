package handle

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/eleven-am/golem/go/golem"
	eventprovider "github.com/eleven-am/golem/go/internal/event/provider"
	"github.com/eleven-am/golem/go/internal/migration"
	"github.com/eleven-am/golem/go/internal/observeexec"
	"github.com/eleven-am/golem/go/internal/physical"
	policyschema "github.com/eleven-am/golem/go/internal/policy/schema"
	providerfault "github.com/eleven-am/golem/go/internal/provider/fault"
	providerhandle "github.com/eleven-am/golem/go/internal/provider/handle"
	queueprovider "github.com/eleven-am/golem/go/internal/queue/provider"
	"github.com/eleven-am/golem/go/observe"
	internalsqlite "github.com/eleven-am/golem/go/provider/sqlite/internal/engine"
	"github.com/jmoiron/sqlx"
)

type Database = providerhandle.Database

const sqliteStatisticsTimeout = 30 * time.Second

var (
	sqliteStatisticsInterval = 4 * time.Hour
	sqliteStatisticsRefresh  = refreshSQLitePlannerStatistics
)

type sqliteSession struct {
	*internalsqlite.Provider
	database             *sqlx.DB
	sqliteDataSourceName string
	sqliteDurability     internalsqlite.DurabilityProfile
	maintenanceCancel    context.CancelFunc
	maintenanceDone      chan struct{}
	maintenanceObserver  atomic.Pointer[maintenanceObserver]
	writerAdmission      writeAdmission
}

var _ providerhandle.MutationWriterAdmission = (*sqliteSession)(nil)

type maintenanceObserver struct{ observer observe.Observer }

func sqliteState(database *Database) *sqliteSession {
	if database == nil {
		return nil
	}
	state, _ := database.Backend().(*sqliteSession)
	return state
}

// AcquireMutationWriter admits one supported outer runtime transaction.
func (state *sqliteSession) AcquireMutationWriter(ctx context.Context) (func(), error) {
	if err := providerhandle.RefuseMutationWriterReentry(ctx, state.database); err != nil {
		return nil, err
	}
	return state.writerAdmission.acquire(ctx)
}

// ClassifyProviderFault classifies a SQLite session or admission failure.
func (state *sqliteSession) ClassifyProviderFault(err error) providerfault.Kind {
	if errors.Is(err, errSQLiteWriterAdmissionTimeout) {
		return providerfault.Unavailable
	}
	return state.Provider.ClassifyProviderFault(err)
}

func (state *sqliteSession) QueueStoreAt(database *sqlx.DB, namespace physical.PhysicalName, unmanaged []physical.UnmanagedObject) (queueprovider.Store, error) {
	if namespace != "main" {
		return nil, fmt.Errorf("SQLite queue system namespace is not main")
	}
	return state.Provider.QueueStoreWithWriter(database, unmanaged, state.AcquireMutationWriter)
}

func (state *sqliteSession) EventCoordinatorAtAdmitting(database *sqlx.DB, namespace physical.PhysicalName, unmanaged []physical.UnmanagedObject) (eventprovider.Coordinator, error) {
	if namespace != "main" {
		return nil, fmt.Errorf("SQLite event system namespace is not main")
	}
	return state.Provider.EventCoordinatorWithWriter(database, unmanaged, state.AcquireMutationWriter)
}

func (state *sqliteSession) AttachMaintenanceObserver(observer observe.Observer) {
	state.maintenanceObserver.Store(&maintenanceObserver{observer: observer})
}

func (state *sqliteSession) MaintenanceObserverForTest() observe.Observer {
	if attached := state.maintenanceObserver.Load(); attached != nil {
		return attached.observer
	}
	return nil
}

func (state *sqliteSession) Close() error {
	if state.maintenanceCancel != nil {
		state.maintenanceCancel()
		<-state.maintenanceDone
	}
	ctx, cancel := context.WithTimeout(context.Background(), sqliteStatisticsTimeout)
	err := state.refreshStatistics(ctx)
	cancel()
	return errors.Join(err, state.database.Close())
}

func OpenSQLite(ctx context.Context, dataSourceName string) (*Database, error) {
	return OpenSQLiteWithDurability(ctx, dataSourceName, internalsqlite.DurabilityWAL)
}

func OpenSQLiteWithDurability(ctx context.Context, dataSourceName string, durability internalsqlite.DurabilityProfile) (*Database, error) {
	if ctx == nil || strings.TrimSpace(dataSourceName) == "" {
		return nil, providerhandle.Failure(providerhandle.CodeConfig, "sqlite provider configuration is invalid")
	}
	if durability != internalsqlite.DurabilityWAL && durability != internalsqlite.DurabilityNetworkFilesystem && durability != internalsqlite.DurabilityNetworkFilesystemWAL {
		return nil, providerhandle.Failure(providerhandle.CodeConfig, "sqlite provider configuration is invalid")
	}
	database, report, err := internalsqlite.New().OpenWithDurability(ctx, dataSourceName, durability)
	if err != nil {
		return nil, providerhandle.FailureWithCause(providerhandle.CodeOpen, "sqlite provider open failed", err)
	}
	session := &sqliteSession{Provider: internalsqlite.New(), database: database, sqliteDataSourceName: dataSourceName, sqliteDurability: durability}
	result, err := providerhandle.Verified(database, providerhandle.Metadata{Provider: golem.SQLite, Version: providerhandle.Version{
		Major: report.Version.Major,
		Minor: report.Version.Minor,
		Patch: report.Version.Patch,
	}, Features: []string{
		"foreign-keys.v1",
		"json.v1",
		"generated-columns.v1",
		"policy-binary-text.v1",
		"policy-ascii-text.v1",
		"policy-exact-json.v1",
		"policy-scalar-list.v1",
		"policy-relation.v1",
		"analytics-exact.v1",
	}, MaximumOpen: poolWidthForSQLiteDurability(durability), MaximumIdle: poolWidthForSQLiteDurability(durability)}, session)
	if err != nil {
		_ = database.Close()
		return nil, err
	}
	session.maintainSQLiteStatistics(sqliteStatisticsInterval)
	return result, nil
}

func poolWidthForSQLiteDurability(durability internalsqlite.DurabilityProfile) int {
	if durability == internalsqlite.DurabilityNetworkFilesystem || durability == internalsqlite.DurabilityNetworkFilesystemWAL {
		return internalsqlite.NetworkFilesystemPoolWidth
	}
	return internalsqlite.VerifiedPoolWidth
}

func (state *sqliteSession) maintainSQLiteStatistics(interval time.Duration) {
	lifetime, cancel := context.WithCancel(context.Background())
	state.maintenanceCancel = cancel
	state.maintenanceDone = make(chan struct{})
	go func() {
		defer close(state.maintenanceDone)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		failures := 0
		for {
			select {
			case <-lifetime.Done():
				return
			case <-ticker.C:
				started := time.Now()
				ctx, stop := context.WithTimeout(lifetime, sqliteStatisticsTimeout)
				err := state.refreshStatistics(ctx)
				stop()
				if err == nil {
					failures = 0
					continue
				}
				if lifetime.Err() != nil {
					return
				}
				failures++
				if attached := state.maintenanceObserver.Load(); attached != nil {
					observeexec.EmitMaintenance(attached.observer, golem.SQLite, observe.OutcomeFailure, observe.ReasonProvider, failures, time.Since(started))
				}
			}
		}
	}()
}

func CheckpointSQLiteForBackup(ctx context.Context, database *Database) error {
	state := sqliteState(database)
	if ctx == nil || database == nil || state == nil || !database.ClosedSuccessfully() || strings.TrimSpace(state.sqliteDataSourceName) == "" {
		return providerhandle.Failure(providerhandle.CodeMaintenance, "sqlite backup checkpoint requires a closed verified SQLite provider handle")
	}
	if err := internalsqlite.New().CheckpointForBackupWithDurability(ctx, state.sqliteDataSourceName, state.sqliteDurability); err != nil {
		return providerhandle.Failure(providerhandle.CodeMaintenance, "sqlite backup checkpoint failed")
	}
	return nil
}

func SnapshotSQLite(ctx context.Context, database *Database, expected golem.SchemaBundle, destination string) error {
	state := sqliteState(database)
	if ctx == nil || database == nil || state == nil || database.IsUnverifiedForTest() || database.IsClosed() || state.database == nil || state.sqliteDurability != internalsqlite.DurabilityWAL {
		return providerhandle.Failure(providerhandle.CodeMaintenance, "sqlite snapshot requires an open verified local SQLite provider handle")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := policyschema.New(expected); err != nil {
		return providerhandle.Failure(providerhandle.CodeMaintenance, "sqlite snapshot expected generated schema is invalid")
	}
	physical, err := migration.BundlePhysicalSchema(expected, golem.SQLite)
	if err != nil {
		return providerhandle.Failure(providerhandle.CodeMaintenance, "sqlite snapshot expected physical schema is invalid")
	}
	manifest, err := migration.PrepareReviewedStartup(expected, golem.SQLite, physical)
	if err != nil {
		return providerhandle.Failure(providerhandle.CodeMaintenance, "sqlite snapshot expected reviewed migration state is invalid")
	}
	if err := internalsqlite.New().Snapshot(ctx, state.database, physical, manifest, destination); err != nil {
		if errors.Is(err, internalsqlite.ErrSnapshotPublished) {
			return providerhandle.Failure(providerhandle.CodeSnapshotPublished, "sqlite snapshot destination was published but finalization failed")
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return providerhandle.Failure(providerhandle.CodeMaintenance, "sqlite snapshot failed before publication")
	}
	return nil
}

func (state *sqliteSession) refreshStatistics(ctx context.Context) error {
	release, err := state.AcquireMutationWriter(ctx)
	if err != nil {
		return err
	}
	defer release()
	return sqliteStatisticsRefresh(ctx, state.database)
}

func refreshSQLitePlannerStatistics(ctx context.Context, database *sqlx.DB) error {
	transaction, err := database.BeginTxx(ctx, nil)
	if err != nil {
		return err
	}
	if _, err := transaction.ExecContext(ctx, "PRAGMA optimize=0x10002"); err != nil {
		_ = transaction.Rollback()
		return err
	}
	if _, err := internalsqlite.ForgetShadowTableStatistics(ctx, transaction); err != nil {
		_ = transaction.Rollback()
		return err
	}
	return transaction.Commit()
}
