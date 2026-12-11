package observability

import (
	"errors"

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
	slowClients        prometheus.Counter
	retries            prometheus.Counter
	cacheHits          prometheus.Counter
	cacheMisses        prometheus.Counter
	cacheEvictions     prometheus.Counter
	cacheInvalidations prometheus.Counter
	pool               func() PoolSnapshot
	scheduler          func() registry.Stats
}

func New(reg *prometheus.Registry, pool func() PoolSnapshot, scheduler func() registry.Stats) (*Metrics, error) {
	if reg == nil {
		return nil, errors.New("Caddy metrics registry is unavailable")
	}
	m := &Metrics{
		slowClients:        prometheus.NewCounter(prometheus.CounterOpts{Name: "caddy_reactive_sql_sse_slow_client_disconnects_total", Help: "SSE clients disconnected after failed stream writes."}),
		retries:            prometheus.NewCounter(prometheus.CounterOpts{Name: "caddy_reactive_sql_retries_total", Help: "Safe SQL retries performed."}),
		cacheHits:          prometheus.NewCounter(prometheus.CounterOpts{Name: "caddy_reactive_sql_cache_hits_total", Help: "SQL-aware cache hits."}),
		cacheMisses:        prometheus.NewCounter(prometheus.CounterOpts{Name: "caddy_reactive_sql_cache_misses_total", Help: "SQL-aware cache misses."}),
		cacheEvictions:     prometheus.NewCounter(prometheus.CounterOpts{Name: "caddy_reactive_sql_cache_evictions_total", Help: "SQL-aware cache entries evicted by capacity."}),
		cacheInvalidations: prometheus.NewCounter(prometheus.CounterOpts{Name: "caddy_reactive_sql_cache_invalidations_total", Help: "SQL-aware cache resource invalidations."}),
		pool:               pool, scheduler: scheduler,
	}
	collectors := []prometheus.Collector{m.slowClients, m.retries, m.cacheHits, m.cacheMisses, m.cacheEvictions, m.cacheInvalidations,
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: "caddy_reactive_sql_pool_acquired_connections", Help: "Currently acquired database connections."}, func() float64 { return float64(m.pool().Acquired) }),
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: "caddy_reactive_sql_pool_idle_connections", Help: "Idle database connections."}, func() float64 { return float64(m.pool().Idle) }),
		prometheus.NewCounterFunc(prometheus.CounterOpts{Name: "caddy_reactive_sql_pool_wait_count_total", Help: "Database pool acquisition waits."}, func() float64 { return float64(m.pool().WaitCount) }),
		prometheus.NewCounterFunc(prometheus.CounterOpts{Name: "caddy_reactive_sql_pool_wait_duration_seconds_total", Help: "Total duration spent waiting for database connections."}, func() float64 { return m.pool().WaitSeconds }),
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
func (m *Metrics) RecordSlowClient() { m.slowClients.Inc() }
func (m *Metrics) RecordRetry()      { m.retries.Inc() }
func (m *Metrics) RecordCacheHit()   { m.cacheHits.Inc() }
func (m *Metrics) RecordCacheMiss()  { m.cacheMisses.Inc() }
func (m *Metrics) RecordCacheEvictions(count int) {
	for i := 0; i < count; i++ {
		m.cacheEvictions.Inc()
	}
}
func (m *Metrics) RecordCacheInvalidation() { m.cacheInvalidations.Inc() }
