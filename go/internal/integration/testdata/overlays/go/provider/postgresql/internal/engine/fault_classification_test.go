package postgresql

import (
	"errors"
	"fmt"
	"net"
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
		{"connect error from a refused dial", fmt.Errorf("%w: %w", &pgconn.ConnectError{}, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}), providerfault.Unavailable},
		{"wrapped connect error from a refused dial", fmt.Errorf("open: %w", fmt.Errorf("%w: %w", &pgconn.ConnectError{}, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")})), providerfault.Unavailable},
		{"connect error from an invalid password", fmt.Errorf("%w: %w", &pgconn.ConnectError{}, &pgconn.PgError{Code: "28P01"}), providerfault.None},
		{"connect error from a missing database", fmt.Errorf("%w: %w", &pgconn.ConnectError{}, &pgconn.PgError{Code: "3D000"}), providerfault.None},
		{"connect error from invalid configuration", fmt.Errorf("%w: %w", &pgconn.ConnectError{}, errors.New("invalid sslcertmode")), providerfault.None},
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
