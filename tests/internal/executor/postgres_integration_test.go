package executor

import (
	"context"
	"os"
	"testing"

	"github.com/docup1/caddy-reactive-sql/internal/database"
)

func TestPostgresScalarTypesPreserveWirePrecision(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	cfg := database.Config{Name: "test", Driver: "postgres", DSN: dsn, MaxConnections: 1, MinConnections: intPointer(0)}
	db, err := database.Open(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	got, err := Execute(context.Background(), db, "postgres", `SELECT '123e4567-e89b-12d3-a456-426614174000'::uuid AS id, 12.30::numeric AS amount, 9223372036854775807::int8 AS count, '{"ok":true}'::jsonb AS payload`, nil, "rows", nil)
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"amount":"12.30","count":"9223372036854775807","id":"123e4567-e89b-12d3-a456-426614174000","payload":{"ok":true}}]`
	if string(got.JSON) != want {
		t.Fatalf("JSON=%s want=%s", got.JSON, want)
	}
}

func intPointer(value int) *int { return &value }
