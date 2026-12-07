package handle

import (
	"testing"
	"time"
)

func TestPostgreSQLPoolDefaultsAndHardLimits(t *testing.T) {
	defaults, err := normalizePostgreSQLPool(PostgreSQLPoolConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if defaults.MaximumOpen != postgreSQLDefaultMaximumOpen || defaults.MaximumIdle != postgreSQLDefaultMaximumIdle ||
		defaults.ConnectionMaximumLifetime != postgreSQLDefaultConnectionMaximumLifetime ||
		defaults.ConnectionMaximumIdleTime != postgreSQLDefaultConnectionMaximumIdleTime {
		t.Fatalf("defaults=%+v", defaults)
	}
	for _, invalid := range []PostgreSQLPoolConfig{
		{MaximumOpen: -1},
		{MaximumOpen: postgreSQLMaximumPoolWidth + 1},
		{MaximumOpen: 2, MaximumIdle: 3},
		{ConnectionMaximumLifetime: time.Nanosecond},
		{ConnectionMaximumIdleTime: postgreSQLMaximumConnectionDuration + time.Second},
		{ConnectionMaximumLifetime: time.Minute, ConnectionMaximumIdleTime: 2 * time.Minute},
	} {
		if _, err := normalizePostgreSQLPool(invalid); err == nil {
			t.Fatalf("accepted invalid pool %+v", invalid)
		}
	}
}

func TestPostgreSQLConnectionIdentityNeverFallsBackToAmbientEnvironment(t *testing.T) {
	t.Setenv("PGHOST", "ambient-host")
	t.Setenv("PGUSER", "ambient-user")
	t.Setenv("PGDATABASE", "ambient-database")

	for _, value := range []string{
		"sslmode=disable",
		"host=explicit user=explicit",
		"host=explicit dbname=explicit",
		"user=explicit dbname=explicit",
		"postgresql://user@host",
		"postgresql://host/database",
		"postgresql:///database?user=user",
	} {
		if err := validatePostgreSQLDataSourceName(value); err == nil {
			t.Fatalf("accepted incomplete connection identity %q", value)
		}
	}
	for _, value := range []string{
		"host=localhost user=golem dbname=app sslmode=disable",
		"host='/var/run/postgresql' user='golem user' dbname='golem app'",
		"postgresql://golem@localhost/golem?sslmode=disable",
	} {
		if err := validatePostgreSQLDataSourceName(value); err != nil {
			t.Fatalf("rejected explicit connection identity %q: %v", value, err)
		}
	}
}

func TestPostgreSQLRefusesCallerOwnedSessionOverrides(t *testing.T) {
	for _, value := range []string{
		"postgresql://golem@localhost/golem?options=-c%20timezone%3DEurope%2FParis",
		"postgresql://golem@localhost/golem?opt%69ons=-c%20datestyle%3DSQL%2CDMY",
		"postgresql://golem@localhost/golem?timezone=Europe%2FParis",
		"postgresql://golem@localhost/golem?DateStyle=SQL%2CDMY",
		"postgresql://golem@localhost/golem?intervalstyle=postgres",
		"postgresql://golem@localhost/golem?standard_conforming_strings=off",
		"host=localhost user=golem dbname=app options='-c timezone=Europe/Paris'",
		"host=localhost user=golem dbname=app TimeZone=Europe/Paris",
		"host=localhost user=golem dbname=app datestyle='SQL, DMY'",
		"host=localhost user=golem dbname=app intervalstyle=postgres",
		"host=localhost user=golem dbname=app standard_conforming_strings=off",
	} {
		if err := validatePostgreSQLDataSourceName(value); err == nil {
			t.Fatalf("accepted provider-owned PostgreSQL session override %q", value)
		}
	}

	for _, value := range []string{
		"postgresql://golem@localhost/golem?application_name=golem&sslmode=disable",
		"host=localhost user=golem dbname=app application_name=golem sslmode=disable",
	} {
		if err := validatePostgreSQLDataSourceName(value); err != nil {
			t.Fatalf("rejected unrelated PostgreSQL setting %q: %v", value, err)
		}
	}
}
