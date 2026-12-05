package main

import (
	"context"
	"errors"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/provider"
	"github.com/eleven-am/golem/go/provider/sqlite"
)

type sqliteProfile string

const (
	sqliteProfileHelp                     = "SQLite profile: local, network, or network-wal"
	sqliteProfileLocal      sqliteProfile = "local"
	sqliteProfileNetwork    sqliteProfile = "network"
	sqliteProfileNetworkWAL sqliteProfile = "network-wal"
)

func parseSQLiteProfile(provider ir.Provider, value string) (sqliteProfile, error) {
	profile := sqliteProfile(value)
	switch profile {
	case sqliteProfileLocal, sqliteProfileNetwork, sqliteProfileNetworkWAL:
	default:
		return "", errors.New(sqliteProfileHelp)
	}
	if provider != ir.SQLite && profile != sqliteProfileLocal {
		return "", errors.New("non-local SQLite profiles require the sqlite provider")
	}
	return profile, nil
}

func (profile sqliteProfile) open(ctx context.Context, dsn string) (*provider.Database, error) {
	config := sqlite.Config{DataSourceName: dsn}
	switch profile {
	case sqliteProfileLocal:
		return sqlite.Open(ctx, config)
	case sqliteProfileNetwork:
		return sqlite.OpenNetworkFilesystem(ctx, config)
	case sqliteProfileNetworkWAL:
		return sqlite.OpenNetworkFilesystemWAL(ctx, config)
	default:
		return nil, errors.New("SQLite profile is invalid")
	}
}
