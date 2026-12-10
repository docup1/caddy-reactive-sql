package observability

import (
	"testing"
	"time"

	"github.com/docup1/caddy-reactive-sql/internal/registry"
	"github.com/prometheus/client_golang/prometheus"
)

func TestMetricsExposeRequestsWithoutUserLabels(t *testing.T) {
	reg := prometheus.NewRegistry()
	m, err := New(reg, func() PoolSnapshot { return PoolSnapshot{Acquired: 2, Idle: 3, WaitCount: 4, WaitSeconds: 0.5} }, func() registry.Stats { return registry.Stats{Groups: 5, Subscribers: 6, Refreshes: 7} }, func() uint64 { return 8 })
	if err != nil {
		t.Fatal(err)
	}
	m.RecordRequest(201, 25*time.Millisecond)
	m.RecordRequest(500, 50*time.Millisecond)
	m.RecordSlowClient()
	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, family := range families {
		found[family.GetName()] = true
		for _, metric := range family.Metric {
			if len(metric.Label) > 0 {
				t.Fatalf("unexpected high-cardinality labels on %s", family.GetName())
			}
		}
	}
	for _, name := range []string{"caddy_reactive_sql_http_requests_total", "caddy_reactive_sql_http_errors_total", "caddy_reactive_sql_pool_acquired_connections", "caddy_reactive_sql_sse_active_clients", "caddy_reactive_sql_transaction_retries_total"} {
		if !found[name] {
			t.Errorf("missing metric %s", name)
		}
	}
}
