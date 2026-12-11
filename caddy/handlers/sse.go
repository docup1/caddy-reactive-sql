package handlers

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
	"github.com/docup1/caddy-reactive-sql/caddy/runtime"
	"github.com/docup1/caddy-reactive-sql/internal/config"
	"github.com/docup1/caddy-reactive-sql/internal/database"
	"github.com/docup1/caddy-reactive-sql/internal/executor"
	"github.com/docup1/caddy-reactive-sql/internal/model"
	"github.com/docup1/caddy-reactive-sql/internal/params"
	"github.com/docup1/caddy-reactive-sql/internal/registry"
	"go.uber.org/zap"
)

// SQLSSEHandler serves SQL-backed full snapshots and refreshes only groups
// subscribed to a resource key invalidated after a successful commit.
type SQLSSEHandler struct {
	Database       string           `json:"database"`
	Resource       string           `json:"resource"`
	Keys           []params.Binding `json:"keys"`
	Query          string           `json:"query,omitempty"`
	File           string           `json:"file,omitempty"`
	Binds          []SQLBind        `json:"bind,omitempty"`
	Identifiers    []SQLIdentifier  `json:"identifiers,omitempty"`
	Model          string           `json:"model"`
	Scope          string           `json:"scope,omitempty"`
	Heartbeat      caddy.Duration   `json:"heartbeat,omitempty"`
	Debounce       caddy.Duration   `json:"debounce,omitempty"`
	Distinct       *bool            `json:"distinct,omitempty"`
	MaxSubscribers int              `json:"max_subscribers,omitempty"`
	MaxGroups      int              `json:"max_groups,omitempty"`
	WriteTimeout   caddy.Duration   `json:"write_timeout,omitempty"`
	MaxDuration    *caddy.Duration  `json:"max_duration,omitempty"`
	app            runtime.Application
	query          string
	schema         *model.Model
	logger         *zap.Logger
}

func (SQLSSEHandler) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{ID: "http.handlers.sql_sse", New: func() caddy.Module { return new(SQLSSEHandler) }}
}

func (h *SQLSSEHandler) Validate() error {
	if !runtime.ValidName(h.Database) || !runtime.ValidName(h.Resource) || !runtime.ValidName(h.Model) {
		return errors.New("sql_sse requires valid database, resource, and model names")
	}
	if (strings.TrimSpace(h.Query) == "") == (strings.TrimSpace(h.File) == "") {
		return errors.New("sql_sse requires exactly one of query and file")
	}
	if h.File != "" && !filepath.IsAbs(h.File) {
		return errors.New("sql_sse file must be an absolute path")
	}
	if h.Scope != "" && h.Scope != "private" && h.Scope != "shared" {
		return errors.New("sql_sse scope must be private or shared")
	}
	for name, duration := range map[string]time.Duration{"heartbeat": time.Duration(h.Heartbeat), "debounce": time.Duration(h.Debounce), "write_timeout": time.Duration(h.WriteTimeout)} {
		if duration < 0 {
			return fmt.Errorf("sql_sse %s cannot be negative", name)
		}
	}
	if h.MaxDuration != nil && *h.MaxDuration <= 0 {
		return errors.New("sql_sse max_duration must be positive")
	}
	if h.MaxSubscribers < 0 || h.MaxGroups < 0 {
		return errors.New("sql_sse limits cannot be negative")
	}
	if len(h.Keys) == 0 {
		return errors.New("sql_sse requires at least one resource key binding")
	}
	if err := validateSQLIdentifierDefinitions(h.Identifiers); err != nil {
		return fmt.Errorf("sql_sse identifier contract: %w", err)
	}
	seenKeys := make(map[string]bool, len(h.Keys))
	for _, key := range h.Keys {
		if !validFieldName(key.Field) || seenKeys[key.Field] {
			return fmt.Errorf("sql_sse has invalid or duplicate key %q", key.Field)
		}
		if err := params.ValidateSource(key.Source); err != nil {
			return err
		}
		seenKeys[key.Field] = true
	}
	seen := make(map[string]bool, len(h.Binds))
	for _, bind := range h.Binds {
		if !validFieldName(bind.Name) || seen[bind.Name] {
			return fmt.Errorf("sql_sse has invalid or duplicate bind %q", bind.Name)
		}
		if err := params.ValidateSource(bind.Source); err != nil {
			return err
		}
		if bind.Type != "" && !model.SupportedType(bind.Type) {
			return fmt.Errorf("sql_sse bind %q has unsupported type %q", bind.Name, bind.Type)
		}
		if bind.Type == "" && !strings.HasPrefix(bind.Source, "input.") {
			return fmt.Errorf("sql_sse bind %q requires a type for non-model source", bind.Name)
		}
		seen[bind.Name] = true
	}
	return nil
}

func (h *SQLSSEHandler) Provision(ctx caddy.Context) error {
	if err := h.Validate(); err != nil {
		return err
	}
	app, err := configuredApp(ctx)
	if err != nil {
		return err
	}
	databaseConfig, ok := app.DatabaseConfig(h.Database)
	if !ok {
		return fmt.Errorf("sql_sse references unknown database %q", h.Database)
	}
	resource, ok := app.Resource(h.Resource)
	if !ok {
		return fmt.Errorf("sql_sse references unknown resource %q", h.Resource)
	}
	if len(resource.Keys) != len(h.Keys) {
		return fmt.Errorf("sql_sse resource %q requires all %d key bindings", h.Resource, len(resource.Keys))
	}
	for _, key := range h.Keys {
		found := false
		for _, definition := range resource.Keys {
			if key.Field == definition.Name {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("sql_sse resource %q has no key %q", h.Resource, key.Field)
		}
	}
	schema, ok := app.Model(h.Model)
	if !ok {
		return fmt.Errorf("sql_sse references unknown result model %q", h.Model)
	}
	query := h.Query
	if h.File != "" {
		info, err := os.Stat(h.File)
		if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
			return fmt.Errorf("sql_sse %q file must be a readable regular file no larger than 1 MiB", h.Resource)
		}
		data, err := os.ReadFile(h.File)
		if err != nil {
			return fmt.Errorf("sql_sse SQL file is unavailable")
		}
		query = string(data)
	}
	compiledQuery, err := validateSQLIdentifiers(query, h.Identifiers)
	if err != nil {
		return fmt.Errorf("sql_sse identifier contract: %w", err)
	}
	if err := config.ValidateReadOnlySQL(compiledQuery); err != nil {
		return fmt.Errorf("sql_sse query must be one read-only statement: %w", err)
	}
	bindValues := make(map[string]any, len(h.Binds))
	for _, bind := range h.Binds {
		bindValues[bind.Name] = nil
	}
	if _, _, err := database.RewriteNamedParameters(compiledQuery, databaseConfig.Driver, bindValues); err != nil {
		return fmt.Errorf("sql_sse bind contract: %w", err)
	}
	h.app, h.query, h.schema = app, query, &schema
	h.logger = ctx.Logger().Named("sql_sse")
	return nil
}

func (h *SQLSSEHandler) ServeHTTP(w http.ResponseWriter, r *http.Request, _ caddyhttp.Handler) error {
	r, state := ensureSQLRequestState(r)
	if r.Method != http.MethodGet {
		setSQLError(r, state, "method_not_allowed")
		return caddyhttp.Error(http.StatusMethodNotAllowed, errors.New("method_not_allowed"))
	}
	if h.app == nil || h.app.Scheduler() == nil || h.app.Database(h.Database) == nil {
		setSQLError(r, state, "database_unavailable")
		return caddyhttp.Error(http.StatusServiceUnavailable, errors.New("database_unavailable"))
	}
	resource, ok := h.app.Resource(h.Resource)
	if !ok {
		setSQLError(r, state, "resource_unavailable")
		return caddyhttp.Error(http.StatusInternalServerError, errors.New("resource_unavailable"))
	}
	keyValues := make(map[string]any, len(h.Keys))
	for _, binding := range h.Keys {
		var definition *runtime.ResourceKey
		for index := range resource.Keys {
			if resource.Keys[index].Name == binding.Field {
				definition = &resource.Keys[index]
				break
			}
		}
		value, found, err := state.sources.ResolveValue(r, binding.Source, requestPlaceholder(r))
		if err != nil || !found || definition == nil {
			setSQLError(r, state, "invalid_resource_key")
			return caddyhttp.Error(http.StatusBadRequest, errors.New("invalid_resource_key"))
		}
		value, err = (model.Field{Type: definition.Type}).Convert(value)
		if err != nil {
			setSQLError(r, state, "invalid_resource_key")
			return caddyhttp.Error(http.StatusBadRequest, errors.New("invalid_resource_key"))
		}
		keyValues[binding.Field] = value
	}
	path, unregister, err := h.app.RegisterResourceSubscription(h.Resource, h.Database, r, keyValues)
	if err != nil {
		setSQLError(r, state, "invalid_resource_key")
		return caddyhttp.Error(http.StatusBadRequest, errors.New("invalid_resource_key"))
	}
	defer unregister()
	binds, err := h.resolveStreamBinds(r, state)
	if err != nil {
		setSQLError(r, state, "invalid_parameter")
		return caddyhttp.Error(http.StatusBadRequest, errors.New("invalid_parameter"))
	}
	query, identifierValues, err := resolveSQLIdentifiers(h.query, h.Identifiers, r, state, requestPlaceholder(r))
	if err != nil {
		setSQLError(r, state, "invalid_identifier")
		return caddyhttp.Error(http.StatusBadRequest, errors.New("invalid_identifier"))
	}
	groupArgs := []any{path}
	groupArgs = append(groupArgs, identifierValues...)
	for _, bind := range h.Binds {
		groupArgs = append(groupArgs, binds[bind.Name])
	}
	refresh := func(ctx context.Context) ([]byte, error) {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		db := h.app.Database(h.Database)
		config, _ := h.app.DatabaseConfig(h.Database)
		readOnly := config.Driver == "postgres"
		tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: readOnly})
		if err != nil {
			return nil, err
		}
		resultValue, err := executor.Execute(ctx, tx, config.Driver, query, binds, "rows", h.schema)
		if err != nil {
			_ = tx.Rollback()
			return nil, err
		}
		if err = tx.Commit(); err != nil {
			return nil, err
		}
		return resultValue.JSON, nil
	}
	distinct := true
	if h.Distinct != nil {
		distinct = *h.Distinct
	}
	maxSubscribers, maxGroups := h.MaxSubscribers, h.MaxGroups
	if maxSubscribers == 0 {
		maxSubscribers = 1000
	}
	if maxGroups == 0 {
		maxGroups = 500
	}
	limits := registry.EndpointLimits{MaxSubscribers: maxSubscribers, MaxGroups: maxGroups, Distinct: distinct, Debounce: time.Duration(h.Debounce), EndpointKey: fmt.Sprintf("sql-sse:%p", h)}
	subscription, snapshot, err := h.app.Scheduler().Subscribe(r.Context(), r.Host, path, h.scope(), groupArgs, refresh, limits)
	if err != nil {
		status, code := queryError(err)
		setSQLError(r, state, code)
		return caddyhttp.Error(status, errors.New(code))
	}
	defer subscription.Close()
	flusher, ok := w.(http.Flusher)
	if !ok {
		setSQLError(r, state, "streaming_unsupported")
		return caddyhttp.Error(http.StatusInternalServerError, errors.New("streaming_unsupported"))
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	if w.Header().Get("Cache-Control") == "" {
		w.Header().Set("Cache-Control", "no-cache, no-transform")
	}
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	if !h.writeSSE(w, flusher, registry.Event{Kind: "snapshot", Data: snapshot}) {
		return nil
	}
	heartbeat := time.Duration(h.Heartbeat)
	if heartbeat <= 0 {
		heartbeat = 30 * time.Second
	}
	duration := 5 * time.Minute
	if h.MaxDuration != nil {
		duration = time.Duration(*h.MaxDuration)
	}
	ticker := time.NewTicker(heartbeat)
	defer ticker.Stop()
	timer := time.NewTimer(duration)
	defer timer.Stop()
	for {
		select {
		case <-r.Context().Done():
			return nil
		case <-timer.C:
			return nil
		case <-ticker.C:
			if !h.writeHeartbeat(w, flusher) {
				return nil
			}
		case event, open := <-subscription.Events():
			if !open {
				return nil
			}
			if event.Kind == "error" {
				if event.Code == "42501" {
					return nil
				}
				data := []byte(`{"error":{"code":"refresh_failed"}}`)
				if !h.writeSSE(w, flusher, registry.Event{Kind: "error", Data: data}) {
					return nil
				}
				continue
			}
			if !h.writeSSE(w, flusher, event) {
				return nil
			}
		}
	}
}

func (h *SQLSSEHandler) resolveStreamBinds(r *http.Request, state *sqlRequestState) (map[string]any, error) {
	values := make(map[string]any, len(h.Binds))
	query := &SQLQueryHandler{Binds: h.Binds}
	resolved, err := query.resolveBinds(r, state)
	if err != nil {
		return nil, err
	}
	for key, value := range resolved {
		values[key] = value
	}
	return values, nil
}

func (h *SQLSSEHandler) scope() string {
	if h.Scope == "shared" {
		return "shared"
	}
	return "private"
}

func (h *SQLSSEHandler) writeSSE(w http.ResponseWriter, flusher http.Flusher, event registry.Event) bool {
	if writeSSE(w, flusher, Event{Kind: event.Kind, Data: event.Data}, h.writeTimeout()) {
		return true
	}
	if h.app != nil && h.app.Metrics() != nil {
		h.app.Metrics().RecordSlowClient()
	}
	return false
}

func (h *SQLSSEHandler) writeHeartbeat(w http.ResponseWriter, flusher http.Flusher) bool {
	if writeHeartbeat(w, flusher, h.writeTimeout()) {
		return true
	}
	if h.app != nil && h.app.Metrics() != nil {
		h.app.Metrics().RecordSlowClient()
	}
	return false
}

func (h *SQLSSEHandler) writeTimeout() time.Duration {
	if h.WriteTimeout <= 0 {
		return 10 * time.Second
	}
	return time.Duration(h.WriteTimeout)
}

var _ caddy.Validator = (*SQLSSEHandler)(nil)
var _ caddy.Provisioner = (*SQLSSEHandler)(nil)
var _ caddyhttp.MiddlewareHandler = (*SQLSSEHandler)(nil)
