package reactivesql

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
	"github.com/docup1/caddy-reactive-sql/internal/params"
)

func TestSQLTransactionCommitsResponseBelowRollbackThreshold(t *testing.T) {
	for _, driver := range integrationDrivers() {
		t.Run(driver, func(t *testing.T) { testSQLTransactionCommit(t, driver) })
	}
}

func testSQLTransactionCommit(t *testing.T, driver string) {
	app, db := testSQLApp(t, driver)
	handler := transactionInsertHandler(app, http.StatusCreated, nil)
	response := httptest.NewRecorder()
	if err := handler.ServeHTTP(response, integrationRequest("/transaction"), nil); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusCreated || response.Body.String() != "created" {
		t.Fatalf("response status=%d body=%q", response.Code, response.Body.String())
	}
	var count int
	if err := db.QueryRow(`SELECT count(*) FROM projects`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("committed rows=%d, want 1", count)
	}
}

func TestSQLTransactionRollsBackOnStatusAndHandlerError(t *testing.T) {
	for _, driver := range integrationDrivers() {
		t.Run(driver, func(t *testing.T) { testSQLTransactionRollback(t, driver) })
	}
}

func testSQLTransactionRollback(t *testing.T, driver string) {
	app, db := testSQLApp(t, driver)
	for _, test := range []struct {
		name   string
		status int
		err    error
	}{
		{name: "rollback threshold", status: http.StatusConflict},
		{name: "handler error", status: http.StatusOK, err: caddyhttp.Error(http.StatusUnprocessableEntity, errors.New("validation_failed"))},
	} {
		t.Run(test.name, func(t *testing.T) {
			handler := transactionInsertHandler(app, test.status, test.err)
			response := httptest.NewRecorder()
			err := handler.ServeHTTP(response, integrationRequest("/transaction"), nil)
			if test.err != nil && err == nil {
				t.Fatal("expected handler error")
			}
			if test.err == nil && (err != nil || response.Code != test.status) {
				t.Fatalf("response status=%d err=%v", response.Code, err)
			}
			var count int
			if err := db.QueryRow(`SELECT count(*) FROM projects`).Scan(&count); err != nil {
				t.Fatal(err)
			}
			if count != 0 {
				t.Fatalf("rolled back request left %d rows", count)
			}
		})
	}
}

func TestSQLSSERefreshesOnlyTheInvalidatedResourceKey(t *testing.T) {
	for _, driver := range integrationDrivers() {
		t.Run(driver, func(t *testing.T) { testSQLSSEResourceKey(t, driver) })
	}
}

func testSQLSSEResourceKey(t *testing.T, driver string) {
	app, db := testSQLApp(t, driver)
	if _, err := db.Exec(`INSERT INTO projects(id,title) VALUES (1,'one'),(2,'two')`); err != nil {
		t.Fatal(err)
	}
	project, _ := app.Model("project")
	duration := caddyDuration(5 * time.Second)
	stream := &SQLSSEHandler{
		Database: "local", Resource: "project", Keys: []params.Binding{{Field: "id", Source: "query.id"}},
		Query: `SELECT id,title FROM projects WHERE id=:id`,
		Binds: []SQLBind{{Name: "id", Source: "query.id", Type: "int64"}}, Model: "project", Scope: "shared",
		Heartbeat: caddyDuration(30 * time.Millisecond), MaxDuration: &duration, app: app,
		query: `SELECT id,title FROM projects WHERE id=:id`, schema: &project,
	}
	update := &SQLQueryHandler{
		Name: "updated", Database: "local", Query: `UPDATE projects SET title=:title WHERE id=:id RETURNING id,title`,
		Binds:      []SQLBind{{Name: "id", Source: "query.id", Type: "int64"}, {Name: "title", Source: "literal.changed", Type: "text"}},
		ResultMode: "row", Model: "project", Invalidate: []InvalidationSpec{{Resource: "project", Keys: []params.Binding{{Field: "id", Source: "result.updated.id"}}}}, app: app, schema: &project,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/events/", func(w http.ResponseWriter, r *http.Request) {
		if err := stream.ServeHTTP(w, r, nil); err != nil {
			http.Error(w, "stream failed", http.StatusInternalServerError)
		}
	})
	mux.HandleFunc("/update", func(w http.ResponseWriter, r *http.Request) {
		if err := update.ServeHTTP(w, r, nil); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	client := server.Client()
	first, err := client.Get(server.URL + "/events/1?id=1")
	if err != nil {
		t.Fatal(err)
	}
	defer first.Body.Close()
	second, err := client.Get(server.URL + "/events/2?id=2")
	if err != nil {
		t.Fatal(err)
	}
	defer second.Body.Close()
	firstReader, secondReader := bufio.NewReader(first.Body), bufio.NewReader(second.Body)
	if got := readSSEData(t, firstReader); got != `[{"id":"1","title":"one"}]` {
		t.Fatalf("first initial snapshot=%s", got)
	}
	if got := readSSEData(t, secondReader); got != `[{"id":"2","title":"two"}]` {
		t.Fatalf("second initial snapshot=%s", got)
	}
	before := app.scheduler.Stats().Refreshes
	response, err := client.Get(server.URL + "/update?id=1")
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(response.Body)
		response.Body.Close()
		t.Fatalf("update status=%d body=%s", response.StatusCode, body)
	}
	response.Body.Close()
	if got := readSSEData(t, firstReader); got != `[{"id":"1","title":"changed"}]` {
		t.Fatalf("updated snapshot=%s", got)
	}
	deadline := time.Now().Add(time.Second)
	for app.scheduler.Stats().Refreshes == before && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := app.scheduler.Stats().Refreshes - before; got != 1 {
		t.Fatalf("resource key invalidation caused %d refreshes, want exactly one", got)
	}
}

func transactionInsertHandler(app *App, status int, routeErr error) *SQLTransactionHandler {
	query := &SQLQueryHandler{
		Name: "inserted", Query: `INSERT INTO projects(title) VALUES (:title)`,
		Binds: []SQLBind{{Name: "title", Source: "literal.transaction", Type: "text"}}, ResultMode: "none", app: app,
	}
	writeResponse := caddyhttp.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) error {
		if routeErr != nil {
			return routeErr
		}
		w.WriteHeader(status)
		_, err := fmt.Fprint(w, "created")
		return err
	})
	handler := &SQLTransactionHandler{
		Database: "local", Isolation: "read_committed", RollbackStatus: http.StatusBadRequest,
		Timeout: caddyDuration(time.Second), app: app,
	}
	handler.routeHandler = caddyhttp.HandlerFunc(func(w http.ResponseWriter, r *http.Request) error {
		return query.ServeHTTP(w, r, writeResponse)
	})
	return handler
}

func integrationRequest(path string) *http.Request {
	return httptest.NewRequest(http.MethodGet, "http://gateway.test"+path, strings.NewReader(""))
}

func readSSEData(t *testing.T, reader *bufio.Reader) string {
	t.Helper()
	timer := time.After(2 * time.Second)
	var data string
	for {
		lineCh := make(chan string, 1)
		go func() {
			line, err := reader.ReadString('\n')
			if err != nil {
				lineCh <- ""
				return
			}
			lineCh <- line
		}()
		select {
		case line := <-lineCh:
			if line == "" {
				t.Fatal("SSE stream closed before snapshot")
			}
			if strings.HasPrefix(line, "data: ") {
				data = strings.TrimSpace(strings.TrimPrefix(line, "data: "))
			}
			if line == "\n" && data != "" {
				return data
			}
		case <-timer:
			t.Fatal("timed out waiting for SSE event")
		}
	}
}
