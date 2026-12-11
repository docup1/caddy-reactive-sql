package database

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestRewriteNamedParametersPreservesSQLLiteralsAndComments(t *testing.T) {
	query := `SELECT :id::uuid, ':ignored', ":identifier", $$:dollar$$, $tag$:tagged$tag$, :id
-- :line
/* :outer /* :inner */ :still_outer */`
	gotQuery, gotArgs, err := RewriteNamedParameters(query, "postgres", map[string]any{"id": 7})
	if err != nil {
		t.Fatal(err)
	}
	wantQuery := `SELECT $1::uuid, ':ignored', ":identifier", $$:dollar$$, $tag$:tagged$tag$, $1
-- :line
/* :outer /* :inner */ :still_outer */`
	if gotQuery != wantQuery {
		t.Fatalf("query mismatch\n got: %s\nwant: %s", gotQuery, wantQuery)
	}
	if !reflect.DeepEqual(gotArgs, []any{7}) {
		t.Fatalf("args=%#v want []any{7}", gotArgs)
	}
}

func TestRewriteNamedParametersUsesDriverPlaceholders(t *testing.T) {
	for _, tc := range []struct {
		driver string
		want   string
	}{{"postgres", `SELECT $1`}, {"sqlite", `SELECT ?1`}} {
		query, args, err := RewriteNamedParameters(`SELECT :value`, tc.driver, map[string]any{"value": "safe"})
		if err != nil {
			t.Fatalf("driver %s: %v", tc.driver, err)
		}
		if query != tc.want || !reflect.DeepEqual(args, []any{"safe"}) {
			t.Fatalf("driver %s got (%q,%#v), want (%q, []any{safe})", tc.driver, query, args, tc.want)
		}
	}
}

func TestRewriteNamedParametersRejectsMissingUnusedAndInvalidBindNames(t *testing.T) {
	for _, tc := range []struct {
		name   string
		query  string
		values map[string]any
	}{
		{name: "missing", query: `SELECT :id`, values: map[string]any{}},
		{name: "unused", query: `SELECT 1`, values: map[string]any{"id": 1}},
		{name: "invalid bind name", query: `SELECT :id`, values: map[string]any{"id; DROP TABLE users": 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := RewriteNamedParameters(tc.query, "postgres", tc.values); err == nil {
				t.Fatal("expected bind validation error")
			}
		})
	}
}

func TestDatabaseConfigDefaultsAndSQLiteCapabilities(t *testing.T) {
	pg := Config{Name: "primary", Driver: "postgres", DSN: "postgres://postgres:pass@127.0.0.1/db"}
	if err := pg.ApplyDefaults(); err != nil {
		t.Fatal(err)
	}
	if pg.MaxConnections != 30 || pg.MinConnections == nil || *pg.MinConnections != 2 || pg.ConnectTimeout != 5*time.Second {
		t.Fatalf("postgres defaults not applied: %+v", pg)
	}
	sqlite := Config{Name: "local", Driver: "sqlite", DSN: filepath.Join(t.TempDir(), "db.sqlite")}
	if err := sqlite.ApplyDefaults(); err != nil {
		t.Fatal(err)
	}
	if sqlite.MaxConnections != 1 || sqlite.MinConnections != nil || sqlite.BusyTimeout != 5*time.Second {
		t.Fatalf("sqlite defaults not applied: %+v", sqlite)
	}
	if err := (Config{Name: "local", Driver: "sqlite", DSN: ":memory:", MaxConnections: 2}).Validate(); err == nil {
		t.Fatal("expected unsupported SQLite pool size to be rejected")
	}
}

func TestSQLiteOpenRunsParameterizedQueries(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "app.sqlite")
	cfg := Config{Name: "local", Driver: "sqlite", DSN: path}
	db, err := Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.ExecContext(ctx, `CREATE TABLE items (id INTEGER PRIMARY KEY, title TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	query, args, err := RewriteNamedParameters(`INSERT INTO items(title) VALUES (:title)`, cfg.Driver, map[string]any{"title": `x'); DROP TABLE items; --`})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, query, args...); err != nil {
		t.Fatal(err)
	}
	var got string
	if err = db.QueryRowContext(ctx, `SELECT title FROM items`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != `x'); DROP TABLE items; --` {
		t.Fatalf("stored value=%q", got)
	}
	if err = db.PingContext(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestPostgresOpenRunsNamedParameterizedQueries(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	cfg := Config{Name: "test", Driver: "postgres", DSN: dsn, MaxConnections: 1, MinConnections: intPointer(0)}
	db, err := Open(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	value := `x'); DROP TABLE projects; --`
	query, args, err := RewriteNamedParameters(`SELECT :id::int8 AS id, :value AS value`, cfg.Driver, map[string]any{"id": int64(7), "value": value})
	if err != nil {
		t.Fatal(err)
	}
	var id int64
	var got string
	if err := db.QueryRowContext(context.Background(), query, args...).Scan(&id, &got); err != nil {
		t.Fatal(err)
	}
	if id != 7 || got != value {
		t.Fatalf("query returned (%d, %q), want (%d, %q)", id, got, 7, value)
	}
}

func intPointer(value int) *int { return &value }
