package transaction

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/docup1/caddy-reactive-sql/internal/result"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPostgresRollsBackOnContractFailure(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	_, err = pool.Exec(ctx, `CREATE TEMP TABLE tx_gateway_test (id integer);`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = Execute(ctx, pool, Options{}, `INSERT INTO tx_gateway_test VALUES (1) RETURNING id`, nil, "row")
	if err != nil {
		t.Fatal(err)
	}
	_, err = Execute(ctx, pool, Options{}, `INSERT INTO tx_gateway_test VALUES (2), (3) RETURNING id`, nil, "row")
	if err == nil {
		t.Fatal("expected contract failure")
	}
	var count int
	if err = pool.QueryRow(ctx, `SELECT count(*) FROM tx_gateway_test`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("rollback failed: %d rows", count)
	}
}

func TestResultLimitRollsBackBeforeCommit(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 1
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err = pool.Exec(ctx, `CREATE TEMP TABLE tx_result_limit_test (id integer PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	_, err = Execute(ctx, pool, Options{}, `INSERT INTO tx_result_limit_test VALUES (1) RETURNING repeat('x', 4194305) AS payload`, nil, "row")
	if !errors.Is(err, result.ErrLimit) {
		t.Fatalf("oversized result error=%v want ErrLimit", err)
	}
	var count int
	if err = pool.QueryRow(ctx, `SELECT count(*) FROM tx_result_limit_test`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("oversized response committed %d rows", count)
	}
	_, err = Execute(ctx, pool, Options{}, `INSERT INTO tx_result_limit_test SELECT n FROM generate_series(1, 10001) n RETURNING id`, nil, "rows")
	if !errors.Is(err, result.ErrLimit) {
		t.Fatalf("row-limit result error=%v want ErrLimit", err)
	}
	if err = pool.QueryRow(ctx, `SELECT count(*) FROM tx_result_limit_test`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("too many rows committed %d records", count)
	}
}

func TestCommitOutcomeUnknownIsNeverRetried(t *testing.T) {
	calls := 0
	_, err := executeWithRetries(context.Background(), 5, func() ([]byte, error) {
		calls++
		return nil, ErrCommitUnknown
	})
	if !errors.Is(err, ErrCommitUnknown) {
		t.Fatalf("error=%v want ErrCommitUnknown", err)
	}
	if calls != 1 {
		t.Fatalf("unknown commit attempted %d times, want exactly once", calls)
	}
}

func TestConnectionDoesNotRetainTransactionLocalState(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 1
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	read := func() string {
		t.Helper()
		data, readErr := Execute(ctx, pool, Options{}, `SELECT current_setting('application_name')`, nil, "scalar")
		if readErr != nil {
			t.Fatal(readErr)
		}
		return string(data)
	}
	before := read()
	if _, err = Execute(ctx, pool, Options{}, `SELECT set_config('application_name', 'request-local', true)`, nil, "scalar"); err != nil {
		t.Fatal(err)
	}
	if after := read(); after != before {
		t.Fatalf("pooled connection retained transaction-local state: before=%s after=%s", before, after)
	}
}

func TestExecuteCancellationReleasesConnection(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	_, err = Execute(ctx, pool, Options{Timeout: time.Second}, `SELECT pg_sleep(5)`, nil, "rows")
	if err == nil {
		t.Fatal("expected canceled query")
	}
	deadline := time.Now().Add(time.Second)
	for pool.Stat().AcquiredConns() != 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if got := pool.Stat().AcquiredConns(); got != 0 {
		t.Fatalf("canceled query retained %d connections", got)
	}
}

func TestPostgresScalarTypes(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	got, err := Execute(ctx, pool, Options{}, `SELECT '123e4567-e89b-12d3-a456-426614174000'::uuid AS id, 12.30::numeric AS amount, 9223372036854775807::int8 AS count, '{"ok":true}'::jsonb AS payload`, nil, "rows")
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"amount":"12.30","count":"9223372036854775807","id":"123e4567-e89b-12d3-a456-426614174000","payload":{"ok":true}}]`
	if string(got) != want {
		t.Fatalf("got %s; want %s", got, want)
	}
}
