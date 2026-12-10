package observability

import (
	"errors"
	"time"

	"github.com/docup1/caddy-reactive-sql/internal/registry"
	"github.com/prometheus/client_golang/prometheus"
)

type PoolSnapshot struct {
	Acquired    int32
	Idle        int32
	WaitCount   int64
	WaitSeconds float64
}
type Metrics struct {
	requests    prometheus.Counter
	errors      prometheus.Counter
	duration    prometheus.Histogram
	slowClients prometheus.Counter
	pool        func() PoolSnapshot
	scheduler   func() registry.Stats
	retries     func() uint64
}

func New(reg *prometheus.Registry, pool func() PoolSnapshot, scheduler func() registry.Stats, retries func() uint64) (*Metrics, error) {
	if reg == nil {
		return nil, errors.New("Caddy metrics registry is unavailable")
	}
	m := &Metrics{requests: prometheus.NewCounter(prometheus.CounterOpts{Name: "caddy_reactive_sql_http_requests_total", Help: "Completed SQL HTTP requests."}), errors: prometheus.NewCounter(prometheus.CounterOpts{Name: "caddy_reactive_sql_http_errors_total", Help: "SQL HTTP requests that returned an error."}), duration: prometheus.NewHistogram(prometheus.HistogramOpts{Name: "caddy_reactive_sql_http_request_duration_seconds", Help: "SQL HTTP request duration.", Buckets: prometheus.DefBuckets}), slowClients: prometheus.NewCounter(prometheus.CounterOpts{Name: "caddy_reactive_sql_sse_slow_client_disconnects_total", Help: "SSE clients disconnected after failed stream writes."}), pool: pool, scheduler: scheduler, retries: retries}
	collectors := []prometheus.Collector{m.requests, m.errors, m.duration, m.slowClients,
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: "caddy_reactive_sql_pool_acquired_connections", Help: "Currently acquired PostgreSQL connections."}, func() float64 { return float64(m.pool().Acquired) }),
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: "caddy_reactive_sql_pool_idle_connections", Help: "Idle PostgreSQL connections."}, func() float64 { return float64(m.pool().Idle) }),
		prometheus.NewCounterFunc(prometheus.CounterOpts{Name: "caddy_reactive_sql_pool_wait_count_total", Help: "Empty pool acquisition waits."}, func() float64 { return float64(m.pool().WaitCount) }),
		prometheus.NewCounterFunc(prometheus.CounterOpts{Name: "caddy_reactive_sql_pool_wait_duration_seconds_total", Help: "Total duration spent waiting for PostgreSQL pool connections."}, func() float64 { return m.pool().WaitSeconds }),
		prometheus.NewCounterFunc(prometheus.CounterOpts{Name: "caddy_reactive_sql_transaction_retries_total", Help: "Whole transaction retries."}, func() float64 { return float64(m.retries()) }),
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: "caddy_reactive_sql_sse_active_clients", Help: "Active SSE clients."}, func() float64 { return float64(m.scheduler().Subscribers) }),
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: "caddy_reactive_sql_sse_active_groups", Help: "Active SSE refresh groups."}, func() float64 { return float64(m.scheduler().Groups) }),
		prometheus.NewCounterFunc(prometheus.CounterOpts{Name: "caddy_reactive_sql_sse_refreshes_total", Help: "SSE snapshot refreshes."}, func() float64 { return float64(m.scheduler().Refreshes) }),
		prometheus.NewCounterFunc(prometheus.CounterOpts{Name: "caddy_reactive_sql_sse_refresh_errors_total", Help: "SSE snapshot refresh errors."}, func() float64 { return float64(m.scheduler().RefreshErrors) }),
		prometheus.NewCounterFunc(prometheus.CounterOpts{Name: "caddy_reactive_sql_sse_coalesced_triggers_total", Help: "SSE triggers coalesced during pending refreshes."}, func() float64 { return float64(m.scheduler().CoalescedTriggers) }),
		prometheus.NewCounterFunc(prometheus.CounterOpts{Name: "caddy_reactive_sql_sse_refresh_duration_seconds_total", Help: "Total duration spent refreshing SSE snapshots."}, func() float64 { return m.scheduler().RefreshDuration.Seconds() }),
	}
	for _, collector := range collectors {
		if err := reg.Register(collector); err != nil {
			return nil, err
		}
	}
	return m, nil
}
func (m *Metrics) RecordRequest(status int, duration time.Duration) {
	m.requests.Inc()
	if status >= 400 {
		m.errors.Inc()
	}
	m.duration.Observe(duration.Seconds())
}
func (m *Metrics) RecordSlowClient() { m.slowClients.Inc() }
