// Package provider exposes provider-verified database ownership shared by
// generated Golem applications. Raw SQL access is deliberately named unsafe.
package provider

import (
	"time"

	"github.com/eleven-am/golem/go/internal/provider/tooling"

	"github.com/eleven-am/golem/go/golem"
	providerhandle "github.com/eleven-am/golem/go/internal/provider/handle"
	"github.com/jmoiron/sqlx"
)

// Feature names a database capability that a provider proved when it opened
// the database, such as advisory locks. Golem checks for the features a schema
// or runtime behavior needs; read them from Capabilities.Features.
type Feature string

const (
	FeatureForeignKeys      Feature = "foreign-keys.v1"
	FeatureJSON             Feature = "json.v1"
	FeatureGeneratedColumns Feature = "generated-columns.v1"
	FeatureAdvisoryLocks    Feature = "advisory-locks.v1"
	FeaturePolicyBinaryText Feature = "policy-binary-text.v1"
	FeaturePolicyASCIIText  Feature = "policy-ascii-text.v1"
	FeaturePolicyExactJSON  Feature = "policy-exact-json.v1"
	FeaturePolicyScalarList Feature = "policy-scalar-list.v1"
	FeaturePolicyRelation   Feature = "policy-relation.v1"
	FeatureAnalyticsExact   Feature = "analytics-exact.v1"
)

// Version is a database server or library version.
type Version struct {
	Major uint32
	Minor uint32
	Patch uint32
}

// Capabilities is what a provider proved about an open database: its
// provider, server version and features. It is an immutable snapshot.
type Capabilities struct {
	provider golem.Provider
	version  Version
	features []Feature
}

// Provider returns the database provider.
func (value Capabilities) Provider() golem.Provider { return value.provider }

// ServerVersion returns the version of the database server or SQLite library.
func (value Capabilities) ServerVersion() Version { return value.version }

// Features returns a copy of the proved features, sorted and without
// duplicates.
func (value Capabilities) Features() []Feature {
	return append([]Feature(nil), value.features...)
}

// PoolStatus reports the connection-pool settings a provider applied when it
// opened the database. Zero for a duration means no limit.
type PoolStatus struct {
	maximumOpen               int
	maximumIdle               int
	connectionMaximumLifetime time.Duration
	connectionMaximumIdleTime time.Duration
}

// MaximumOpen returns the most open connections the pool allows.
func (value PoolStatus) MaximumOpen() int { return value.maximumOpen }

// MaximumIdle returns the most idle connections the pool keeps.
func (value PoolStatus) MaximumIdle() int { return value.maximumIdle }

// ConnectionMaximumLifetime returns how long a connection may be reused.
func (value PoolStatus) ConnectionMaximumLifetime() time.Duration {
	return value.connectionMaximumLifetime
}

// ConnectionMaximumIdleTime returns how long a connection may sit idle before
// it is closed.
func (value PoolStatus) ConnectionMaximumIdleTime() time.Duration {
	return value.connectionMaximumIdleTime
}

// Database is a provider-opened, capability-proved database. Its fields are
// sealed, so applications cannot manufacture a valid handle around a raw pool.
// Provider subpackages convert only successfully verified internal handles to
// this distinct public type.
type Database providerhandle.Database

// Provider returns the database's provider, golem.SQLite or golem.PostgreSQL.
func (database *Database) Provider() golem.Provider {
	return (*providerhandle.Database)(database).Provider()
}

// Capabilities returns what the provider proved about the database at Open.
func (database *Database) Capabilities() Capabilities {
	internal := (*providerhandle.Database)(database).Capabilities()
	version := internal.ServerVersion()
	features := internal.Features()
	publicFeatures := make([]Feature, len(features))
	for index, feature := range features {
		publicFeatures[index] = Feature(feature)
	}
	return Capabilities{
		provider: internal.Provider(),
		version:  Version{Major: version.Major, Minor: version.Minor, Patch: version.Patch},
		features: publicFeatures,
	}
}

// Pool returns the connection-pool settings in effect.
func (database *Database) Pool() PoolStatus {
	internal := (*providerhandle.Database)(database).Pool()
	return PoolStatus{
		maximumOpen:               internal.MaximumOpen(),
		maximumIdle:               internal.MaximumIdle(),
		connectionMaximumLifetime: internal.ConnectionMaximumLifetime(),
		connectionMaximumIdleTime: internal.ConnectionMaximumIdleTime(),
	}
}

// UnsafeSQLX exposes the raw pool only to trusted infrastructure. Work through
// it bypasses every Golem authorization, hook, transaction, invalidation,
// outbox, and event guarantee.
func (database *Database) UnsafeSQLX() *sqlx.DB {
	return (*providerhandle.Database)(database).UnsafeSQLX()
}

// Close closes the database and its connection pool. It is safe to call more
// than once; every call
// returns the first call's result, an error with CodeClose when closing
// failed. A nil Database closes without error.
func (database *Database) Close() error {
	return (*providerhandle.Database)(database).Close()
}

// Code classifies a provider failure. Read it from an error with CodeOf.
type Code string

const (
	CodeConfig      Code = "PROVIDER_CONFIG"
	CodeOpen        Code = "PROVIDER_OPEN"
	CodeClose       Code = "PROVIDER_CLOSE"
	CodeMaintenance Code = "PROVIDER_MAINTENANCE"
	// CodeSnapshotPublished means the new snapshot destination exists, but
	// final synchronization or staging cleanup failed. Do not blindly retry.
	CodeSnapshotPublished Code = "PROVIDER_SNAPSHOT_PUBLISHED"
	// CodeRestorePublished means restore replaced/published its destination,
	// but final synchronization or cleanup failed. Keep serving stopped until
	// the destination has been inspected; do not retry as an unpublished restore.
	CodeRestorePublished Code = "PROVIDER_RESTORE_PUBLISHED"
)

// CodeOf returns the provider Code carried by err, and false when err is not a
// provider failure.
func CodeOf(err error) (Code, bool) {
	code, ok := providerhandle.CodeOf(err)
	if !ok {
		return "", false
	}
	return Code(code), true
}

// Tooling is a provider's migration and schema backend for the golem command.
// Obtain one from a provider's tooling package, such as sqlite/tooling.New;
// applications do not use it at run time.
type Tooling tooling.Handle
