// Package postgresql opens the verified PostgreSQL database profile required
// by Golem.
package postgresql

import (
	"context"
	"time"

	"github.com/eleven-am/golem/go/provider"
	providerhandle "github.com/eleven-am/golem/go/provider/postgresql/internal/handle"
)

// Config configures Open.
type Config struct {
	// DataSourceName is the connection string, either a postgres:// or
	// postgresql:// URL or a keyword string. It is required and must name the
	// host, user and database. The provider owns the options, TimeZone,
	// DateStyle, IntervalStyle and standard_conforming_strings session
	// settings, so a connection string that sets any of them is refused.
	DataSourceName string
	// Pool sizes the connection pool. Its zero value takes every default.
	Pool PoolConfig
}

// PoolConfig sizes the connection pool Open creates. A zero field takes its
// default; the applied values are reported by provider.Database.Pool.
type PoolConfig struct {
	// MaximumOpen is the most open connections. Default 16, within 1..256.
	MaximumOpen int
	// MaximumIdle is the most idle connections kept. Default 4, at least 1
	// and not above MaximumOpen.
	MaximumIdle int
	// ConnectionMaximumLifetime is how long a connection may be reused before
	// it is closed. Default 30m, within 1s..24h.
	ConnectionMaximumLifetime time.Duration
	// ConnectionMaximumIdleTime is how long a connection may sit idle before
	// it is closed. Default 5m, within 1s..24h and not above
	// ConnectionMaximumLifetime.
	ConnectionMaximumIdleTime time.Duration
}

// Open connects to PostgreSQL and returns a verified handle. It pings the
// server and proves the capabilities Golem requires, including PostgreSQL 15
// or later, JSONB, generated columns, advisory locks and the provider-owned
// session settings, before returning. It fails with provider.CodeConfig when
// ctx is nil or the connection string or pool configuration is invalid, and
// with provider.CodeOpen when the server cannot be reached or lacks a required
// capability. Close the handle when the application is done with it.
func Open(ctx context.Context, config Config) (*provider.Database, error) {
	database, err := providerhandle.OpenPostgreSQL(ctx, config.DataSourceName, providerhandle.PostgreSQLPoolConfig{
		MaximumOpen:               config.Pool.MaximumOpen,
		MaximumIdle:               config.Pool.MaximumIdle,
		ConnectionMaximumLifetime: config.Pool.ConnectionMaximumLifetime,
		ConnectionMaximumIdleTime: config.Pool.ConnectionMaximumIdleTime,
	})
	if err != nil {
		return nil, err
	}
	return (*provider.Database)(database), nil
}
