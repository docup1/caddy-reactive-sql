package reactivesql

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/docup1/caddy-reactive-sql/internal/database"
	"github.com/docup1/caddy-reactive-sql/internal/model"
)

func startJobApp(t *testing.T, dsn string, job JobDefinition) *App {
	app, _ := startJobAppContext(t, dsn, job)
	return app
}

func startJobAppContext(t *testing.T, dsn string, job JobDefinition) (*App, caddy.Context) {
	t.Helper()
	return startJobAppDriver(t, "sqlite", dsn, job)
}

func startJobAppDriver(t *testing.T, driver, dsn string, job JobDefinition) (*App, caddy.Context) {
	t.Helper()
	definition := App{
		Databases:   map[string]database.Config{"primary": {Driver: driver, DSN: dsn}},
		Resources:   map[string]ResourceDefinition{"game": {Keys: []ResourceKey{{Name: "id", Type: "int64"}}}},
		Models:      map[string]model.Model{"game": {Fields: []model.Field{{Name: "id", Type: "int64", Required: true}, {Name: "state", Type: "text", Required: true}}}},
		CacheStores: map[string]CacheStoreDefinition{"memory": {}},
		Jobs:        map[string]JobDefinition{"timeouts": job},
	}
	return startConfiguredJobApp(t, definition)
}

func startConfiguredJobApp(t *testing.T, definition App) (*App, caddy.Context) {
	t.Helper()
	raw, err := json.Marshal(definition)
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := caddy.ProvisionContext(&caddy.Config{AppsRaw: map[string]json.RawMessage{appModuleID: raw}})
	if err != nil {
		t.Fatal(err)
	}
	module, err := ctx.App(appModuleID)
	if err != nil {
		t.Fatal(err)
	}
	app := module.(*App)
	_, cancel := caddy.NewContext(ctx)
	if err := app.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.Stop(); cancel() })
	return app, ctx
}

func jobDatabase(t *testing.T) string {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), "jobs.db")
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(`CREATE TABLE games (id INTEGER PRIMARY KEY, state TEXT NOT NULL); INSERT INTO games VALUES (1,'due'),(2,'due')`); err != nil {
		t.Fatal(err)
	}
	return dsn
}

func testJob(query string, interval time.Duration) JobDefinition {
	return JobDefinition{Database: "primary", Interval: caddy.Duration(interval), Query: query,
		Invalidate: []JobInvalidation{{Resource: "game", Keys: map[string]string{"id": "id"}}}}
}

func awaitJob(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("job condition not met before deadline")
}

func TestJobRunsAfterInterval(t *testing.T) {
	app := startJobApp(t, jobDatabase(t), testJob(`UPDATE games SET state='done' WHERE state='due' RETURNING id`, 500*time.Millisecond))
	count := func() int {
		var n int
		if err := app.Database("primary").QueryRow(`SELECT count(*) FROM games WHERE state='done'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(); n != 0 {
		t.Fatalf("job ran before interval: %d", n)
	}
	awaitJob(t, func() bool { return count() == 2 })
}

func TestJobRollsBackInvalidResourceKey(t *testing.T) {
	app := startJobApp(t, jobDatabase(t), testJob(`UPDATE games SET state='done' WHERE state='due' RETURNING 'invalid' AS id`, 30*time.Millisecond))
	time.Sleep(200 * time.Millisecond)
	var n int
	if err := app.Database("primary").QueryRow(`SELECT count(*) FROM games WHERE state='done'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("invalid result committed %d rows", n)
	}
}

func TestJobDoesNotOverlapWhileWaitingForConnection(t *testing.T) {
	app, ctx := startJobAppContext(t, jobDatabase(t), testJob(`UPDATE games SET state='done' WHERE state='due' RETURNING id`, 30*time.Millisecond))
	conn, err := app.Database("primary").Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	awaitJob(t, func() bool { return jobMetric(t, ctx, "caddy_reactive_sql_job_runs_total") == 1 })
	time.Sleep(150 * time.Millisecond)
	if runs := jobMetric(t, ctx, "caddy_reactive_sql_job_runs_total"); runs != 1 {
		t.Fatalf("overlapping runs=%v", runs)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	awaitJob(t, func() bool { return jobMetric(t, ctx, "caddy_reactive_sql_job_last_success_timestamp_seconds") > 0 })
}

func TestJobRecoversAfterDatabaseError(t *testing.T) {
	app, ctx := startJobAppContext(t, jobDatabase(t), testJob(`UPDATE later SET state='done' WHERE state='due' RETURNING id`, 30*time.Millisecond))
	awaitJob(t, func() bool { return jobMetric(t, ctx, "caddy_reactive_sql_job_errors_total") > 0 })
	if _, err := app.Database("primary").Exec(`CREATE TABLE later(id INTEGER PRIMARY KEY,state TEXT); INSERT INTO later VALUES(1,'due')`); err != nil {
		t.Fatal(err)
	}
	awaitJob(t, func() bool {
		var state string
		err := app.Database("primary").QueryRow(`SELECT state FROM later WHERE id=1`).Scan(&state)
		return err == nil && state == "done"
	})
}

func TestJobDeduplicatesAndSkipsEmptyResults(t *testing.T) {
	_, ctx := startJobAppContext(t, jobDatabase(t), testJob(`SELECT id FROM games WHERE id=1 UNION ALL SELECT id FROM games WHERE id=1`, 500*time.Millisecond))
	awaitJob(t, func() bool { return jobMetric(t, ctx, "caddy_reactive_sql_job_last_success_timestamp_seconds") > 0 })
	if got := jobMetric(t, ctx, "caddy_reactive_sql_job_invalidated_resources_total"); got != 1 {
		t.Fatalf("invalidated=%v, want 1", got)
	}
}

func TestJobEmptyResultDoesNotInvalidate(t *testing.T) {
	_, ctx := startJobAppContext(t, jobDatabase(t), testJob(`UPDATE games SET state='done' WHERE id=99 RETURNING id`, 30*time.Millisecond))
	awaitJob(t, func() bool { return jobMetric(t, ctx, "caddy_reactive_sql_job_last_success_timestamp_seconds") > 0 })
	if got := jobMetric(t, ctx, "caddy_reactive_sql_job_invalidated_resources_total"); got != 0 {
		t.Fatalf("invalidated=%v, want 0", got)
	}
}

func jobMetric(t *testing.T, ctx caddy.Context, name string) float64 {
	t.Helper()
	families, err := ctx.GetMetricsRegistry().Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, family := range families {
		if family.GetName() != name {
			continue
		}
		for _, metric := range family.Metric {
			if metric.GetCounter() != nil {
				return metric.GetCounter().GetValue()
			}
			if metric.GetGauge() != nil {
				return metric.GetGauge().GetValue()
			}
		}
	}
	return 0
}

func TestJobStopCancelsRunningQuery(t *testing.T) {
	app, ctx := startJobAppContext(t, jobDatabase(t), testJob(`WITH RECURSIVE n(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM n WHERE x<100000000) SELECT sum(x) AS id FROM n`, 30*time.Millisecond))
	awaitJob(t, func() bool { return jobMetric(t, ctx, "caddy_reactive_sql_job_runs_total") > 0 })
	start := time.Now()
	if err := app.Stop(); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("stop took %s", elapsed)
	}
}

func TestJobDoesNotOverlapAcrossReloadGenerations(t *testing.T) {
	dsn := jobDatabase(t)
	job := testJob(`UPDATE games SET state='done' WHERE state='due' RETURNING id`, 30*time.Millisecond)
	first, firstCtx := startJobAppContext(t, dsn, job)
	conn, err := first.Database("primary").Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	awaitJob(t, func() bool { return jobMetric(t, firstCtx, "caddy_reactive_sql_job_runs_total") == 1 })
	_, secondCtx := startJobAppContext(t, dsn, job)
	time.Sleep(150 * time.Millisecond)
	if runs := jobMetric(t, secondCtx, "caddy_reactive_sql_job_runs_total"); runs != 0 {
		t.Fatalf("new generation started while old job was running: %v", runs)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	awaitJob(t, func() bool { return jobMetric(t, secondCtx, "caddy_reactive_sql_job_runs_total") > 0 })
}

func TestJobWorkersExitOnStop(t *testing.T) {
	for i := 0; i < 3; i++ {
		app := startJobApp(t, jobDatabase(t), testJob(`SELECT id FROM games`, time.Hour))
		if err := app.Stop(); err != nil {
			t.Fatal(err)
		}
	}
	buf := make([]byte, 1<<20)
	n := runtime.Stack(buf, true)
	if strings.Contains(string(buf[:n]), "/caddy/app.(*App).runJobLoop(") {
		t.Fatal("background job worker remains after stop")
	}
}

func TestJobMapsCompositeResourceKeys(t *testing.T) {
	definition := App{
		Databases: map[string]database.Config{"primary": {Driver: "sqlite", DSN: jobDatabase(t)}},
		Resources: map[string]ResourceDefinition{"game": {Keys: []ResourceKey{{Name: "tenant", Type: "int64"}, {Name: "id", Type: "int64"}}}},
		Jobs: map[string]JobDefinition{"timeouts": {Database: "primary", Interval: caddy.Duration(50 * time.Millisecond),
			Query:      `UPDATE games SET state='done' WHERE state='due' RETURNING 7 AS tenant_id, id AS game_id`,
			Invalidate: []JobInvalidation{{Resource: "game", Keys: map[string]string{"tenant": "tenant_id", "id": "game_id"}}},
		}},
	}
	_, ctx := startConfiguredJobApp(t, definition)
	awaitJob(t, func() bool { return jobMetric(t, ctx, "caddy_reactive_sql_job_last_success_timestamp_seconds") > 0 })
	if count := jobMetric(t, ctx, "caddy_reactive_sql_job_invalidated_resources_total"); count != 2 {
		t.Fatalf("invalidated=%v, want 2", count)
	}
}
