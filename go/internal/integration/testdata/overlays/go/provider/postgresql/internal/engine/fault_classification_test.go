package postgresql

import (
	"errors"
	"fmt"
	"testing"

	providerfault "github.com/eleven-am/golem/go/internal/provider/fault"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestClassifyProviderFaultSeparatesUnavailableFromInterference(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want providerfault.Kind
	}{
		{"connection failure sqlstate", &pgconn.PgError{Code: "08006"}, providerfault.Unavailable},
		{"unable to establish connection", &pgconn.PgError{Code: "08001"}, providerfault.Unavailable},
		{"cannot connect now", &pgconn.PgError{Code: "57P03"}, providerfault.Unavailable},
		{"admin shutdown", &pgconn.PgError{Code: "57P01"}, providerfault.Unavailable},
		{"crash shutdown", &pgconn.PgError{Code: "57P02"}, providerfault.Unavailable},
		{"wrapped connection failure", fmt.Errorf("open: %w", &pgconn.PgError{Code: "08006"}), providerfault.Unavailable},
		{"connect error", &pgconn.ConnectError{}, providerfault.Unavailable},
		{"wrapped connect error", fmt.Errorf("open: %w", &pgconn.ConnectError{}), providerfault.Unavailable},
		{"unique violation", &pgconn.PgError{Code: "23505"}, providerfault.UniqueCollision},
		{"serialization failure", &pgconn.PgError{Code: "40001"}, providerfault.Interference},
		{"deadlock", &pgconn.PgError{Code: "40P01"}, providerfault.Interference},
		{"lock not available", &pgconn.PgError{Code: "55P03"}, providerfault.Interference},
		{"invalid authorization", &pgconn.PgError{Code: "27000"}, providerfault.Interference},
		{"syntax error", &pgconn.PgError{Code: "42601"}, providerfault.None},
		{"plain error", errors.New("boom"), providerfault.None},
	}
	provider := new(Provider)
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if got := provider.ClassifyProviderFault(test.err); got != test.want {
				t.Fatalf("classified as %d, want %d", got, test.want)
			}
		})
	}
}
