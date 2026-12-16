package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/docup1/caddy-reactive-sql/caddy/handlers"
	"github.com/docup1/caddy-reactive-sql/caddy/runtime"
	"github.com/docup1/caddy-reactive-sql/internal/database"
	"github.com/docup1/caddy-reactive-sql/internal/model"
	"github.com/docup1/caddy-reactive-sql/internal/observability"
	"github.com/docup1/caddy-reactive-sql/internal/registry"
	"github.com/docup1/caddy-reactive-sql/internal/sqlcache"
)

const appModuleID = runtime.AppModuleID

type App struct {
	Databases   map[string]database.Config              `json:"databases"`
	Models      map[string]model.Model                  `json:"models,omitempty"`
	Resources   map[string]runtime.ResourceDefinition   `json:"resources,omitempty"`
	CacheStores map[string]runtime.CacheStoreDefinition `json:"cache_stores,omitempty"`
	Jobs        map[string]runtime.JobDefinition        `json:"jobs,omitempty"`

	databases map[string]*sql.DB
	caches    map[string]*sqlcache.Store
	scheduler *registry.Scheduler
	jobs      *jobWorkers
	ctx       caddy.Context
	metrics   *observability.Metrics
	ready     *atomic.Bool
	stopped   *atomic.Bool
}

func (App) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{ID: appModuleID, New: func() caddy.Module { return new(App) }}
}

func (a *App) Validate() error {
	if len(a.Databases) == 0 {
		return errors.New("reactive_sql requires at least one named database")
	}
	for name, cfg := range a.Databases {
		cfg.Name = name
		if err := cfg.ApplyDefaults(); err != nil {
			return fmt.Errorf("database %q: %w", name, err)
		}
		a.Databases[name] = cfg
	}
	for name, definition := range a.Models {
		definition.Name = name
		if err := definition.Validate(); err != nil {
			return fmt.Errorf("model %q: %w", name, err)
		}
		a.Models[name] = definition
	}
	for name, resource := range a.Resources {
		resource.Name = name
		if !runtime.ValidName(name) || len(resource.Keys) == 0 {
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
		if !runtime.ValidName(name) {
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
	return a.validateJobs()
}

func (a *App) Provision(ctx caddy.Context) error {
	if err := a.Validate(); err != nil {
		return err
	}
	a.ctx = ctx
	metrics, err := observability.New(ctx.GetMetricsRegistry(), a.poolSnapshot, a.schedulerSnapshot)
	if err != nil {
		return fmt.Errorf("registering reactive SQL metrics: %w", err)
	}
	a.metrics = metrics
	a.caches = make(map[string]*sqlcache.Store, len(a.CacheStores))
	for name, store := range a.CacheStores {
		a.caches[name] = sqlcache.New(store.MaxEntries, store.MaxBytes)
	}
	a.ready = new(atomic.Bool)
	a.stopped = new(atomic.Bool)
	return nil
}

func (a *App) Start() error {
	if err := handlers.ValidateRoutes(a.ctx, a); err != nil {
		return err
	}
	a.databases = make(map[string]*sql.DB, len(a.Databases))
	for name, cfg := range a.Databases {
		db, err := database.Open(a.ctx, cfg)
		if err != nil {
			for _, opened := range a.databases {
				_ = opened.Close()
			}
			a.databases = nil
			return fmt.Errorf("database %q: %w", name, err)
		}
		a.databases[name] = db
	}
	workerLimit := 0
	for _, database := range a.Databases {
		workerLimit += database.MaxConnections
	}
	workers := 8
	if workerLimit > 0 && workerLimit < workers {
		workers = workerLimit
	}
	a.scheduler = registry.New(registry.Options{Workers: workers, Debounce: 100 * time.Millisecond})
	processGenerations.Register(a.scheduler)
	handlers.RegisterCacheApp(a)
	a.ready.Store(true)
	a.startJobs()
	return nil
}

func (a *App) Stop() error {
	if a.ready != nil {
		a.ready.Store(false)
	}
	if a.stopped != nil {
		a.stopped.Store(true)
	}
	a.stopJobs()
	if a.scheduler != nil {
		processGenerations.Unregister(a.scheduler)
		a.scheduler.Stop()
	}
	handlers.UnregisterCacheApp(a)
	for _, db := range a.databases {
		_ = db.Close()
	}
	return nil
}

func (a *App) CacheStore(name string) *sqlcache.Store {
	if a == nil {
		return nil
	}
	return a.caches[name]
}

func (a *App) InvalidateCacheTags(tags []string) {
	if a == nil {
		return
	}
	for _, store := range a.caches {
		for _, tag := range tags {
			store.Invalidate(tag)
		}
	}
}

func (a *App) Database(name string) *sql.DB {
	if a == nil {
		return nil
	}
	return a.databases[name]
}

func (a *App) DatabaseConfig(name string) (database.Config, bool) {
	if a == nil {
		return database.Config{}, false
	}
	config, ok := a.Databases[name]
	return config, ok
}

func (a *App) Model(name string) (model.Model, bool) {
	if a == nil {
		return model.Model{}, false
	}
	definition, ok := a.Models[name]
	return definition, ok
}

func (a *App) Resource(name string) (runtime.ResourceDefinition, bool) {
	if a == nil {
		return runtime.ResourceDefinition{}, false
	}
	definition, ok := a.Resources[name]
	return definition, ok
}

func (a *App) PingDatabases(ctx context.Context, names []string) error {
	if a == nil {
		return errors.New("database app is unavailable")
	}
	if len(names) == 0 {
		for name := range a.databases {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return errors.New("database app has no opened connections")
	}
	for _, name := range names {
		db := a.databases[name]
		if db == nil {
			return fmt.Errorf("database %q is unavailable", name)
		}
		if err := db.PingContext(ctx); err != nil {
			return err
		}
	}
	return nil
}

var _ caddy.App = (*App)(nil)
var _ caddy.Provisioner = (*App)(nil)
var _ caddy.Validator = (*App)(nil)

var processGenerations = registry.NewGenerationSet()

func (a *App) poolSnapshot() observability.PoolSnapshot {
	var snapshot observability.PoolSnapshot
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

func (a *App) Metrics() *observability.Metrics { return a.metrics }

func (a *App) Scheduler() *registry.Scheduler {
	if a == nil {
		return nil
	}
	return a.scheduler
}

func (a *App) IsReady() bool {
	return a.ready != nil && a.stopped != nil && a.ready.Load() && !a.stopped.Load()
}

var _ runtime.Application = (*App)(nil)
