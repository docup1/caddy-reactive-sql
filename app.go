package reactivesql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"sync/atomic"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/docup1/caddy-reactive-sql/internal/database"
	"github.com/docup1/caddy-reactive-sql/internal/model"
	"github.com/docup1/caddy-reactive-sql/internal/observability"
	"github.com/docup1/caddy-reactive-sql/internal/registry"
	"github.com/docup1/caddy-reactive-sql/internal/transaction"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"
)

const appModuleID = "reactive_sql"

type App struct {
	Databases      map[string]database.Config      `json:"databases,omitempty"`
	Models         map[string]model.Model          `json:"models,omitempty"`
	Resources      map[string]ResourceDefinition   `json:"resources,omitempty"`
	CacheStores    map[string]CacheStoreDefinition `json:"cache_stores,omitempty"`
	DSN            string                          `json:"dsn,omitempty"`
	MaxConnections int32                           `json:"max_connections,omitempty"`
	MinConnections *int32                          `json:"min_connections,omitempty"`
	ConnectTimeout caddy.Duration                  `json:"connect_timeout,omitempty"`
	poolConfig     *pgxpool.Config
	pool           *pgxpool.Pool
	databases      map[string]*sql.DB
	scheduler      *registry.Scheduler
	ctx            caddy.Context
	logger         *zap.Logger
	metrics        *observability.Metrics
	ready          *atomic.Bool
	stopped        *atomic.Bool
}

type ResourceDefinition struct {
	Name string        `json:"-"`
	Keys []ResourceKey `json:"keys"`
}

type ResourceKey struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

type CacheStoreDefinition struct {
	MaxEntries int    `json:"max_entries,omitempty"`
	MaxBytes   int64  `json:"max_bytes,omitempty"`
	Algorithm  string `json:"algorithm,omitempty"`
}

var modelNamePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]*$`)

func (App) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{ID: appModuleID, New: func() caddy.Module { return new(App) }}
}
func (a *App) Validate() error {
	if a.DSN == "" && len(a.Databases) == 0 {
		return errors.New("postgres dsn is required")
	}
	if a.Databases != nil {
		for name, cfg := range a.Databases {
			cfg.Name = name
			if err := cfg.ApplyDefaults(); err != nil {
				return fmt.Errorf("database %q: %w", name, err)
			}
			a.Databases[name] = cfg
		}
	}
	if a.Models != nil {
		for name, definition := range a.Models {
			definition.Name = name
			if err := definition.Validate(); err != nil {
				return fmt.Errorf("model %q: %w", name, err)
			}
			a.Models[name] = definition
		}
	}
	for name, resource := range a.Resources {
		resource.Name = name
		if !modelNamePattern.MatchString(name) || len(resource.Keys) == 0 {
			return fmt.Errorf("resource %q must have a valid name and at least one key", name)
		}
		fields := make([]model.Field, 0, len(resource.Keys))
		seen := make(map[string]bool, len(resource.Keys))
		for _, key := range resource.Keys {
			if seen[key.Name] {
				return fmt.Errorf("resource %q has duplicate key %q", name, key.Name)
			}
			seen[key.Name] = true
			fields = append(fields, model.Field{Name: key.Name, Type: key.Type, Required: true})
		}
		if err := (model.Model{Name: name, Fields: fields}).Validate(); err != nil {
			return fmt.Errorf("resource %q: %w", name, err)
		}
		a.Resources[name] = resource
	}
	for name, store := range a.CacheStores {
		if !modelNamePattern.MatchString(name) {
			return fmt.Errorf("invalid cache store name %q", name)
		}
		if store.MaxEntries == 0 {
			store.MaxEntries = 1000
		}
		if store.MaxBytes == 0 {
			store.MaxBytes = 64 << 20
		}
		if store.Algorithm == "" {
			store.Algorithm = "lru"
		}
		if store.MaxEntries < 1 || store.MaxBytes < 1 || store.Algorithm != "lru" {
			return fmt.Errorf("cache store %q has invalid limits or algorithm", name)
		}
		a.CacheStores[name] = store
	}
	if a.DSN == "" {
		return nil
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
	if a.DSN != "" {
		pool, err := pgxpool.NewWithConfig(a.ctx, a.poolConfig)
		if err != nil {
			return fmt.Errorf("creating PostgreSQL pool: %w", err)
		}
		ctx, cancel := context.WithTimeout(a.ctx, time.Duration(a.ConnectTimeout))
		err = pool.Ping(ctx)
		cancel()
		if err != nil {
			pool.Close()
			return fmt.Errorf("connecting to PostgreSQL: %w", err)
		}
		a.pool = pool
	}
	a.databases = make(map[string]*sql.DB, len(a.Databases))
	for name, cfg := range a.Databases {
		db, err := database.Open(a.ctx, cfg)
		if err != nil {
			for _, opened := range a.databases {
				_ = opened.Close()
			}
			a.databases = nil
			if a.pool != nil {
				a.pool.Close()
				a.pool = nil
			}
			return fmt.Errorf("database %q: %w", name, err)
		}
		a.databases[name] = db
	}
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
	for _, db := range a.databases {
		_ = db.Close()
	}
	return nil
}

func (a *App) Database(name string) *sql.DB {
	if a == nil {
		return nil
	}
	return a.databases[name]
}

func (a *App) Model(name string) (model.Model, bool) {
	if a == nil {
		return model.Model{}, false
	}
	definition, ok := a.Models[name]
	return definition, ok
}

func (a *App) ping(ctx context.Context) error {
	if a == nil {
		return errors.New("database app is unavailable")
	}
	checked := 0
	if a.pool != nil {
		if err := a.pool.Ping(ctx); err != nil {
			return err
		}
		checked++
	}
	for _, db := range a.databases {
		if err := db.PingContext(ctx); err != nil {
			return err
		}
		checked++
	}
	if checked == 0 {
		return errors.New("database app has no opened connections")
	}
	return nil
}

var _ caddy.App = (*App)(nil)
var _ caddy.Provisioner = (*App)(nil)
var _ caddy.Validator = (*App)(nil)

var processGenerations = registry.NewGenerationSet()

func (a *App) poolSnapshot() observability.PoolSnapshot {
	var snapshot observability.PoolSnapshot
	if a.pool != nil {
		stat := a.pool.Stat()
		snapshot.Acquired += stat.AcquiredConns()
		snapshot.Idle += stat.IdleConns()
		snapshot.WaitCount += stat.EmptyAcquireCount()
		snapshot.WaitSeconds += stat.EmptyAcquireWaitTime().Seconds()
	}
	for _, db := range a.databases {
		stat := db.Stats()
		snapshot.Acquired += int32(stat.InUse)
		snapshot.Idle += int32(stat.Idle)
		snapshot.WaitCount += stat.WaitCount
		snapshot.WaitSeconds += stat.WaitDuration.Seconds()
	}
	return snapshot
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
