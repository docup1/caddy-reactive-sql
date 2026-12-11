package handlers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
	"github.com/docup1/caddy-reactive-sql/caddy/runtime"
)

type HealthHandler struct {
	Check     string   `json:"check,omitempty"`
	Databases []string `json:"databases,omitempty"`
	app       runtime.Application
}

func (HealthHandler) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{ID: "http.handlers.sql_health", New: func() caddy.Module { return new(HealthHandler) }}
}
func (h *HealthHandler) Validate() error {
	if h.Check != "" && h.Check != "readiness" {
		return fmt.Errorf("sql_health only supports check readiness; use Caddy respond for liveness")
	}
	seen := make(map[string]bool, len(h.Databases))
	for _, name := range h.Databases {
		if !runtime.ValidName(name) || seen[name] {
			return fmt.Errorf("sql_health has an invalid or duplicate database %q", name)
		}
		seen[name] = true
	}
	return nil
}
func (h *HealthHandler) Provision(ctx caddy.Context) error {
	if err := h.Validate(); err != nil {
		return err
	}
	mod, err := ctx.AppIfConfigured(runtime.AppModuleID)
	if err != nil {
		return err
	}
	app, ok := mod.(runtime.Application)
	if !ok {
		return fmt.Errorf("%s app has unexpected type %T", runtime.AppModuleID, mod)
	}
	for _, name := range h.Databases {
		if _, ok := app.DatabaseConfig(name); !ok {
			return fmt.Errorf("sql_health references unknown database %q", name)
		}
	}
	h.app = app
	return nil
}
func (h *HealthHandler) ServeHTTP(w http.ResponseWriter, r *http.Request, next caddyhttp.Handler) error {
	if h.app == nil || !h.app.IsReady() {
		setHealthError(r, "database_unavailable")
		return caddyhttp.Error(http.StatusServiceUnavailable, errors.New("database_unavailable"))
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Second)
	defer cancel()
	if err := h.app.PingDatabases(ctx, h.Databases); err != nil {
		setHealthError(r, "database_unavailable")
		return caddyhttp.Error(http.StatusServiceUnavailable, errors.New("database_unavailable"))
	}
	if next == nil {
		return nil
	}
	return next.ServeHTTP(w, r)
}

func setHealthError(r *http.Request, code string) {
	_, state := ensureSQLRequestState(r)
	setSQLError(r, state, code)
}

var _ caddy.Validator = (*HealthHandler)(nil)
var _ caddy.Provisioner = (*HealthHandler)(nil)
var _ caddyhttp.MiddlewareHandler = (*HealthHandler)(nil)
