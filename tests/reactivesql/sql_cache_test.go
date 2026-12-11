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
)

func newTestSQLCache(t *testing.T, ctx caddy.Context, accessKey string, public bool, resource string, resourceKeys []params.Binding, origin func(http.ResponseWriter, *http.Request)) *SQLCacheHandler {
	t.Helper()
	route := &caddyhttp.Subroute{Routes: caddyhttp.RouteList{{Handlers: []caddyhttp.MiddlewareHandler{
		middleware(func(w http.ResponseWriter, r *http.Request) error {
			origin(w, r)
			return nil
		}),
	}}}}
	handler := &SQLCacheHandler{
		Store: "memory", Database: "local", TTL: caddy.Duration(time.Minute), AccessKey: accessKey,
		Public: public, ETag: "strong", Resource: resource, ResourceKeys: resourceKeys, Route: route,
	}
	provision(t, ctx, handler)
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
	_, ctx, _ := testSQLiteApp(t)
	var calls atomic.Int32
	handler := newTestSQLCache(t, ctx, "{http.auth.user.id}", false, "", nil, func(w http.ResponseWriter, _ *http.Request) {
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
	_, ctx, _ := testSQLiteApp(t)
	var calls atomic.Int32
	handler := newTestSQLCache(t, ctx, "{http.auth.user.id}", false, "", nil, func(w http.ResponseWriter, _ *http.Request) {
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
	_, ctx, _ := testSQLiteApp(t)
	var calls atomic.Int32
	handler := newTestSQLCache(t, ctx, "", true, "", nil, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, calls.Add(1))
	})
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
	_, ctx, db := testSQLiteApp(t)
	if _, err := db.Exec(`INSERT INTO projects(id,title) VALUES (1,'before')`); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	handler := newTestSQLCache(t, ctx, "{http.auth.user.id}", false, "project", []params.Binding{{Field: "id", Source: "literal.1"}}, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, "result-%d", calls.Add(1))
	})
	request := cacheRequest("alice", nil)
	first := httptest.NewRecorder()
	if err := handler.ServeHTTP(first, request, nil); err != nil {
		t.Fatal(err)
	}
	update := &SQLQueryHandler{
		Name: "updated", Database: "local", Query: `UPDATE projects SET title=:title WHERE id=:id RETURNING id,title`,
		Binds:      []SQLBind{{Name: "id", Source: "query.id", Type: "int64"}, {Name: "title", Source: "literal.changed", Type: "text"}},
		ResultMode: "row", Model: "project",
		Invalidate: []InvalidationSpec{{Resource: "project", Keys: []params.Binding{{Field: "id", Source: "result.updated.id"}}}},
	}
	provision(t, ctx, update)
	if err := update.ServeHTTP(httptest.NewRecorder(), cacheRequest("alice", nil), nil); err != nil {
		t.Fatal(err)
	}
	second := httptest.NewRecorder()
	if err := handler.ServeHTTP(second, cacheRequest("alice", nil), nil); err != nil {
		t.Fatal(err)
	}
	if first.Body.String() != "result-1" || second.Body.String() != "result-2" || calls.Load() != 2 {
		t.Fatalf("before=%q after=%q origin calls=%d", first.Body.String(), second.Body.String(), calls.Load())
	}
}

func TestSQLCacheSuppliesDatabaseToNestedSQLQuery(t *testing.T) {
	_, ctx, db := testSQLiteApp(t)
	if _, err := db.Exec(`INSERT INTO projects(id,title) VALUES (7,'cached')`); err != nil {
		t.Fatal(err)
	}
	query := &SQLQueryHandler{
		Name: "item", Query: `SELECT id,title FROM projects WHERE id=:id`,
		Binds: []SQLBind{{Name: "id", Source: "query.id", Type: "int64"}}, ResultMode: "row", Model: "project",
	}
	provision(t, ctx, query)
	var originCalls atomic.Int32
	response := middleware(func(w http.ResponseWriter, r *http.Request) error {
		originCalls.Add(1)
		replacer := r.Context().Value(caddy.ReplacerCtxKey).(*caddy.Replacer)
		body, _ := replacer.Get("http.vars.sql.item.json")
		w.Header().Set("Content-Type", "application/json")
		_, err := fmt.Fprint(w, body)
		return err
	})
	handler := &SQLCacheHandler{
		Store: "memory", Database: "local", TTL: caddy.Duration(time.Minute), Public: true,
		Route: &caddyhttp.Subroute{Routes: caddyhttp.RouteList{{Handlers: []caddyhttp.MiddlewareHandler{query, response}}}},
	}
	provision(t, ctx, handler)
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
