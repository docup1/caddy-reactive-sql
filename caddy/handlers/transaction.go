package handlers

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
	"github.com/docup1/caddy-reactive-sql/caddy/runtime"
)

const defaultTransactionResponseLimit = 4 << 20

// SQLTransactionHandler wraps a regular Caddy subroute in one database/sql transaction.
type SQLTransactionHandler struct {
	Database         string              `json:"database"`
	Isolation        string              `json:"isolation,omitempty"`
	ReadOnly         bool                `json:"read_only,omitempty"`
	Timeout          caddy.Duration      `json:"timeout,omitempty"`
	Retries          int                 `json:"retries,omitempty"`
	RollbackStatus   int                 `json:"rollback_status,omitempty"`
	MaxResponseBytes int64               `json:"max_response_bytes,omitempty"`
	Route            *caddyhttp.Subroute `json:"route"`
	app              runtime.Application
	routeHandler     caddyhttp.Handler
}

func (SQLTransactionHandler) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{ID: "http.handlers.sql_transaction", New: func() caddy.Module { return new(SQLTransactionHandler) }}
}

func (h *SQLTransactionHandler) Validate() error {
	if !runtime.ValidName(h.Database) {
		return errors.New("sql_transaction requires a valid database name")
	}
	switch h.Isolation {
	case "", "read_committed", "repeatable_read", "serializable":
	default:
		return errors.New("sql_transaction has an unsupported isolation level")
	}
	if h.Timeout < 0 {
		return errors.New("sql_transaction timeout cannot be negative")
	}
	if h.Retries != 0 {
		return errors.New("sql_transaction retries must be zero because Caddy routes may have side effects")
	}
	if h.RollbackStatus != 0 && (h.RollbackStatus < 400 || h.RollbackStatus > 599) {
		return errors.New("sql_transaction rollback_status must be between 400 and 599")
	}
	if h.MaxResponseBytes < 0 || h.MaxResponseBytes > defaultTransactionResponseLimit {
		return errors.New("sql_transaction max_response_bytes must be between zero and 4 MiB")
	}
	if h.Route == nil || len(h.Route.Routes) != 1 {
		return errors.New("sql_transaction requires exactly one nested route")
	}
	if h.Route.Errors != nil {
		return errors.New("sql_transaction errors must be handled by the outer Caddy handle_errors route")
	}
	return nil
}

func (h *SQLTransactionHandler) Provision(ctx caddy.Context) error {
	if err := h.Validate(); err != nil {
		return err
	}
	app, err := configuredApp(ctx)
	if err != nil {
		return err
	}
	dbConfig, ok := app.DatabaseConfig(h.Database)
	if !ok {
		return fmt.Errorf("sql_transaction references unknown database %q", h.Database)
	}
	if dbConfig.Driver == "sqlite" {
		if h.Isolation == "repeatable_read" {
			return errors.New("SQLite adapter does not support repeatable_read isolation")
		}
		if h.ReadOnly {
			return errors.New("SQLite adapter does not support read_only transactions")
		}
	}
	if err := h.Route.Provision(ctx); err != nil {
		return fmt.Errorf("provisioning sql_transaction route: %w", err)
	}
	h.routeHandler = h.Route.Routes.Compile(terminalHandler)
	if err := validateTransactionRoute(h.Route.Routes, h.Database, app); err != nil {
		return err
	}
	h.app = app
	return nil
}

func validateTransactionRoute(routes caddyhttp.RouteList, databaseName string, app runtime.Application) error {
	for _, route := range routes {
		for _, handler := range route.Handlers {
			switch h := handler.(type) {
			case *SQLTransactionHandler:
				return errors.New("nested sql_transaction is not supported")
			case *SQLQueryHandler:
				if h.Database != "" && h.Database != databaseName {
					return fmt.Errorf("sql_query %q database %q does not match sql_transaction database %q", h.Name, h.Database, databaseName)
				}
				if h.Retries != 0 {
					return fmt.Errorf("sql_query %q retries are not allowed inside sql_transaction", h.Name)
				}
			case *SQLCacheHandler:
				return errors.New("sql_cache cannot run inside sql_transaction")
			case *SQLSSEHandler:
				return errors.New("sql_sse cannot run inside sql_transaction")
			default:
				module := caddy.GetModuleName(handler)
				if subroute, ok := handler.(*caddyhttp.Subroute); ok {
					if err := validateTransactionRoute(subroute.Routes, databaseName, app); err != nil {
						return err
					}
				}
				if strings.HasPrefix(module, "http.handlers.reverse_proxy") || module == "http.handlers.grpc" || module == "http.handlers.websockets" {
					return fmt.Errorf("handler %s is not allowed inside sql_transaction", module)
				}
			}
		}
	}
	return nil
}

func (h *SQLTransactionHandler) ServeHTTP(w http.ResponseWriter, r *http.Request, next caddyhttp.Handler) error {
	r, state := ensureSQLRequestState(r)
	if h.app == nil || h.app.Database(h.Database) == nil {
		setSQLError(r, state, "database_unavailable")
		return caddyhttp.Error(http.StatusServiceUnavailable, errors.New("database_unavailable"))
	}
	if state.transaction != nil {
		setSQLError(r, state, "nested_transaction")
		return caddyhttp.Error(http.StatusInternalServerError, errors.New("nested_transaction"))
	}
	timeout := time.Duration(h.Timeout)
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	level := sql.LevelDefault
	switch h.Isolation {
	case "read_committed", "":
		level = sql.LevelReadCommitted
	case "repeatable_read":
		level = sql.LevelRepeatableRead
	case "serializable":
		level = sql.LevelSerializable
	}
	tx, err := h.app.Database(h.Database).BeginTx(ctx, &sql.TxOptions{Isolation: level, ReadOnly: h.ReadOnly})
	if err != nil {
		setSQLError(r, state, "database_unavailable")
		return caddyhttp.Error(http.StatusServiceUnavailable, errors.New("database_unavailable"))
	}
	state.mu.Lock()
	state.transaction = tx
	state.transactionDB = h.Database
	state.rollbackStatus = h.RollbackStatus
	state.invalidations = nil
	state.mu.Unlock()
	limit := h.MaxResponseBytes
	if limit <= 0 {
		limit = defaultTransactionResponseLimit
	}
	buffer := newTransactionResponse(limit)
	if h.routeHandler != nil {
		err = h.routeHandler.ServeHTTP(buffer, r)
	} else if h.Route == nil {
		err = errors.New("transaction route is unavailable")
	} else {
		err = h.Route.ServeHTTP(buffer, r, terminalHandler)
	}
	state.mu.Lock()
	invalidations := append([]runtime.Invalidation(nil), state.invalidations...)
	state.transaction = nil
	state.transactionDB = ""
	state.invalidations = nil
	state.mu.Unlock()
	if buffer.exceeded {
		_ = tx.Rollback()
		setSQLError(r, state, "response_limit_exceeded")
		return caddyhttp.Error(http.StatusInternalServerError, errors.New("response_limit_exceeded"))
	}
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	if ctx.Err() != nil {
		_ = tx.Rollback()
		setSQLError(r, state, "request_cancelled")
		return caddyhttp.Error(499, errors.New("request_cancelled"))
	}
	rollbackStatus := h.RollbackStatus
	if rollbackStatus == 0 {
		rollbackStatus = 400
	}
	if buffer.status >= rollbackStatus {
		if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
			setSQLError(r, state, "transaction_rollback_failed")
			return caddyhttp.Error(http.StatusInternalServerError, errors.New("transaction_rollback_failed"))
		}
		buffer.FlushTo(w)
		return nil
	}
	if err := tx.Commit(); err != nil {
		for i := range invalidations {
			invalidations[i].All = true
			invalidations[i].Keys = nil
		}
		h.app.ApplyInvalidations(r, h.Database, invalidations)
		setSQLError(r, state, "commit_outcome_unknown")
		return caddyhttp.Error(http.StatusServiceUnavailable, errors.New("commit_outcome_unknown"))
	}
	h.app.ApplyInvalidations(r, h.Database, invalidations)
	if buffer.status == 0 && len(buffer.body) == 0 {
		copyHeaders(w.Header(), buffer.header)
		if next != nil {
			return next.ServeHTTP(w, r)
		}
		return nil
	}
	buffer.FlushTo(w)
	return nil
}

var terminalHandler caddyhttp.Handler = caddyhttp.HandlerFunc(func(http.ResponseWriter, *http.Request) error { return nil })

type transactionResponse struct {
	header   http.Header
	status   int
	body     []byte
	limit    int64
	exceeded bool
}

func newTransactionResponse(limit int64) *transactionResponse {
	return &transactionResponse{header: make(http.Header), limit: limit}
}

func (w *transactionResponse) Header() http.Header { return w.header }
func (w *transactionResponse) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}
func (w *transactionResponse) Write(body []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	remaining := w.limit - int64(len(w.body))
	if int64(len(body)) > remaining {
		w.exceeded = true
		if remaining > 0 {
			w.body = append(w.body, body[:remaining]...)
		}
		return 0, errors.New("transaction response exceeded configured limit")
	}
	w.body = append(w.body, body...)
	return len(body), nil
}
func (w *transactionResponse) FlushTo(dst http.ResponseWriter) {
	copyHeaders(dst.Header(), w.header)
	status := w.status
	if status == 0 {
		status = http.StatusOK
	}
	dst.WriteHeader(status)
	_, _ = dst.Write(w.body)
}

func copyHeaders(dst, src http.Header) {
	for key, values := range src {
		dst[key] = append([]string(nil), values...)
	}
}

var _ caddy.Validator = (*SQLTransactionHandler)(nil)
var _ caddy.Provisioner = (*SQLTransactionHandler)(nil)
var _ caddyhttp.MiddlewareHandler = (*SQLTransactionHandler)(nil)
