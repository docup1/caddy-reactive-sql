package reactivesql

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
	"github.com/docup1/caddy-reactive-sql/internal/database"
)

func transactionTestHandler(t *testing.T, status int) (*SQLTransactionHandler, *sql.DB) {
	t.Helper()
	db, err := database.Open(context.Background(), database.Config{Name: "local", Driver: "sqlite", DSN: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE items (id INTEGER PRIMARY KEY, name TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	app := &App{databases: map[string]*sql.DB{"local": db}, Databases: map[string]database.Config{"local": {Name: "local", Driver: "sqlite", DSN: ":memory:", MaxConnections: 1}}}
	query := &SQLQueryHandler{Name: "inserted", Query: `INSERT INTO items(name) VALUES ('persist me')`, Database: "local", ResultMode: "none", app: app}
	respond := caddyhttp.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) error {
		w.WriteHeader(status)
		_, err := w.Write([]byte("response"))
		return err
	})
	route := &caddyhttp.Subroute{Routes: caddyhttp.RouteList{{Handlers: []caddyhttp.MiddlewareHandler{query, transactionTestMiddleware{status: status}}}}}
	handler := &SQLTransactionHandler{Database: "local", Route: route, app: app}
	handler.routeHandler = caddyhttp.HandlerFunc(func(w http.ResponseWriter, r *http.Request) error { return query.ServeHTTP(w, r, respond) })
	t.Cleanup(func() { _ = db.Close() })
	return handler, db
}

type transactionTestMiddleware struct{ status int }

func (h transactionTestMiddleware) ServeHTTP(w http.ResponseWriter, _ *http.Request, _ caddyhttp.Handler) error {
	w.WriteHeader(h.status)
	_, err := w.Write([]byte("response"))
	return err
}

func TestSQLTransactionCommitsBeforeWritingBufferedResponse(t *testing.T) {
	handler, db := transactionTestHandler(t, http.StatusCreated)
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
	handler, db := transactionTestHandler(t, http.StatusBadRequest)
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
	handler, db := transactionTestHandler(t, http.StatusOK)
	handler.routeHandler = caddyhttp.HandlerFunc(func(w http.ResponseWriter, r *http.Request) error {
		return handler.Route.Routes[0].Handlers[0].(*SQLQueryHandler).ServeHTTP(w, r, caddyhttp.HandlerFunc(func(http.ResponseWriter, *http.Request) error { return errors.New("route failed") }))
	})
	recorder := httptest.NewRecorder()
	err := handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/items", nil), nil)
	if err == nil || err.Error() != "route failed" {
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
