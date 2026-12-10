package reactivesql

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
	"github.com/docup1/caddy-reactive-sql/internal/config"
	"github.com/docup1/caddy-reactive-sql/internal/params"
	"github.com/docup1/caddy-reactive-sql/internal/registry"
	"github.com/docup1/caddy-reactive-sql/internal/result"
	"github.com/docup1/caddy-reactive-sql/internal/transaction"
	"github.com/jackc/pgx/v5/pgconn"
	"go.uber.org/zap"
)

type Param = params.Param
type Event = registry.Event

type TransactionConfig struct {
	Isolation string         `json:"isolation,omitempty"`
	ReadOnly  bool           `json:"read_only,omitempty"`
	Timeout   caddy.Duration `json:"timeout,omitempty"`
	Retries   int            `json:"retries,omitempty"`
}

func (t TransactionConfig) options() transaction.Options {
	return transaction.Options{Isolation: t.Isolation, ReadOnly: t.ReadOnly, Timeout: time.Duration(t.Timeout), Retries: t.Retries}
}
func (t TransactionConfig) validate() error {
	switch t.Isolation {
	case "", "read_committed", "repeatable_read", "serializable":
	default:
		return errors.New("unsupported isolation level")
	}
	if t.Timeout < 0 {
		return errors.New("transaction timeout must be positive")
	}
	if t.Retries < 0 || t.Retries > 5 {
		return errors.New("transaction retries must be between zero and five")
	}
	return nil
}

type SQLHandler struct {
	Query       string            `json:"query,omitempty"`
	Params      []Param           `json:"params,omitempty"`
	Result      string            `json:"result,omitempty"`
	Status      int               `json:"status,omitempty"`
	Triggers    []string          `json:"triggers,omitempty"`
	Transaction TransactionConfig `json:"transaction,omitempty"`
	app         *App
	logger      *zap.Logger
}

func (SQLHandler) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{ID: "http.handlers.sql", New: func() caddy.Module { return new(SQLHandler) }}
}
func (h *SQLHandler) Validate() error {
	if strings.TrimSpace(h.Query) == "" {
		return errors.New("query is required")
	}
	if err := validateSQL(h.Query); err != nil {
		return err
	}
	switch h.Result {
	case "", "rows", "row", "scalar", "none":
	default:
		return errors.New("result must be rows, row, scalar, or none")
	}
	if h.Status != 0 && (h.Status < 200 || h.Status > 599) {
		return errors.New("status must be between 200 and 599")
	}
	if h.Status == 204 && h.Result != "" && h.Result != "none" {
		return errors.New("status 204 requires result none")
	}
	if h.Status == 204 && h.Result == "" {
		return errors.New("status 204 requires result none")
	}
	for _, p := range h.Params {
		if err := validateParam(p); err != nil {
			return err
		}
	}
	for _, path := range h.Triggers {
		if !staticPath(path) {
			return fmt.Errorf("trigger path %q must be an absolute static path", path)
		}
	}
	return h.Transaction.validate()
}
func (h *SQLHandler) Provision(ctx caddy.Context) error {
	if err := h.Validate(); err != nil {
		return err
	}
	mod, err := ctx.AppIfConfigured(appModuleID)
	if err != nil {
		return fmt.Errorf("SQL handler requires the postgres global option: %w", err)
	}
	a, ok := mod.(*App)
	if !ok {
		return fmt.Errorf("%s app has unexpected type %T", appModuleID, mod)
	}
	h.app = a
	h.logger = ctx.Logger().Named("sql")
	return nil
}
func (h *SQLHandler) ServeHTTP(w http.ResponseWriter, r *http.Request, _ caddyhttp.Handler) error {
	started := time.Now()
	requestID := requestID(r)
	placeholder := func(name string) (any, bool) {
		if repl, ok := r.Context().Value(caddy.ReplacerCtxKey).(*caddy.Replacer); ok {
			return repl.Get(name)
		}
		return nil, false
	}
	args, err := params.Resolve(r, h.Params, placeholder)
	if err != nil {
		status, code := 400, "invalid_parameter"
		if errors.Is(err, params.ErrBodyTooLarge) {
			status, code = 413, "request_too_large"
		}
		h.writeError(w, status, code, requestID)
		h.logRequest(requestID, r, status, "", "not_started", time.Since(started))
		return nil
	}
	shape := h.Result
	if shape == "" {
		shape = "rows"
	}
	data, err := transaction.Execute(r.Context(), h.app.pool, h.Transaction.options(), h.Query, args, shape)
	if err != nil {
		status, code, sqlState := httpStatus(err), errorCode(err), sqlState(err)
		outcome := "not_committed"
		if errors.Is(err, transaction.ErrCommitUnknown) {
			outcome = "unknown"
			h.trigger(r.Host)
		}
		h.writeError(w, status, code, requestID)
		h.logRequest(requestID, r, status, sqlState, outcome, time.Since(started))
		return nil
	}
	h.trigger(r.Host)
	status := h.Status
	if status == 0 {
		status = 200
		if shape == "none" {
			status = 204
		}
	}
	h.logRequest(requestID, r, status, "", "committed", time.Since(started))
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if status != 204 && status != 304 {
		_, _ = w.Write(data)
	}
	return nil
}
func (h *SQLHandler) trigger(host string) {
	for _, path := range unique(h.Triggers) {
		processGenerations.Trigger(host, path)
	}
}
func (h *SQLHandler) writeError(w http.ResponseWriter, status int, code, requestID string) {
	writeJSONError(w, status, code, requestID)
}
func (h *SQLHandler) logRequest(id string, r *http.Request, status int, state, outcome string, duration time.Duration) {
	if h.logger != nil {
		h.logger.Info("SQL request completed", zap.String("request_id", id), zap.String("endpoint", r.URL.Path), zap.Duration("duration", duration), zap.Int("status", status), zap.String("sqlstate", state), zap.String("transaction_outcome", outcome))
	}
	if h.app != nil && h.app.metrics != nil {
		h.app.metrics.RecordRequest(status, duration)
	}
}

type SSEHandler struct {
	Query          string            `json:"query,omitempty"`
	Params         []Param           `json:"params,omitempty"`
	Scope          string            `json:"scope,omitempty"`
	Heartbeat      caddy.Duration    `json:"heartbeat,omitempty"`
	Debounce       caddy.Duration    `json:"debounce,omitempty"`
	Distinct       *bool             `json:"distinct,omitempty"`
	MaxSubscribers int               `json:"max_subscribers,omitempty"`
	MaxGroups      int               `json:"max_groups,omitempty"`
	WriteTimeout   caddy.Duration    `json:"write_timeout,omitempty"`
	MaxDuration    *caddy.Duration   `json:"max_duration,omitempty"`
	Transaction    TransactionConfig `json:"transaction,omitempty"`
	app            *App
	logger         *zap.Logger
}

func (SSEHandler) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{ID: "http.handlers.sql_sse", New: func() caddy.Module { return new(SSEHandler) }}
}
func (h *SSEHandler) Validate() error {
	if strings.TrimSpace(h.Query) == "" {
		return errors.New("query is required")
	}
	if err := validateSQL(h.Query); err != nil {
		return err
	}
	for _, p := range h.Params {
		if err := validateParam(p); err != nil {
			return err
		}
	}
	if h.Scope != "" && h.Scope != "private" && h.Scope != "shared" {
		return errors.New("scope must be private or shared")
	}
	for name, value := range map[string]time.Duration{"heartbeat": time.Duration(h.Heartbeat), "debounce": time.Duration(h.Debounce), "write_timeout": time.Duration(h.WriteTimeout)} {
		if value < 0 {
			return fmt.Errorf("%s cannot be negative", name)
		}
	}
	if h.MaxDuration != nil && *h.MaxDuration <= 0 {
		return errors.New("max_duration must be positive")
	}
	if h.MaxSubscribers < 0 || h.MaxGroups < 0 {
		return errors.New("subscriber and group limits cannot be negative")
	}
	if err := h.Transaction.validate(); err != nil {
		return err
	}
	return nil
}
func (h *SSEHandler) Provision(ctx caddy.Context) error {
	if err := h.Validate(); err != nil {
		return err
	}
	mod, err := ctx.AppIfConfigured(appModuleID)
	if err != nil {
		return fmt.Errorf("sql_sse handler requires the postgres global option: %w", err)
	}
	a, ok := mod.(*App)
	if !ok {
		return fmt.Errorf("%s app has unexpected type %T", appModuleID, mod)
	}
	h.app = a
	h.logger = ctx.Logger().Named("sql_sse")
	return nil
}
func (h *SSEHandler) ServeHTTP(w http.ResponseWriter, r *http.Request, _ caddyhttp.Handler) error {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed", requestID(r))
		return nil
	}
	if h.app.scheduler == nil || h.app.pool == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "database_unavailable", requestID(r))
		return nil
	}
	args, err := params.Resolve(r, h.Params, func(name string) (any, bool) {
		if repl, ok := r.Context().Value(caddy.ReplacerCtxKey).(*caddy.Replacer); ok {
			return repl.Get(name)
		}
		return nil, false
	})
	if err != nil {
		status, code := http.StatusBadRequest, "invalid_parameter"
		if errors.Is(err, params.ErrBodyTooLarge) {
			status, code = http.StatusRequestEntityTooLarge, "request_too_large"
		}
		writeJSONError(w, status, code, requestID(r))
		return nil
	}
	refresh := func(ctx context.Context) ([]byte, error) {
		tx := h.Transaction
		tx.ReadOnly = true
		tx.Retries = 0
		return transaction.Execute(ctx, h.app.pool, tx.options(), h.Query, args, "rows")
	}
	distinct := true
	if h.Distinct != nil {
		distinct = *h.Distinct
	}
	limits := registry.EndpointLimits{MaxSubscribers: h.MaxSubscribers, MaxGroups: h.MaxGroups, Distinct: distinct, Debounce: time.Duration(h.Debounce)}
	sub, snapshot, err := h.app.scheduler.Subscribe(r.Context(), r.Host, r.URL.Path, h.Scope, args, refresh, limits)
	if err != nil {
		status, code := httpStatus(err), errorCode(err)
		if h.logger != nil {
			h.logger.Warn("SSE initial snapshot failed", zap.String("request_id", requestID(r)), zap.String("endpoint", r.URL.Path), zap.String("sqlstate", sqlState(err)))
		}
		writeJSONError(w, status, code, requestID(r))
		return nil
	}
	defer sub.Close()
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSONError(w, http.StatusInternalServerError, "streaming_unsupported", requestID(r))
		return nil
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	if !h.writeStream(w, flusher, Event{Kind: "snapshot", Data: snapshot}) {
		return nil
	}
	heartbeat := time.Duration(h.Heartbeat)
	if heartbeat <= 0 {
		heartbeat = 30 * time.Second
	}
	ticker := time.NewTicker(heartbeat)
	defer ticker.Stop()
	duration := 5 * time.Minute
	if h.MaxDuration != nil {
		duration = time.Duration(*h.MaxDuration)
	}
	limit := time.NewTimer(duration)
	defer limit.Stop()
	for {
		select {
		case <-r.Context().Done():
			return nil
		case <-limit.C:
			return nil
		case <-ticker.C:
			if !h.writeHeartbeat(w, flusher) {
				return nil
			}
		case event, open := <-sub.Events():
			if !open {
				return nil
			}
			if event.Kind == "error" {
				if event.Code == "42501" {
					return nil
				}
				if !h.writeStream(w, flusher, Event{Kind: "error", Data: []byte(`{"error":{"code":"refresh_failed","message":"Snapshot refresh failed"}}`)}) {
					return nil
				}
				continue
			}
			if !h.writeStream(w, flusher, event) {
				return nil
			}
		}
	}
}

type jsonError struct {
	Error jsonErrorBody `json:"error"`
}
type jsonErrorBody struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	RequestID string `json:"request_id"`
}

func writeJSONError(w http.ResponseWriter, status int, code, id string) {
	message := http.StatusText(status)
	if message == "" {
		message = "Request failed"
	}
	data, _ := json.Marshal(jsonError{Error: jsonErrorBody{Code: code, Message: message, RequestID: id}})
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(data)
}
func requestID(r *http.Request) string {
	if repl, ok := r.Context().Value(caddy.ReplacerCtxKey).(*caddy.Replacer); ok {
		if v, found := repl.Get("http.request.uuid"); found {
			if s, ok := v.(string); ok {
				return s
			}
		}
	}
	return "unknown"
}
func httpStatus(err error) int {
	if errors.Is(err, transaction.ErrCommitUnknown) {
		return http.StatusServiceUnavailable
	}
	if errors.Is(err, registry.ErrLimit) {
		return http.StatusTooManyRequests
	}
	if errors.Is(err, registry.ErrStopped) {
		return http.StatusServiceUnavailable
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return http.StatusGatewayTimeout
	}
	if errors.Is(err, result.ErrNotFound) {
		return http.StatusNotFound
	}
	var pgerr *pgconn.PgError
	if errors.As(err, &pgerr) {
		switch {
		case pgerr.Code == "57014":
			return http.StatusGatewayTimeout
		case pgerr.Code == "42501":
			return http.StatusForbidden
		case pgerr.Code == "23505":
			return http.StatusConflict
		case pgerr.Code == "40001" || pgerr.Code == "40P01":
			return http.StatusConflict
		case strings.HasPrefix(pgerr.Code, "23"):
			return http.StatusUnprocessableEntity
		default:
			return http.StatusInternalServerError
		}
	}
	var connectErr *pgconn.ConnectError
	if errors.As(err, &connectErr) {
		return http.StatusServiceUnavailable
	}
	var neterr net.Error
	if errors.As(err, &neterr) {
		return http.StatusServiceUnavailable
	}
	return http.StatusInternalServerError
}
func errorCode(err error) string {
	if errors.Is(err, transaction.ErrCommitUnknown) {
		return "commit_outcome_unknown"
	}
	if errors.Is(err, registry.ErrLimit) {
		return "subscription_limit_exceeded"
	}
	if errors.Is(err, registry.ErrStopped) {
		return "service_unavailable"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "sql_timeout"
	}
	if errors.Is(err, result.ErrNotFound) {
		return "not_found"
	}
	var pgerr *pgconn.PgError
	if errors.As(err, &pgerr) {
		return "database_error"
	}
	var connectErr *pgconn.ConnectError
	if errors.As(err, &connectErr) {
		return "database_unavailable"
	}
	var neterr net.Error
	if errors.As(err, &neterr) {
		return "database_unavailable"
	}
	return "internal_error"
}
func sqlState(err error) string {
	var pgerr *pgconn.PgError
	if errors.As(err, &pgerr) {
		return pgerr.Code
	}
	return ""
}
func unique(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, v := range values {
		if _, ok := seen[v]; !ok {
			seen[v] = struct{}{}
			out = append(out, v)
		}
	}
	return out
}
func writeSSE(w http.ResponseWriter, flusher http.Flusher, event Event, timeout time.Duration) bool {
	if timeout > 0 {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(timeout))
	}
	if event.Kind != "" {
		if _, err := fmt.Fprintf(w, "event: %s\n", event.Kind); err != nil {
			return false
		}
	}
	if _, err := fmt.Fprintf(w, "data: %s\n\n", event.Data); err != nil {
		return false
	}
	flusher.Flush()
	return true
}
func writeHeartbeat(w http.ResponseWriter, flusher http.Flusher, timeout time.Duration) bool {
	if timeout > 0 {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(timeout))
	}
	if _, err := fmt.Fprint(w, ": heartbeat\n\n"); err != nil {
		return false
	}
	flusher.Flush()
	return true
}

var _ caddy.Provisioner = (*SQLHandler)(nil)
var _ caddy.Validator = (*SQLHandler)(nil)
var _ caddy.Provisioner = (*SSEHandler)(nil)
var _ caddy.Validator = (*SSEHandler)(nil)
var _ caddyhttp.MiddlewareHandler = (*SQLHandler)(nil)
var _ caddyhttp.MiddlewareHandler = (*SSEHandler)(nil)

func validateSQL(query string) error { return config.ValidateSQL(query) }
func validateParam(param Param) error {
	return config.ValidateParam(param.Source, param.Type, param.Optional)
}
func staticPath(path string) bool { return config.StaticPath(path) }

func (h *SSEHandler) writeStream(w http.ResponseWriter, flusher http.Flusher, event Event) bool {
	if writeSSE(w, flusher, event, h.writeTimeoutDuration()) {
		return true
	}
	if h.app != nil && h.app.metrics != nil {
		h.app.metrics.RecordSlowClient()
	}
	return false
}
func (h *SSEHandler) writeHeartbeat(w http.ResponseWriter, flusher http.Flusher) bool {
	if writeHeartbeat(w, flusher, h.writeTimeoutDuration()) {
		return true
	}
	if h.app != nil && h.app.metrics != nil {
		h.app.metrics.RecordSlowClient()
	}
	return false
}

func (h *SSEHandler) writeTimeoutDuration() time.Duration {
	if h.WriteTimeout <= 0 {
		return 10 * time.Second
	}
	return time.Duration(h.WriteTimeout)
}
