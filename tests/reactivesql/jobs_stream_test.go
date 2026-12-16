package reactivesql

import (
	"bufio"
	"fmt"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/docup1/caddy-reactive-sql/internal/params"
)

func TestJobInvalidatesOnlyMatchingResourcesAcrossHosts(t *testing.T) {
	app, ctx := startJobAppContext(t, jobDatabase(t), testJob(`UPDATE games SET state='done' WHERE id=1 AND state='due' RETURNING id`, time.Second))
	stream := &SQLSSEHandler{
		Database: "primary", Resource: "game", Keys: []params.Binding{{Field: "id", Source: "query.id"}},
		Query: `SELECT id,state FROM games WHERE id=:id`, Binds: []SQLBind{{Name: "id", Source: "query.id", Type: "int64"}},
		Model: "game", Scope: "private", Heartbeat: caddy.Duration(30 * time.Millisecond),
	}
	provision(t, ctx, stream)
	var calls atomic.Int32
	cache := &SQLCacheHandler{Store: "memory", Database: "primary", TTL: caddy.Duration(time.Minute), Public: true,
		Resource: "game", ResourceKeys: []params.Binding{{Field: "id", Source: "query.id"}},
		Route: cacheTestRoute(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, calls.Add(1)) }),
	}
	provision(t, ctx, cache)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := stream.ServeHTTP(w, r, nil); err != nil {
			http.Error(w, "stream failed", 500)
		}
	}))
	defer server.Close()
	subscribe := func(host, id string) (*http.Response, *bufio.Reader) {
		req, _ := http.NewRequest(http.MethodGet, server.URL+"/events?id="+id, nil)
		req.Host = host
		resp, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp, bufio.NewReader(resp.Body)
	}
	first, firstReader := subscribe("one.test", "1")
	defer first.Body.Close()
	second, secondReader := subscribe("two.test", "2")
	defer second.Body.Close()
	third, thirdReader := subscribe("two.test.", "1")
	defer third.Body.Close()
	for _, reader := range []*bufio.Reader{firstReader, secondReader, thirdReader} {
		if got := readSSEData(t, reader); !strings.Contains(got, `"state":"due"`) {
			t.Fatalf("initial snapshot %s", got)
		}
	}
	cacheRequest := func(host, id string) string {
		req := httptest.NewRequest(http.MethodGet, "http://"+host+"/cache?id="+id, nil)
		rec := httptest.NewRecorder()
		if err := cache.ServeHTTP(rec, req, nil); err != nil {
			t.Fatal(err)
		}
		return rec.Body.String()
	}
	a, b, c := cacheRequest("one.test", "1"), cacheRequest("two.test", "2"), cacheRequest("two.test.", "1")
	for _, reader := range []*bufio.Reader{firstReader, thirdReader} {
		if got := readSSEData(t, reader); !strings.Contains(got, `"state":"done"`) {
			t.Fatalf("updated snapshot %s", got)
		}
	}
	assertNoSSEData(t, secondReader, 100*time.Millisecond)
	if got := cacheRequest("one.test", "1"); got == a {
		t.Fatal("first host cache was not invalidated")
	}
	if got := cacheRequest("two.test.", "1"); got == c {
		t.Fatal("second host cache was not invalidated")
	}
	if got := cacheRequest("two.test", "2"); got != b {
		t.Fatal("unaffected cache was invalidated")
	}
	var state string
	if err := app.Database("primary").QueryRow("SELECT state FROM games WHERE id=2").Scan(&state); err != nil || state != "due" {
		t.Fatalf("unaffected state=%q err=%v", state, err)
	}
}

func cacheTestRoute(origin func(http.ResponseWriter, *http.Request)) *caddyhttp.Subroute {
	return &caddyhttp.Subroute{Routes: caddyhttp.RouteList{{Handlers: []caddyhttp.MiddlewareHandler{
		middleware(func(w http.ResponseWriter, r *http.Request) error { origin(w, r); return nil }),
	}}}}
}
