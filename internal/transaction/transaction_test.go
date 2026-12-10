package transaction

import (
	"context"
	"os"
	"testing"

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
