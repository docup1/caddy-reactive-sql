package executor

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

type codedTestError int

func (e codedTestError) Error() string { return "coded test error" }
func (e codedTestError) Code() int     { return int(e) }

func TestIsRetryableErrorAllowsOnlyKnownAborts(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "postgres serialization", err: &pgconn.PgError{Code: "40001"}, want: true},
		{name: "postgres deadlock", err: &pgconn.PgError{Code: "40P01"}, want: true},
		{name: "postgres unique conflict", err: &pgconn.PgError{Code: "23505"}},
		{name: "sqlite busy", err: codedTestError(5), want: true},
		{name: "sqlite extended locked", err: codedTestError(262), want: true},
		{name: "sqlite constraint", err: codedTestError(19)},
		{name: "unknown", err: errors.New("connection lost")},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := IsRetryableError(test.err); got != test.want {
				t.Fatalf("IsRetryableError(%v)=%t, want %t", test.err, got, test.want)
			}
		})
	}
}
