package reactivesql

import (
	"context"
	"database/sql"
	"net/http"
	"sync"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
	"github.com/docup1/caddy-reactive-sql/internal/executor"
	"github.com/docup1/caddy-reactive-sql/internal/model"
	"github.com/docup1/caddy-reactive-sql/internal/params"
)

type sqlRequestStateKey struct{}

type sqlInputValue struct {
	Values map[string]any
	Model  model.Model
}

type resourceInvalidation struct {
	Resource string
	All      bool
	Keys     map[string]any
}

type sqlRequestState struct {
	mu             sync.RWMutex
	sources        *params.SourceContext
	inputs         map[string]sqlInputValue
	results        map[string]executor.Result
	resultModels   map[string]model.Model
	transaction    *sql.Tx
	transactionDB  string
	cacheDatabase  string
	rollbackStatus int
	invalidations  []resourceInvalidation
	errorCode      string
	errorRequestID string
}

func ensureSQLRequestState(r *http.Request) (*http.Request, *sqlRequestState) {
	if state, ok := r.Context().Value(sqlRequestStateKey{}).(*sqlRequestState); ok && state != nil {
		return r, state
	}
	state := &sqlRequestState{
		sources:        params.NewSourceContext(),
		inputs:         make(map[string]sqlInputValue),
		results:        make(map[string]executor.Result),
		resultModels:   make(map[string]model.Model),
		rollbackStatus: 400,
	}
	ctx := r.Context()
	if _, ok := ctx.Value(caddyhttp.VarsCtxKey).(map[string]any); !ok {
		ctx = context.WithValue(ctx, caddyhttp.VarsCtxKey, make(map[string]any))
	}
	if _, ok := ctx.Value(caddy.ReplacerCtxKey).(*caddy.Replacer); !ok {
		ctx = context.WithValue(ctx, caddy.ReplacerCtxKey, caddy.NewReplacer())
	}
	ctx = context.WithValue(ctx, sqlRequestStateKey{}, state)
	return r.WithContext(ctx), state
}

func requestSQLState(r *http.Request) *sqlRequestState {
	state, _ := r.Context().Value(sqlRequestStateKey{}).(*sqlRequestState)
	return state
}

func setSQLVar(r *http.Request, name string, value any) {
	caddyhttp.SetVar(r.Context(), name, value)
	if replacer, ok := r.Context().Value(caddy.ReplacerCtxKey).(*caddy.Replacer); ok {
		replacer.Set("http.vars."+name, value)
	}
}

func setSQLError(r *http.Request, state *sqlRequestState, code string) {
	if state != nil {
		state.mu.Lock()
		state.errorCode = code
		state.errorRequestID = requestID(r)
		state.mu.Unlock()
	}
	setSQLVar(r, "sql.error.code", code)
	setSQLVar(r, "sql.error.request_id", requestID(r))
}
