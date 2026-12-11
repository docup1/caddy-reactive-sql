package reactivesql

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
	"github.com/docup1/caddy-reactive-sql/internal/params"
	"github.com/docup1/caddy-reactive-sql/internal/sqlcache"
)

func newTestSQLCache(app *App, accessKey string, origin func(http.ResponseWriter, *http.Request)) *SQLCacheHandler {
	handler := &SQLCacheHandler{
		Store: "memory", TTL: caddy.Duration(time.Minute), AccessKey: accessKey, ETag: "strong",
		Route: &caddyhttp.Subroute{Routes: caddyhttp.RouteList{{}}}, app: app,
	}
	handler.routeHandler = caddyhttp.HandlerFunc(func(w http.ResponseWriter, r *http.Request) error {
		origin(w, r)
		return nil
	})
	return handler
}

func cacheRequest(user string, headers http.Header) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "http://api.example.test/items?id=1", nil)
	if headers != nil {
		r.Header = headers.Clone()
	}
	replacer := caddy.NewReplacer()
	replacer.Set("http.auth.user.id", user)
	return r.WithContext(context.WithValue(r.Context(), caddy.ReplacerCtxKey, replacer))
}

func TestSQLCacheServesConditionalETagFromHit(t *testing.T) {
	app := &App{caches: map[string]*sqlcache.Store{"memory": sqlcache.New(10, 1<<20)}}
	var calls atomic.Int32
	handler := newTestSQLCache(app, "{http.auth.user.id}", func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"item":1}`))
	})
	first := httptest.NewRecorder()
	if err := handler.ServeHTTP(first, cacheRequest("alice", nil), nil); err != nil {
		t.Fatal(err)
	}
	etag := first.Header().Get("ETag")
	if etag == "" {
		t.Fatal("strong ETag was not generated")
	}
	conditionalHeaders := make(http.Header)
	conditionalHeaders.Set("If-None-Match", etag)
	second := httptest.NewRecorder()
	if err := handler.ServeHTTP(second, cacheRequest("alice", conditionalHeaders), nil); err != nil {
		t.Fatal(err)
	}
	if second.Code != http.StatusNotModified || second.Body.Len() != 0 {
		t.Fatalf("conditional response status=%d body=%q", second.Code, second.Body.String())
	}
	if calls.Load() != 1 {
		t.Fatalf("origin calls=%d, want one cache fill", calls.Load())
	}
}

func TestSQLCachePartitionsPersonalEntriesByAccessKey(t *testing.T) {
	app := &App{caches: map[string]*sqlcache.Store{"memory": sqlcache.New(10, 1<<20)}}
	var calls atomic.Int32
	handler := newTestSQLCache(app, "{http.auth.user.id}", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, "result-%d", calls.Add(1))
	})
	for _, user := range []string{"alice", "bob", "alice"} {
		recorder := httptest.NewRecorder()
		if err := handler.ServeHTTP(recorder, cacheRequest(user, nil), nil); err != nil {
			t.Fatal(err)
		}
		want := "result-1"
		if user == "bob" {
			want = "result-2"
		}
		if recorder.Body.String() != want {
			t.Fatalf("user %s received %q, want %q", user, recorder.Body.String(), want)
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("origin calls=%d, want separate fill per user", calls.Load())
	}
}

func TestPublicSQLCacheBypassesCredentials(t *testing.T) {
	app := &App{caches: map[string]*sqlcache.Store{"memory": sqlcache.New(10, 1<<20)}}
	var calls atomic.Int32
	handler := &SQLCacheHandler{Store: "memory", TTL: caddy.Duration(time.Minute), Public: true, Route: &caddyhttp.Subroute{Routes: caddyhttp.RouteList{{}}}, app: app}
	handler.routeHandler = caddyhttp.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) error { _, _ = fmt.Fprint(w, calls.Add(1)); return nil })
	for i := 0; i < 2; i++ {
		r := cacheRequest("", nil)
		r.Header.Set("Authorization", "Bearer private")
		if err := handler.ServeHTTP(httptest.NewRecorder(), r, nil); err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("public authenticated request was cached, calls=%d", calls.Load())
	}
}

func TestSQLCacheIsInvalidatedByCommittedResourceKey(t *testing.T) {
	app := &App{
		caches:    map[string]*sqlcache.Store{"memory": sqlcache.New(10, 1<<20)},
		Resources: map[string]ResourceDefinition{"project": {Name: "project", Keys: []ResourceKey{{Name: "id", Type: "text"}}}},
	}
	registerCacheApp(app)
	defer unregisterCacheApp(app)
	var calls atomic.Int32
	handler := newTestSQLCache(app, "{http.auth.user.id}", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, "result-%d", calls.Add(1))
	})
	handler.Resource = "project"
	handler.ResourceKeys = []params.Binding{{Field: "id", Source: "literal.1"}}
	handler.database = "local"
	request := cacheRequest("alice", nil)
	first := httptest.NewRecorder()
	if err := handler.ServeHTTP(first, request, nil); err != nil {
		t.Fatal(err)
	}
	app.applyInvalidations(request, "local", []resourceInvalidation{{Resource: "project", Keys: map[string]any{"id": "1"}}})
	second := httptest.NewRecorder()
	if err := handler.ServeHTTP(second, cacheRequest("alice", nil), nil); err != nil {
		t.Fatal(err)
	}
	if first.Body.String() != "result-1" || second.Body.String() != "result-2" || calls.Load() != 2 {
		t.Fatalf("before=%q after=%q origin calls=%d", first.Body.String(), second.Body.String(), calls.Load())
	}
}

func TestSQLCacheSuppliesDatabaseToNestedSQLQuery(t *testing.T) {
	app, db := testSQLiteApp(t)
	app.caches = map[string]*sqlcache.Store{"memory": sqlcache.New(10, 1<<20)}
	if _, err := db.Exec(`INSERT INTO projects(id,title) VALUES (7,'cached')`); err != nil {
		t.Fatal(err)
	}
	query := &SQLQueryHandler{
		Name: "item", Query: `SELECT id,title FROM projects WHERE id=:id`,
		Binds: []SQLBind{{Name: "id", Source: "query.id", Type: "int64"}}, ResultMode: "row", Model: "project", app: app,
	}
	handler := &SQLCacheHandler{
		Store: "memory", Database: "local", TTL: caddy.Duration(time.Minute), Public: true,
		Route: &caddyhttp.Subroute{Routes: caddyhttp.RouteList{{}}}, app: app, database: "local",
	}
	var originCalls atomic.Int32
	handler.routeHandler = caddyhttp.HandlerFunc(func(w http.ResponseWriter, r *http.Request) error {
		originCalls.Add(1)
		return query.ServeHTTP(w, r, caddyhttp.HandlerFunc(func(w http.ResponseWriter, r *http.Request) error {
			replacer := r.Context().Value(caddy.ReplacerCtxKey).(*caddy.Replacer)
			body, _ := replacer.Get("http.vars.sql.item.json")
			w.Header().Set("Content-Type", "application/json")
			_, err := fmt.Fprint(w, body)
			return err
		}))
	})
	for i := 0; i < 2; i++ {
		response := httptest.NewRecorder()
		request := cacheRequest("", nil)
		request.URL.RawQuery = "id=7"
		if err := handler.ServeHTTP(response, request, nil); err != nil {
			t.Fatal(err)
		}
		if response.Code != http.StatusOK || response.Body.String() != `{"id":"7","title":"cached"}` {
			t.Fatalf("response %d status=%d body=%s", i, response.Code, response.Body.String())
		}
	}
	if originCalls.Load() != 1 {
		t.Fatalf("nested route calls=%d, want one cache fill", originCalls.Load())
	}
}
