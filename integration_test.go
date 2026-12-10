package reactivesql

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/docup1/caddy-reactive-sql/internal/database"
	"github.com/docup1/caddy-reactive-sql/internal/registry"
	"github.com/docup1/caddy-reactive-sql/internal/transaction"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func integrationApp(t *testing.T) (*App, *pgxpool.Pool) {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL to run PostgreSQL integration tests")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	if err = pool.Ping(ctx); err != nil {
		pool.Close()
		t.Fatal(err)
	}
	app := &App{pool: pool, scheduler: registry.New(registry.Options{Workers: 4, Debounce: 15 * time.Millisecond})}
	processGenerations.Register(app.scheduler)
	t.Cleanup(func() { processGenerations.Unregister(app.scheduler); app.scheduler.Stop(); pool.Close() })
	return app, pool
}

func TestNamedParameterAdapterPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL to run PostgreSQL adapter integration tests")
	}
	db, err := database.Open(context.Background(), database.Config{Name: "primary", Driver: "postgres", DSN: dsn})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	query, args, err := database.RewriteNamedParameters(`SELECT :id::int8 AS id, :text AS value`, "postgres", map[string]any{"id": int64(7), "text": `x'); DROP TABLE items; --`})
	if err != nil {
		t.Fatal(err)
	}
	var id int64
	var value string
	if err := db.QueryRowContext(context.Background(), query, args...).Scan(&id, &value); err != nil {
		t.Fatal(err)
	}
	if id != 7 || value != `x'); DROP TABLE items; --` {
		t.Fatalf("query returned (%d, %q)", id, value)
	}
}
func integrationTable(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	name := "rsq_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := pool.Exec(context.Background(), `CREATE TABLE `+name+` (id bigserial PRIMARY KEY, value text)`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DROP TABLE IF EXISTS `+name) })
	return name
}
func TestSQLHandlerBindsUntrustedBodyAsValue(t *testing.T) {
	app, pool := integrationApp(t)
	table := integrationTable(t, pool)
	value := `x'); DROP TABLE ` + table + `; --`
	handler := &SQLHandler{Query: `INSERT INTO ` + table + `(value) VALUES ($1) RETURNING value`, Params: []Param{{Source: "body.value", Type: "text"}}, Result: "row", Status: 201, app: app}
	body, _ := json.Marshal(map[string]string{"value": value})
	req := httptest.NewRequest(http.MethodPost, "/mutate", strings.NewReader(string(body)))
	rec := httptest.NewRecorder()
	_ = handler.ServeHTTP(rec, req, nil)
	if rec.Code != 201 {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var result map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result["value"] != value {
		t.Fatalf("value=%q want %q", result["value"], value)
	}
	var stored string
	if err := pool.QueryRow(context.Background(), `SELECT value FROM `+table).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != value {
		t.Fatalf("stored=%q want %q", stored, value)
	}
}

func TestSQLHandlerBindsCaddyPlaceholderAsTypedParameter(t *testing.T) {
	app, _ := integrationApp(t)
	replacer := caddy.NewReplacer()
	replacer.Set("http.auth.user.id", "123e4567-e89b-12d3-a456-426614174000")
	handler := &SQLHandler{Query: `SELECT $1::uuid`, Params: []Param{{Source: "{http.auth.user.id}", Type: "uuid"}}, Result: "scalar", app: app}
	request := httptest.NewRequest(http.MethodGet, "/placeholder", nil)
	request = request.WithContext(context.WithValue(request.Context(), caddy.ReplacerCtxKey, replacer))
	recorder := httptest.NewRecorder()
	_ = handler.ServeHTTP(recorder, request, nil)
	if recorder.Code != http.StatusOK || recorder.Body.String() != `"123e4567-e89b-12d3-a456-426614174000"` {
		t.Fatalf("placeholder request status=%d body=%s", recorder.Code, recorder.Body.String())
	}
}
func TestFailedFunctionRollsBackBothTablesWithoutTriggeringRefresh(t *testing.T) {
	app, pool := integrationApp(t)
	first, second := integrationTable(t, pool), integrationTable(t, pool)
	fn := "rsq_fail_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	create := fmt.Sprintf(`CREATE FUNCTION %s() RETURNS integer LANGUAGE plpgsql AS $$ BEGIN INSERT INTO %s(value) VALUES ('first'); INSERT INTO %s(value) VALUES ('second'); RAISE EXCEPTION 'deliberate test failure'; END $$`, fn, first, second)
	if _, err := pool.Exec(context.Background(), create); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DROP FUNCTION IF EXISTS `+fn+`()`) })
	var refreshes atomic.Int32
	sub, _, err := app.scheduler.Subscribe(context.Background(), "app.example.com", "/events", "shared", nil, func(context.Context) ([]byte, error) { refreshes.Add(1); return []byte(`[]`), nil }, registry.EndpointLimits{})
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	handler := &SQLHandler{Query: `SELECT ` + fn + `()`, Result: "none", Triggers: []string{"/events"}, app: app}
	req := httptest.NewRequest(http.MethodPost, "http://app.example.com/fail", nil)
	rec := httptest.NewRecorder()
	_ = handler.ServeHTTP(rec, req, nil)
	if rec.Code != 500 {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var count int
	if err = pool.QueryRow(context.Background(), `SELECT (SELECT count(*) FROM `+first+`)+(SELECT count(*) FROM `+second+`)`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("failed function left %d rows", count)
	}
	time.Sleep(100 * time.Millisecond)
	if got := refreshes.Load(); got != 1 {
		t.Fatalf("failed transaction triggered refresh; calls=%d", got)
	}
}
func TestCommitRefreshesSSEAndReconnectGetsCurrentSnapshot(t *testing.T) {
	app, pool := integrationApp(t)
	table := integrationTable(t, pool)
	sse := &SSEHandler{Query: `SELECT count(*)::int8 AS count FROM ` + table, Scope: "shared", Heartbeat: caddyDuration(50 * time.Millisecond), MaxDuration: durationPointer(5 * time.Second), app: app}
	sql := &SQLHandler{Query: `INSERT INTO ` + table + `(value) VALUES ('saved') RETURNING id`, Result: "scalar", Triggers: []string{"/events"}, app: app}
	mux := http.NewServeMux()
	mux.HandleFunc("/events", func(w http.ResponseWriter, r *http.Request) { _ = sse.ServeHTTP(w, r, nil) })
	mux.HandleFunc("/mutate", func(w http.ResponseWriter, r *http.Request) { _ = sql.ServeHTTP(w, r, nil) })
	server := httptest.NewServer(mux)
	defer server.Close()
	client := server.Client()
	stream, err := client.Get(server.URL + "/events")
	if err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(stream.Body)
	if data := readSSEData(t, reader); data != `[{"count":"0"}]` {
		t.Fatalf("initial snapshot=%s", data)
	}
	if got := pool.Stat().AcquiredConns(); got != 0 {
		t.Fatalf("SSE connection retained PostgreSQL connection: %d acquired", got)
	}
	response, err := client.Post(server.URL+"/mutate", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != 200 {
		t.Fatalf("mutation status=%d", response.StatusCode)
	}
	if data := readSSEData(t, reader); data != `[{"count":"1"}]` {
		t.Fatalf("refreshed snapshot=%s", data)
	}
	stream.Body.Close()
	reconnect, err := client.Get(server.URL + "/events")
	if err != nil {
		t.Fatal(err)
	}
	if data := readSSEData(t, bufio.NewReader(reconnect.Body)); data != `[{"count":"1"}]` {
		t.Fatalf("reconnect snapshot=%s", data)
	}
	reconnect.Body.Close()
}
func readSSEData(t *testing.T, r *bufio.Reader) string {
	t.Helper()
	timer := time.After(2 * time.Second)
	data := ""
	for {
		line := make(chan string, 1)
		go func() {
			value, err := r.ReadString('\n')
			if err != nil {
				line <- ""
			} else {
				line <- value
			}
		}()
		select {
		case value := <-line:
			if value == "" {
				t.Fatal("SSE stream closed before snapshot")
			}
			if strings.HasPrefix(value, "data: ") {
				data = strings.TrimSpace(strings.TrimPrefix(value, "data: "))
			}
			if value == "\n" && data != "" {
				return data
			}
		case <-timer:
			t.Fatal("timed out waiting for SSE event")
		}
	}
}
func TestOneThousandSSESubscribersDoNotHoldDatabaseConnections(t *testing.T) {
	app, pool := integrationApp(t)
	table := integrationTable(t, pool)
	refresh := func(ctx context.Context) ([]byte, error) {
		return transaction.Execute(ctx, pool, transaction.Options{ReadOnly: true}, `SELECT count(*)::int8 AS count FROM `+table, nil, "rows")
	}
	subs := make([]*registry.Subscription, 0, 1000)
	for i := 0; i < 1000; i++ {
		sub, _, err := app.scheduler.Subscribe(context.Background(), "app.example.com", "/many", "shared", nil, refresh, registry.EndpointLimits{})
		if err != nil {
			t.Fatalf("subscriber %d: %v", i, err)
		}
		subs = append(subs, sub)
	}
	defer func() {
		for _, sub := range subs {
			sub.Close()
		}
	}()
	if got := app.scheduler.GroupCount("app.example.com", "/many"); got != 1 {
		t.Fatalf("refresh groups=%d want 1", got)
	}
	if got := app.scheduler.Stats().Subscribers; got != 1000 {
		t.Fatalf("active subscribers=%d want 1000", got)
	}
	if got := pool.Stat().AcquiredConns(); got != 0 {
		t.Fatalf("SSE subscribers retained %d PostgreSQL connections", got)
	}
}

func TestTransactionRetriesSerializationFailureAsWholeUnit(t *testing.T) {
	app, pool := integrationApp(t)
	seq := "rsq_seq_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	fn := "rsq_retry_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := pool.Exec(context.Background(), `CREATE SEQUENCE `+seq); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DROP SEQUENCE IF EXISTS `+seq) })
	create := fmt.Sprintf(`CREATE FUNCTION %s() RETURNS bigint LANGUAGE plpgsql AS $$ DECLARE n bigint; BEGIN n:=nextval('%s'); IF n=1 THEN RAISE EXCEPTION 'retry me' USING ERRCODE='40001'; END IF; RETURN n; END $$`, fn, seq)
	if _, err := pool.Exec(context.Background(), create); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DROP FUNCTION IF EXISTS `+fn+`()`) })
	var refreshes atomic.Int32
	sub, _, err := app.scheduler.Subscribe(context.Background(), "app.example.com", "/retry", "shared", nil, func(context.Context) ([]byte, error) { refreshes.Add(1); return []byte(`[]`), nil }, registry.EndpointLimits{})
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	handler := &SQLHandler{Query: `SELECT ` + fn + `()`, Result: "scalar", Triggers: []string{"/retry"}, Transaction: TransactionConfig{Retries: 1, Timeout: caddyDuration(2 * time.Second)}, app: app}
	rec := httptest.NewRecorder()
	_ = handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "http://app.example.com/retry", nil), nil)
	if rec.Code != 200 || rec.Body.String() != `"2"` {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && refreshes.Load() < 2 {
		time.Sleep(5 * time.Millisecond)
	}
	if got := refreshes.Load(); got != 2 {
		t.Fatalf("refreshes=%d want one post-commit refresh after initial snapshot", got)
	}
}

func TestSQLHandlerRefreshesEveryTriggerAfterCommit(t *testing.T) {
	app, pool := integrationApp(t)
	table := integrationTable(t, pool)
	host := "two-trigger.example"
	refresh := func(ctx context.Context) ([]byte, error) {
		return transaction.Execute(ctx, pool, transaction.Options{ReadOnly: true}, `SELECT count(*)::int8 AS count FROM `+table, nil, "rows")
	}
	a, _, err := app.scheduler.Subscribe(context.Background(), host, "/one", "shared", nil, refresh, registry.EndpointLimits{})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, _, err := app.scheduler.Subscribe(context.Background(), host, "/two", "shared", nil, refresh, registry.EndpointLimits{})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	handler := &SQLHandler{Query: `INSERT INTO ` + table + `(value) VALUES ('committed') RETURNING id`, Result: "scalar", Triggers: []string{"/one", "/two"}, app: app}
	recorder := httptest.NewRecorder()
	_ = handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "http://"+host+"/write", nil), nil)
	if recorder.Code != http.StatusOK {
		t.Fatalf("mutation status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	for name, events := range map[string]<-chan registry.Event{"first": a.Events(), "second": b.Events()} {
		select {
		case event := <-events:
			if event.Kind != "snapshot" || string(event.Data) != `[{"count":"1"}]` {
				t.Fatalf("%s trigger event=%#v", name, event)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%s trigger did not refresh after committed mutation", name)
		}
	}
}

func TestSSEMaxDurationClosesStreamAndSubscription(t *testing.T) {
	app, pool := integrationApp(t)
	table := integrationTable(t, pool)
	duration := caddyDuration(100 * time.Millisecond)
	sse := &SSEHandler{Query: `SELECT count(*)::int8 AS count FROM ` + table, Scope: "shared", Heartbeat: caddyDuration(10 * time.Millisecond), MaxDuration: &duration, app: app}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _ = sse.ServeHTTP(w, r, nil) }))
	defer server.Close()
	response, err := server.Client().Get(server.URL + "/events")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err = io.Copy(io.Discard, response.Body)
	response.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("SSE stream took %s to close after max_duration", elapsed)
	}
	if _, subscribers := app.scheduler.Counts(); subscribers != 0 {
		t.Fatalf("max_duration left %d active subscribers", subscribers)
	}
}
