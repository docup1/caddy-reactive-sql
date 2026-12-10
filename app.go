package reactivesql

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/docup1/caddy-reactive-sql/internal/observability"
	"github.com/docup1/caddy-reactive-sql/internal/registry"
	"github.com/docup1/caddy-reactive-sql/internal/transaction"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"
)

const appModuleID = "reactive_sql"

type App struct {
	DSN            string         `json:"dsn,omitempty"`
	MaxConnections int32          `json:"max_connections,omitempty"`
	MinConnections *int32         `json:"min_connections,omitempty"`
	ConnectTimeout caddy.Duration `json:"connect_timeout,omitempty"`
	poolConfig     *pgxpool.Config
	pool           *pgxpool.Pool
	scheduler      *registry.Scheduler
	ctx            caddy.Context
	logger         *zap.Logger
	metrics        *observability.Metrics
	ready          *atomic.Bool
	stopped        *atomic.Bool
}

func (App) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{ID: appModuleID, New: func() caddy.Module { return new(App) }}
}
func (a *App) Validate() error {
	if a.DSN == "" {
		return errors.New("postgres dsn is required")
	}
	max := a.MaxConnections
	if max == 0 {
		max = 30
	}
	min := int32(2)
	if a.MinConnections != nil {
		min = *a.MinConnections
	}
	if max < 1 {
		return errors.New("max_connections must be positive")
	}
	if min < 0 || min > max {
		return errors.New("min_connections must be between zero and max_connections")
	}
	timeout := time.Duration(a.ConnectTimeout)
	if timeout < 0 {
		return errors.New("connect_timeout must be positive")
	}
	if timeout == 0 {
		timeout = 5 * time.Second
	}
	cfg, err := pgxpool.ParseConfig(a.DSN)
	if err != nil {
		return fmt.Errorf("invalid postgres dsn: %w", err)
	}
	cfg.MaxConns = max
	cfg.MinConns = min
	cfg.ConnConfig.ConnectTimeout = timeout
	a.poolConfig = cfg
	return nil
}
func (a *App) Provision(ctx caddy.Context) error {
	if a.MaxConnections == 0 {
		a.MaxConnections = 30
	}
	if a.ConnectTimeout == 0 {
		a.ConnectTimeout = caddy.Duration(5 * time.Second)
	}
	if err := a.Validate(); err != nil {
		return err
	}
	a.ctx = ctx
	a.logger = ctx.Logger()
	metrics, err := observability.New(ctx.GetMetricsRegistry(), a.poolSnapshot, a.schedulerSnapshot, transaction.RetryCount)
	if err != nil {
		return fmt.Errorf("registering reactive SQL metrics: %w", err)
	}
	a.metrics = metrics
	a.ready = new(atomic.Bool)
	a.stopped = new(atomic.Bool)
	a.stopped.Store(false)
	return nil
}
func (a *App) Start() error {
	if err := a.validateRoutes(); err != nil {
		return err
	}
	pool, err := pgxpool.NewWithConfig(a.ctx, a.poolConfig)
	if err != nil {
		return fmt.Errorf("creating PostgreSQL pool: %w", err)
	}
	ctx, cancel := context.WithTimeout(a.ctx, time.Duration(a.ConnectTimeout))
	defer cancel()
	if err = pool.Ping(ctx); err != nil {
		pool.Close()
		return fmt.Errorf("connecting to PostgreSQL: %w", err)
	}
	a.pool = pool
	a.ready.Store(true)
	workers := 8
	if n := int(a.MaxConnections - 1); n > 0 && n < workers {
		workers = n
	}
	a.scheduler = registry.New(registry.Options{Workers: workers, Debounce: 100 * time.Millisecond})
	processGenerations.Register(a.scheduler)
	return nil
}
func (a *App) Stop() error {
	if a.ready != nil {
		a.ready.Store(false)
	}
	if a.stopped != nil {
		a.stopped.Store(true)
	}
	if a.scheduler != nil {
		processGenerations.Unregister(a.scheduler)
		a.scheduler.Stop()
	}
	if a.pool != nil {
		a.pool.Close()
	}
	return nil
}

var _ caddy.App = (*App)(nil)
var _ caddy.Provisioner = (*App)(nil)
var _ caddy.Validator = (*App)(nil)

var processGenerations = registry.NewGenerationSet()

func (a *App) poolSnapshot() observability.PoolSnapshot {
	if a.pool == nil {
		return observability.PoolSnapshot{}
	}
	stat := a.pool.Stat()
	return observability.PoolSnapshot{Acquired: stat.AcquiredConns(), Idle: stat.IdleConns(), WaitCount: stat.EmptyAcquireCount(), WaitSeconds: stat.EmptyAcquireWaitTime().Seconds()}
}
func (a *App) schedulerSnapshot() registry.Stats {
	if a.scheduler == nil {
		return registry.Stats{}
	}
	return a.scheduler.Stats()
}
func (a *App) isReady() bool {
	return a.ready != nil && a.stopped != nil && a.ready.Load() && !a.stopped.Load()
}
