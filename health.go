package reactivesql

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/caddyconfig/httpcaddyfile"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
)

type HealthHandler struct {
	Check string `json:"check,omitempty"`
	app   *App
}

func (HealthHandler) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{ID: "http.handlers.sql_health", New: func() caddy.Module { return new(HealthHandler) }}
}
func (h *HealthHandler) Validate() error {
	if h.Check != "" && h.Check != "liveness" && h.Check != "readiness" {
		return fmt.Errorf("check must be liveness or readiness")
	}
	return nil
}
func (h *HealthHandler) Provision(ctx caddy.Context) error {
	if err := h.Validate(); err != nil {
		return err
	}
	mod, err := ctx.AppIfConfigured(appModuleID)
	if err != nil {
		return err
	}
	app, ok := mod.(*App)
	if !ok {
		return fmt.Errorf("%s app has unexpected type %T", appModuleID, mod)
	}
	h.app = app
	return nil
}
func (h *HealthHandler) ServeHTTP(w http.ResponseWriter, r *http.Request, _ caddyhttp.Handler) error {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed", requestID(r))
		return nil
	}
	check := h.Check
	if check == "" {
		check = "readiness"
	}
	if check == "liveness" {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		}
		return nil
	}
	if h.app == nil || !h.app.isReady() || h.app.pool == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "database_unavailable", requestID(r))
		return nil
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Second)
	defer cancel()
	if err := h.app.pool.Ping(ctx); err != nil {
		writeJSONError(w, http.StatusServiceUnavailable, "database_unavailable", requestID(r))
		return nil
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}
	return nil
}
func parseHealth(h httpcaddyfile.Helper) (caddyhttp.MiddlewareHandler, error) {
	h.Next()
	handler := &HealthHandler{Check: "readiness"}
	for h.NextBlock(0) {
		switch h.Val() {
		case "check":
			if !h.NextArg() {
				return nil, h.ArgErr()
			}
			handler.Check = h.Val()
			if h.NextArg() {
				return nil, h.ArgErr()
			}
		default:
			return nil, h.Errf("unrecognized sql_health option %q", h.Val())
		}
	}
	return handler, handler.Validate()
}
func init() {
	httpcaddyfile.RegisterHandlerDirective("sql_health", parseHealth)
	httpcaddyfile.RegisterDirectiveOrder("sql_health", httpcaddyfile.After, "route")
}

var _ caddy.Validator = (*HealthHandler)(nil)
var _ caddy.Provisioner = (*HealthHandler)(nil)
var _ caddyhttp.MiddlewareHandler = (*HealthHandler)(nil)
