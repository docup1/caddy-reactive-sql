package executor

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"

	"github.com/docup1/caddy-reactive-sql/internal/database"
	"github.com/docup1/caddy-reactive-sql/internal/model"
)

func testSQLite(t *testing.T) *sql.DB {
	t.Helper()
	db, err := database.Open(context.Background(), database.Config{Name: "test", Driver: "sqlite", DSN: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestExecuteSQLiteRowsUsesModelAndPreservesWireTypes(t *testing.T) {
	db := testSQLite(t)
	schema := model.Model{Name: "item", Fields: []model.Field{
		{Name: "id", Type: "int64", Required: true},
		{Name: "title", Type: "text", Required: true},
		{Name: "payload", Type: "json", Nullable: true},
	}}
	query := `SELECT :id AS id, :title AS title, :payload AS payload`
	args := map[string]any{"id": int64(7), "title": "item", "payload": json.RawMessage(`{"ok":true}`)}
	got, err := Execute(context.Background(), db, "sqlite", query, args, "rows", &schema)
	if err != nil {
		t.Fatal(err)
	}
	if got.RowCount != 1 || string(got.JSON) != `[{"id":"7","payload":{"ok":true},"title":"item"}]` {
		t.Fatalf("rows=%d JSON=%s", got.RowCount, got.JSON)
	}
	rows, ok := got.Value.([]map[string]any)
	if !ok || rows[0]["id"] != int64(7) || string(rows[0]["payload"].(json.RawMessage)) != `{"ok":true}` {
		t.Fatalf("typed result=%#v", got.Value)
	}
}

func TestExecuteRowsWithNoMatchesReturnsEmptyArray(t *testing.T) {
	db := testSQLite(t)
	schema := model.Model{Name: "value", Fields: []model.Field{{Name: "value", Type: "int64", Required: true}}}
	got, err := Execute(context.Background(), db, "sqlite", `SELECT 1 AS value WHERE 0`, nil, "rows", &schema)
	if err != nil {
		t.Fatal(err)
	}
	rows, ok := got.Value.([]map[string]any)
	if !ok || rows == nil || len(rows) != 0 {
		t.Fatalf("typed result=%#v, want a non-nil empty rows slice", got.Value)
	}
	if got.RowCount != 0 || string(got.JSON) != `[]` {
		t.Fatalf("rows=%d JSON=%s, want zero rows and []", got.RowCount, got.JSON)
	}
}

func TestExecuteEnforcesShapesAndSQLiteModelRequirement(t *testing.T) {
	db := testSQLite(t)
	schema := model.Model{Name: "value", Fields: []model.Field{{Name: "value", Type: "int64", Required: true}}}
	if _, err := Execute(context.Background(), db, "sqlite", `SELECT 1 AS value`, nil, "rows", nil); err == nil {
		t.Fatal("SQLite query without a result model must fail")
	}
	if _, err := Execute(context.Background(), db, "sqlite", `SELECT 1 AS value UNION ALL SELECT 2`, nil, "row", &schema); err == nil {
		t.Fatal("row shape must reject multiple rows")
	}
	if _, err := Execute(context.Background(), db, "sqlite", `SELECT value FROM (SELECT 1 AS value) WHERE 0`, nil, "row", &schema); err == nil {
		t.Fatal("row shape must reject no rows")
	}
	result, err := Execute(context.Background(), db, "sqlite", `SELECT :value AS value`, map[string]any{"value": int64(9)}, "scalar", &schema)
	if err != nil {
		t.Fatal(err)
	}
	if result.Value != int64(9) || string(result.JSON) != `"9"` {
		t.Fatalf("scalar result=%#v JSON=%s", result.Value, result.JSON)
	}
}

func TestExecuteNoneReturnsAffectedRows(t *testing.T) {
	db := testSQLite(t)
	if _, err := db.Exec(`CREATE TABLE counters (value INTEGER)`); err != nil {
		t.Fatal(err)
	}
	result, err := Execute(context.Background(), db, "sqlite", `INSERT INTO counters(value) VALUES (:value)`, map[string]any{"value": int64(4)}, "none", nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.RowCount != 1 || len(result.JSON) != 0 {
		t.Fatalf("none result=%+v", result)
	}
}

func TestExecuteSQLiteInsertReturningInsideTransaction(t *testing.T) {
	db := testSQLite(t)
	if _, err := db.Exec(`CREATE TABLE projects (id INTEGER PRIMARY KEY, title TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	schema := model.Model{Name: "project", Fields: []model.Field{{Name: "id", Type: "int64", Required: true}, {Name: "title", Type: "text", Required: true}}}
	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	result, err := Execute(context.Background(), tx, "sqlite", `INSERT INTO projects(title) VALUES (:title) RETURNING id, title`, map[string]any{"title": "test"}, "row", &schema)
	if err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if string(result.JSON) != `{"id":"1","title":"test"}` {
		t.Fatalf("JSON=%s", result.JSON)
	}
}
