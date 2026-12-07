package handle

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/eleven-am/golem/go/golem"
	providerhandle "github.com/eleven-am/golem/go/internal/provider/handle"
	"github.com/eleven-am/golem/go/observe"
	internalpostgresql "github.com/eleven-am/golem/go/provider/postgresql/internal/engine"
	"github.com/jmoiron/sqlx"
)

type Database = providerhandle.Database

const (
	postgreSQLDefaultMaximumOpen               = 16
	postgreSQLDefaultMaximumIdle               = 4
	postgreSQLMaximumPoolWidth                 = 256
	postgreSQLDefaultConnectionMaximumLifetime = 30 * time.Minute
	postgreSQLDefaultConnectionMaximumIdleTime = 5 * time.Minute
	postgreSQLMinimumConnectionDuration        = time.Second
	postgreSQLMaximumConnectionDuration        = 24 * time.Hour
)

type postgresSession struct {
	*internalpostgresql.Provider
	database *sqlx.DB
}

func (state *postgresSession) Close() error                               { return state.database.Close() }
func (state *postgresSession) AttachMaintenanceObserver(observe.Observer) {}

type PostgreSQLPoolConfig struct {
	MaximumOpen               int
	MaximumIdle               int
	ConnectionMaximumLifetime time.Duration
	ConnectionMaximumIdleTime time.Duration
}

func OpenPostgreSQL(ctx context.Context, dataSourceName string, poolConfig PostgreSQLPoolConfig) (*Database, error) {
	if ctx == nil || strings.TrimSpace(dataSourceName) == "" {
		return nil, providerhandle.Failure(providerhandle.CodeConfig, "postgresql provider configuration is invalid")
	}
	if err := validatePostgreSQLDataSourceName(dataSourceName); err != nil {
		return nil, providerhandle.Failure(providerhandle.CodeConfig, "postgresql provider configuration is invalid")
	}
	pool, err := normalizePostgreSQLPool(poolConfig)
	if err != nil {
		return nil, err
	}
	database, report, err := internalpostgresql.New().Open(ctx, dataSourceName)
	if err != nil {
		return nil, providerhandle.Failure(providerhandle.CodeOpen, "postgresql provider open failed")
	}
	database.SetMaxOpenConns(pool.MaximumOpen)
	database.SetMaxIdleConns(pool.MaximumIdle)
	database.SetConnMaxLifetime(pool.ConnectionMaximumLifetime)
	database.SetConnMaxIdleTime(pool.ConnectionMaximumIdleTime)
	result, err := providerhandle.Verified(database, providerhandle.Metadata{Provider: golem.PostgreSQL, Version: providerhandle.Version{
		Major: report.Version.Major,
		Minor: report.Version.Minor,
		Patch: report.Version.Patch,
	}, Features: []string{
		"json.v1",
		"generated-columns.v1",
		"advisory-locks.v1",
		"policy-binary-text.v1",
		"policy-ascii-text.v1",
		"policy-exact-json.v1",
		"policy-scalar-list.v1",
		"policy-relation.v1",
		"analytics-exact.v1",
	},
		MaximumOpen:               pool.MaximumOpen,
		MaximumIdle:               pool.MaximumIdle,
		ConnectionMaximumLifetime: pool.ConnectionMaximumLifetime,
		ConnectionMaximumIdleTime: pool.ConnectionMaximumIdleTime,
	}, &postgresSession{Provider: internalpostgresql.New(), database: database})
	if err != nil {
		_ = database.Close()
		return nil, err
	}
	return result, nil
}

func normalizePostgreSQLPool(config PostgreSQLPoolConfig) (PostgreSQLPoolConfig, error) {
	if config.MaximumOpen == 0 {
		config.MaximumOpen = postgreSQLDefaultMaximumOpen
	}
	if config.MaximumIdle == 0 {
		config.MaximumIdle = postgreSQLDefaultMaximumIdle
	}
	if config.ConnectionMaximumLifetime == 0 {
		config.ConnectionMaximumLifetime = postgreSQLDefaultConnectionMaximumLifetime
	}
	if config.ConnectionMaximumIdleTime == 0 {
		config.ConnectionMaximumIdleTime = postgreSQLDefaultConnectionMaximumIdleTime
	}
	if config.MaximumOpen < 1 || config.MaximumOpen > postgreSQLMaximumPoolWidth {
		return PostgreSQLPoolConfig{}, providerhandle.Failure(providerhandle.CodeConfig, "postgresql pool maximum open connections are invalid")
	}
	if config.MaximumIdle < 1 || config.MaximumIdle > config.MaximumOpen {
		return PostgreSQLPoolConfig{}, providerhandle.Failure(providerhandle.CodeConfig, "postgresql pool maximum idle connections are invalid")
	}
	if config.ConnectionMaximumLifetime < postgreSQLMinimumConnectionDuration || config.ConnectionMaximumLifetime > postgreSQLMaximumConnectionDuration {
		return PostgreSQLPoolConfig{}, providerhandle.Failure(providerhandle.CodeConfig, "postgresql pool connection maximum lifetime is invalid")
	}
	if config.ConnectionMaximumIdleTime < postgreSQLMinimumConnectionDuration || config.ConnectionMaximumIdleTime > postgreSQLMaximumConnectionDuration || config.ConnectionMaximumIdleTime > config.ConnectionMaximumLifetime {
		return PostgreSQLPoolConfig{}, providerhandle.Failure(providerhandle.CodeConfig, "postgresql pool connection maximum idle time is invalid")
	}
	return config, nil
}

func validatePostgreSQLDataSourceName(dataSourceName string) error {
	value := strings.TrimSpace(dataSourceName)
	if strings.Contains(value, "://") {
		parsed, err := url.Parse(value)
		if err != nil || (parsed.Scheme != "postgres" && parsed.Scheme != "postgresql") || parsed.Hostname() == "" || parsed.User == nil || parsed.User.Username() == "" || strings.Trim(parsed.Path, "/") == "" {
			return fmt.Errorf("postgresql connection URL has incomplete identity")
		}
		query, err := url.ParseQuery(parsed.RawQuery)
		if err != nil {
			return fmt.Errorf("postgresql connection URL query is invalid")
		}
		for key := range query {
			if postgreSQLProviderOwnedSessionKey(key) {
				return fmt.Errorf("postgresql connection URL contains a provider-owned session setting")
			}
		}
		return nil
	}
	fields, err := parsePostgreSQLKeywordDataSourceName(value)
	if err != nil || strings.TrimSpace(fields["host"]) == "" || strings.TrimSpace(fields["user"]) == "" || strings.TrimSpace(fields["dbname"]) == "" {
		return fmt.Errorf("postgresql keyword connection string has incomplete identity")
	}
	for key := range fields {
		if postgreSQLProviderOwnedSessionKey(key) {
			return fmt.Errorf("postgresql keyword connection string contains a provider-owned session setting")
		}
	}
	return nil
}

func postgreSQLProviderOwnedSessionKey(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "options", "timezone", "datestyle", "intervalstyle", "standard_conforming_strings":
		return true
	default:
		return false
	}
}

func parsePostgreSQLKeywordDataSourceName(value string) (map[string]string, error) {
	fields := map[string]string{}
	for index := 0; index < len(value); {
		for index < len(value) && isPostgreSQLSpace(value[index]) {
			index++
		}
		if index == len(value) {
			break
		}
		keyStart := index
		for index < len(value) && !isPostgreSQLSpace(value[index]) && value[index] != '=' {
			index++
		}
		key := strings.ToLower(value[keyStart:index])
		for index < len(value) && isPostgreSQLSpace(value[index]) {
			index++
		}
		if key == "" || index == len(value) || value[index] != '=' {
			return nil, fmt.Errorf("invalid PostgreSQL keyword connection string")
		}
		index++
		for index < len(value) && isPostgreSQLSpace(value[index]) {
			index++
		}
		var builder strings.Builder
		if index < len(value) && value[index] == '\'' {
			index++
			closed := false
			for index < len(value) {
				if value[index] == '\'' {
					index++
					closed = true
					break
				}
				if value[index] == '\\' {
					index++
					if index == len(value) {
						return nil, fmt.Errorf("invalid PostgreSQL keyword escape")
					}
				}
				builder.WriteByte(value[index])
				index++
			}
			if !closed || (index < len(value) && !isPostgreSQLSpace(value[index])) {
				return nil, fmt.Errorf("invalid PostgreSQL quoted keyword value")
			}
		} else {
			for index < len(value) && !isPostgreSQLSpace(value[index]) {
				if value[index] == '\\' {
					index++
					if index == len(value) {
						return nil, fmt.Errorf("invalid PostgreSQL keyword escape")
					}
				}
				builder.WriteByte(value[index])
				index++
			}
		}
		if _, duplicate := fields[key]; duplicate {
			return nil, fmt.Errorf("duplicate PostgreSQL keyword")
		}
		fields[key] = builder.String()
	}
	return fields, nil
}

func isPostgreSQLSpace(value byte) bool {
	switch value {
	case ' ', '\t', '\n', '\r':
		return true
	default:
		return false
	}
}
