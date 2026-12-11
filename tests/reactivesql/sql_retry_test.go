package reactivesql

import (
	"context"
	"errors"
	"testing"

	"github.com/docup1/caddy-reactive-sql/internal/executor"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestRunSQLWithRetriesRepeatsOnlyKnownAborts(t *testing.T) {
	ctx := context.Background()
	attempts, resets, retries := 0, 0, 0
	err := executor.RunWithRetries(ctx, 2, func() error {
		attempts++
		if attempts < 3 {
			return &pgconn.PgError{Code: "40001"}
		}
		return nil
	}, func() { resets++ }, func() { retries++ })
	if err != nil || attempts != 3 || resets != 2 || retries != 2 {
		t.Fatalf("err=%v attempts=%d resets=%d retries=%d", err, attempts, resets, retries)
	}
}

func TestRunSQLWithRetriesStopsOnUnknownErrors(t *testing.T) {
	attempts := 0
	want := errors.New("connection lost")
	err := executor.RunWithRetries(context.Background(), 5, func() error {
		attempts++
		return want
	}, nil, nil)
	if !errors.Is(err, want) || attempts != 1 {
		t.Fatalf("err=%v attempts=%d", err, attempts)
	}
}

func TestRunSQLWithRetriesHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	err := executor.RunWithRetries(ctx, 3, func() error {
		calls++
		cancel()
		return &pgconn.PgError{Code: "40001"}
	}, nil, nil)
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
}
