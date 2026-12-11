package reactivesql

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
	"github.com/docup1/caddy-reactive-sql/internal/params"
)

func TestInputAndQueryHandlersComposeAsCaddyMiddleware(t *testing.T) {
	for _, driver := range integrationDrivers() {
		t.Run(driver, func(t *testing.T) { testInputAndQueryHandlers(t, driver) })
	}
}

func testInputAndQueryHandlers(t *testing.T, driver string) {
	_, ctx, _ := testSQLApp(t, driver)
	input := &SQLInputHandler{Name: "create", Model: "create", Binds: []params.Binding{{Field: "title", Source: "body.title"}}}
	query := &SQLQueryHandler{Name: "insert", Database: "local", Query: `INSERT INTO projects(title) VALUES (:title) RETURNING id, title`, Binds: []SQLBind{{Name: "title", Source: "input.create.title"}}, ResultMode: "row", Model: "project", Expose: []string{"id"}}
	provision(t, ctx, input, query)
	request := httptest.NewRequest(http.MethodPost, "/projects", strings.NewReader(`{"title":"x'); DROP TABLE projects; --"}`))
	request = request.WithContext(context.WithValue(request.Context(), caddyhttp.VarsCtxKey, make(map[string]any)))
	request = request.WithContext(context.WithValue(request.Context(), caddy.ReplacerCtxKey, caddy.NewReplacer()))
	recorder := httptest.NewRecorder()
	terminal := caddyhttp.HandlerFunc(func(w http.ResponseWriter, r *http.Request) error {
		replacer := r.Context().Value(caddy.ReplacerCtxKey).(*caddy.Replacer)
		value, ok := replacer.Get("http.vars.sql.insert.json")
		if !ok {
			t.Fatal("sql_query did not publish its canonical JSON placeholder")
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, err := w.Write([]byte(fmt.Sprint(value)))
		return err
	})
	if err := input.ServeHTTP(recorder, request, caddyhttp.HandlerFunc(func(w http.ResponseWriter, r *http.Request) error {
		return query.ServeHTTP(w, r, terminal)
	})); err != nil {
		t.Fatal(err)
	}
	if recorder.Code != http.StatusCreated {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	var got map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal response %q: %v", recorder.Body.String(), err)
	}
	if got["id"] != "1" || got["title"] != `x'); DROP TABLE projects; --` {
		t.Fatalf("unexpected JSON body: %s", recorder.Body.String())
	}
	if value := caddyhttp.GetVar(request.Context(), "sql.insert.row_count"); value != int64(1) {
		t.Fatalf("row_count variable=%#v", value)
	}
}

func TestInputHandlerReturnsSafeCaddyErrorForInvalidModel(t *testing.T) {
	_, ctx, _ := testSQLiteApp(t)
	handler := &SQLInputHandler{Name: "create", Model: "create", Binds: []params.Binding{{Field: "title", Source: "body.title"}}}
	provision(t, ctx, handler)
	request := httptest.NewRequest(http.MethodPost, "/projects", strings.NewReader(`{"title":1}`))
	request = request.WithContext(context.WithValue(request.Context(), caddyhttp.VarsCtxKey, make(map[string]any)))
	err := handler.ServeHTTP(httptest.NewRecorder(), request, caddyhttp.HandlerFunc(func(http.ResponseWriter, *http.Request) error {
		t.Fatal("invalid input reached next handler")
		return nil
	}))
	if err == nil {
		t.Fatal("expected Caddy error")
	}
	var handlerErr caddyhttp.HandlerError
	if !errors.As(err, &handlerErr) || handlerErr.StatusCode != http.StatusBadRequest {
		t.Fatalf("error=%v, want safe 400 Caddy error", err)
	}
}

func TestSQLQueryUsesOnlyAllowlistedDynamicIdentifiers(t *testing.T) {
	for _, driver := range integrationDrivers() {
		t.Run(driver, func(t *testing.T) { testAllowlistedIdentifiers(t, driver) })
	}
}

func testAllowlistedIdentifiers(t *testing.T, driver string) {
	_, ctx, db := testSQLApp(t, driver)
	if _, err := db.Exec(`INSERT INTO projects(id,title) VALUES (1,'safe')`); err != nil {
		t.Fatal(err)
	}
	handler := &SQLQueryHandler{
		Name: "lookup", Database: "local", Query: `SELECT id,title FROM {{identifier:table}} WHERE id=:id`,
		Identifiers: []SQLIdentifier{{Name: "table", Source: "query.table", Allowed: []string{"projects", "archived_projects"}}},
		Binds:       []SQLBind{{Name: "id", Source: "query.id", Type: "int64"}}, ResultMode: "row", Model: "project",
	}
	provision(t, ctx, handler)
	request := httptest.NewRequest(http.MethodGet, "/projects?table=projects&id=1", nil)
	replacer := caddy.NewReplacer()
	request = request.WithContext(context.WithValue(request.Context(), caddy.ReplacerCtxKey, replacer))
	response := httptest.NewRecorder()
	if err := handler.ServeHTTP(response, request, nil); err != nil {
		t.Fatal(err)
	}
	result, ok := replacer.Get("http.vars.sql.lookup.json")
	if !ok || result != `{"id":"1","title":"safe"}` {
		t.Fatalf("allowlisted identifier result=%#v", result)
	}
	malicious := httptest.NewRequest(http.MethodGet, "/projects?table=projects%3B%20DROP%20TABLE%20projects&id=1", nil)
	err := handler.ServeHTTP(httptest.NewRecorder(), malicious, nil)
	var handlerErr caddyhttp.HandlerError
	if !errors.As(err, &handlerErr) || handlerErr.StatusCode != http.StatusBadRequest {
		t.Fatalf("unsafe identifier error=%v, want Caddy 400", err)
	}
	var count int
	if err := db.QueryRow(`SELECT count(*) FROM projects`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("unsafe identifier changed the table: count=%d err=%v", count, err)
	}
}
