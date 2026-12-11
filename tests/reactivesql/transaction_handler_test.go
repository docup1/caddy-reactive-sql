package reactivesql

import (
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
)

func transactionTestHandler(t *testing.T, status int, routeErr error) (*SQLTransactionHandler, *sql.DB) {
	t.Helper()
	_, ctx, db := testSQLiteApp(t)
	if _, err := db.Exec(`CREATE TABLE items (id INTEGER PRIMARY KEY, name TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	query := &SQLQueryHandler{
		Name: "inserted", Query: `INSERT INTO items(name) VALUES ('persist me')`,
		Database: "local", ResultMode: "none",
	}
	provision(t, ctx, query)
	route := &caddyhttp.Subroute{Routes: caddyhttp.RouteList{{Handlers: []caddyhttp.MiddlewareHandler{
		query,
		testResponse(status, "response", routeErr),
	}}}}
	handler := &SQLTransactionHandler{Database: "local", Route: route}
	provision(t, ctx, handler)
	return handler, db
}

func TestSQLTransactionCommitsBeforeWritingBufferedResponse(t *testing.T) {
	handler, db := transactionTestHandler(t, http.StatusCreated, nil)
	recorder := httptest.NewRecorder()
	if err := handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/items", nil), nil); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM items`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 || recorder.Code != http.StatusCreated || recorder.Body.String() != "response" {
		t.Fatalf("count=%d status=%d body=%q", count, recorder.Code, recorder.Body.String())
	}
}

func TestSQLTransactionRollsBackAtConfiguredStatusAndPreservesCaddyResponse(t *testing.T) {
	handler, db := transactionTestHandler(t, http.StatusBadRequest, nil)
	recorder := httptest.NewRecorder()
	if err := handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/items", nil), nil); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM items`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 || recorder.Code != http.StatusBadRequest || recorder.Body.String() != "response" {
		t.Fatalf("count=%d status=%d body=%q", count, recorder.Code, recorder.Body.String())
	}
}

func TestSQLTransactionRollsBackWhenCaddyHandlerReturnsError(t *testing.T) {
	want := errors.New("route failed")
	handler, db := transactionTestHandler(t, http.StatusOK, want)
	recorder := httptest.NewRecorder()
	err := handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/items", nil), nil)
	if !errors.Is(err, want) {
		t.Fatalf("error=%v, want inner Caddy handler error", err)
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM items`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 || recorder.Body.Len() != 0 {
		t.Fatalf("count=%d response=%q", count, recorder.Body.String())
	}
}

func TestSQLTransactionRejectsRetriesAndInvalidRollbackStatus(t *testing.T) {
	handler := &SQLTransactionHandler{Database: "db", Route: &caddyhttp.Subroute{Routes: caddyhttp.RouteList{{}}}, Retries: 1}
	if err := handler.Validate(); err == nil || !strings.Contains(err.Error(), "retries") {
		t.Fatalf("retries validation error=%v", err)
	}
	handler.Retries = 0
	handler.RollbackStatus = 399
	if err := handler.Validate(); err == nil {
		t.Fatal("rollback_status below 400 accepted")
	}
}
