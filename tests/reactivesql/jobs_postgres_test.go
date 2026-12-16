package reactivesql

import (
	"bufio"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/docup1/caddy-reactive-sql/internal/params"
)

func TestPostgresJobUpdatesIndependentSSEClients(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	table := fmt.Sprintf("reactive_job_games_%d", time.Now().UnixNano())
	if _, err = db.Exec("CREATE TABLE " + table + " (id bigint PRIMARY KEY, state text NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	defer db.Exec("DROP TABLE " + table)
	if _, err = db.Exec("INSERT INTO " + table + " VALUES (1,'waiting'),(2,'waiting'),(3,'waiting')"); err != nil {
		t.Fatal(err)
	}
	job := testJob("UPDATE "+table+" SET state='done' WHERE state='due' RETURNING id", time.Second)
	_, ctx := startJobAppDriver(t, "postgres", dsn, job)
	stream := &SQLSSEHandler{
		Database: "primary", Resource: "game", Keys: []params.Binding{{Field: "id", Source: "query.id"}},
		Query: "SELECT id,state FROM " + table + " WHERE id=:id",
		Binds: []SQLBind{{Name: "id", Source: "query.id", Type: "int64"}}, Model: "game", Scope: "private",
		Heartbeat: caddy.Duration(30 * time.Millisecond),
	}
	provision(t, ctx, stream)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := stream.ServeHTTP(w, r, nil); err != nil {
			http.Error(w, "stream failed", 500)
		}
	}))
	defer server.Close()
	subscribe := func(id string) (*http.Response, *bufio.Reader) {
		resp, err := server.Client().Get(server.URL + "/events?id=" + id)
		if err != nil {
			t.Fatal(err)
		}
		return resp, bufio.NewReader(resp.Body)
	}
	first, firstReader := subscribe("1")
	defer first.Body.Close()
	second, secondReader := subscribe("2")
	defer second.Body.Close()
	third, thirdReader := subscribe("3")
	defer third.Body.Close()
	for i, reader := range []*bufio.Reader{firstReader, secondReader, thirdReader} {
		got := readSSEData(t, reader)
		if !strings.Contains(got, fmt.Sprintf(`"id":"%d"`, i+1)) || !strings.Contains(got, `"state":"waiting"`) {
			t.Fatalf("initial snapshot %s", got)
		}
	}
	if _, err = db.Exec("UPDATE " + table + " SET state='due' WHERE id IN (1,2)"); err != nil {
		t.Fatal(err)
	}
	for i, reader := range []*bufio.Reader{firstReader, secondReader} {
		got := readSSEData(t, reader)
		if !strings.Contains(got, fmt.Sprintf(`"id":"%d"`, i+1)) || !strings.Contains(got, `"state":"done"`) {
			t.Fatalf("updated snapshot %s", got)
		}
	}
	assertNoSSEData(t, thirdReader, 100*time.Millisecond)
	var state string
	if err = db.QueryRow("SELECT state FROM " + table + " WHERE id=3").Scan(&state); err != nil || state != "waiting" {
		t.Fatalf("unaffected state=%q err=%v", state, err)
	}
}

func TestPostgresJobSuspendsAfterUncertainCommit(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	table := fmt.Sprintf("reactive_commit_%d", time.Now().UnixNano())
	function := table + "_trigger"
	if _, err = db.Exec("CREATE TABLE " + table + " (id bigint PRIMARY KEY, state text NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = db.Exec("DROP TABLE IF EXISTS " + table)
		_, _ = db.Exec("DROP FUNCTION IF EXISTS " + function + "()")
	})
	if _, err = db.Exec("INSERT INTO " + table + " VALUES (1,'due')"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("CREATE FUNCTION " + function + "() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN PERFORM pg_sleep(10); RETURN NEW; END $$"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("CREATE CONSTRAINT TRIGGER wait_at_commit AFTER UPDATE ON " + table + " DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION " + function + "()"); err != nil {
		t.Fatal(err)
	}
	job := testJob("UPDATE "+table+" SET state='done' WHERE state='due' RETURNING id", 50*time.Millisecond)
	app, ctx := startJobAppDriver(t, "postgres", dsn, job)
	var pid int
	awaitJob(t, func() bool {
		err := db.QueryRow("SELECT COALESCE((SELECT pid FROM pg_stat_activity WHERE datname=current_database() AND wait_event='PgSleep' AND query ILIKE '%commit%' AND pid<>pg_backend_pid() LIMIT 1),0)").Scan(&pid)
		return err == nil && pid != 0
	})
	var terminated bool
	if err = db.QueryRow("SELECT pg_terminate_backend($1)", pid).Scan(&terminated); err != nil || !terminated {
		t.Fatalf("terminate=%v err=%v", terminated, err)
	}
	awaitJob(t, func() bool { return jobMetric(t, ctx, "caddy_reactive_sql_job_errors_total") == 1 })
	time.Sleep(250 * time.Millisecond)
	if runs := jobMetric(t, ctx, "caddy_reactive_sql_job_runs_total"); runs != 1 {
		t.Fatalf("uncertain commit was retried: runs=%v", runs)
	}
	if err = app.Stop(); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("DROP TRIGGER wait_at_commit ON " + table); err != nil {
		t.Fatal(err)
	}
	resumed, _ := startJobAppDriver(t, "postgres", dsn, job)
	awaitJob(t, func() bool {
		var state string
		err := resumed.Database("primary").QueryRow("SELECT state FROM " + table + " WHERE id=1").Scan(&state)
		return err == nil && state == "done"
	})
}
