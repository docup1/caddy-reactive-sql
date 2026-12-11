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
	"github.com/jackc/pgx/v5/pgconn"
)

var errCommitOutcomeUnknown = errors.New("commit outcome unknown")

type SQLInputHandler struct {
	Name  string           `json:"name"`
	Model string           `json:"model"`
	Binds []params.Binding `json:"bind,omitempty"`
	app   runtime.Application
}

func (SQLInputHandler) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{ID: "http.handlers.sql_input", New: func() caddy.Module { return new(SQLInputHandler) }}
}

func (h *SQLInputHandler) Validate() error {
	if !runtime.ValidName(h.Name) || !runtime.ValidName(h.Model) {
		return errors.New("sql_input requires valid name and model")
	}
	seen := make(map[string]bool, len(h.Binds))
	for _, bind := range h.Binds {
		if !validFieldName(bind.Field) || seen[bind.Field] {
			return fmt.Errorf("sql_input has invalid or duplicate field %q", bind.Field)
		}
		if err := params.ValidateSource(bind.Source); err != nil {
			return err
		}
		seen[bind.Field] = true
	}
	return nil
}

func (h *SQLInputHandler) Provision(ctx caddy.Context) error {
	if err := h.Validate(); err != nil {
		return err
	}
	app, err := configuredApp(ctx)
	if err != nil {
		return err
	}
	schema, ok := app.Model(h.Model)
	if !ok {
		return fmt.Errorf("sql_input %q references unknown model %q", h.Name, h.Model)
	}
	if err := validateModelBindings(schema, h.Binds); err != nil {
		return fmt.Errorf("sql_input %q: %w", h.Name, err)
	}
	h.app = app
	return nil
}

func (h *SQLInputHandler) ServeHTTP(w http.ResponseWriter, r *http.Request, next caddyhttp.Handler) error {
	r, state := ensureSQLRequestState(r)
	if h.app == nil {
		setSQLError(r, state, "service_unavailable")
		return caddyhttp.Error(http.StatusServiceUnavailable, errors.New("service_unavailable"))
	}
	schema, ok := h.app.Model(h.Model)
	if !ok {
		setSQLError(r, state, "invalid_model")
		return caddyhttp.Error(http.StatusInternalServerError, errors.New("invalid_model"))
	}
	state.mu.RLock()
	_, duplicateName := state.inputs[h.Name]
	state.mu.RUnlock()
	if duplicateName {
		setSQLError(r, state, "duplicate_input_name")
		return caddyhttp.Error(http.StatusInternalServerError, errors.New("duplicate_input_name"))
	}
	values, err := state.sources.ResolveModel(r, schema, h.Binds, requestPlaceholder(r))
	if err != nil {
		status, code := http.StatusBadRequest, "invalid_input"
		if errors.Is(err, params.ErrBodyTooLarge) {
			status, code = http.StatusRequestEntityTooLarge, "request_too_large"
		}
		setSQLError(r, state, code)
		return caddyhttp.Error(status, errors.New(code))
	}
	if err := state.sources.SetInput(h.Name, values); err != nil {
		setSQLError(r, state, "invalid_input")
		return caddyhttp.Error(http.StatusInternalServerError, errors.New("invalid_input"))
	}
	state.mu.Lock()
	state.inputs[h.Name] = sqlInputValue{Values: values, Model: schema}
	state.mu.Unlock()
	if next == nil {
		return nil
	}
	return next.ServeHTTP(w, r)
}

type SQLBind struct {
	Name   string `json:"name"`
	Source string `json:"source"`
	Type   string `json:"type,omitempty"`
}

type InvalidationSpec struct {
	Resource string           `json:"resource"`
	All      bool             `json:"all,omitempty"`
	Keys     []params.Binding `json:"keys,omitempty"`
}

type SQLQueryHandler struct {
	Name        string             `json:"name"`
	Database    string             `json:"database,omitempty"`
	Query       string             `json:"query,omitempty"`
	File        string             `json:"file,omitempty"`
	Binds       []SQLBind          `json:"bind,omitempty"`
	Identifiers []SQLIdentifier    `json:"identifiers,omitempty"`
	ResultMode  string             `json:"result,omitempty"`
	Model       string             `json:"model,omitempty"`
	Expose      []string           `json:"expose,omitempty"`
	Invalidate  []InvalidationSpec `json:"invalidate,omitempty"`
	Timeout     caddy.Duration     `json:"timeout,omitempty"`
	Retries     int                `json:"retries,omitempty"`
	app         runtime.Application
	query       string
	schema      *model.Model
}

func (SQLQueryHandler) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{ID: "http.handlers.sql_query", New: func() caddy.Module { return new(SQLQueryHandler) }}
}

func (h *SQLQueryHandler) Validate() error {
	if !runtime.ValidName(h.Name) {
		return errors.New("sql_query requires a valid result name")
	}
	if h.Database != "" && !runtime.ValidName(h.Database) {
		return errors.New("sql_query has an invalid database name")
	}
	if (strings.TrimSpace(h.Query) == "") == (strings.TrimSpace(h.File) == "") {
		return errors.New("sql_query requires exactly one of query and file")
	}
	if h.File != "" && !filepath.IsAbs(h.File) {
		return errors.New("sql_query file must be an absolute path")
	}
	switch h.ResultMode {
	case "rows", "row", "scalar", "none":
	default:
		return errors.New("sql_query result must be rows, row, scalar, or none")
	}
	if h.Timeout < 0 {
		return errors.New("sql_query timeout cannot be negative")
	}
	if h.Retries < 0 || h.Retries > 5 {
		return errors.New("sql_query retries must be between zero and five")
	}
	if err := validateSQLIdentifierDefinitions(h.Identifiers); err != nil {
		return fmt.Errorf("sql_query identifier contract: %w", err)
	}
	seen := make(map[string]bool, len(h.Binds))
	for _, bind := range h.Binds {
		if !validFieldName(bind.Name) || seen[bind.Name] {
			return fmt.Errorf("sql_query has invalid or duplicate bind %q", bind.Name)
		}
		if err := params.ValidateSource(bind.Source); err != nil {
			return err
		}
		if bind.Type != "" && !model.SupportedType(bind.Type) {
			return fmt.Errorf("sql_query bind %q has unsupported type %q", bind.Name, bind.Type)
		}
		if bind.Type == "" && !strings.HasPrefix(bind.Source, "input.") && !strings.HasPrefix(bind.Source, "result.") {
			return fmt.Errorf("sql_query bind %q requires a type for non-model source", bind.Name)
		}
		seen[bind.Name] = true
	}
	seenExpose := make(map[string]bool, len(h.Expose))
	for _, name := range h.Expose {
		if !validFieldName(name) || seenExpose[name] {
			return fmt.Errorf("sql_query has invalid or duplicate exposed field %q", name)
		}
		seenExpose[name] = true
	}
	return nil
}

func (h *SQLQueryHandler) Provision(ctx caddy.Context) error {
	if err := h.Validate(); err != nil {
		return err
	}
	app, err := configuredApp(ctx)
	if err != nil {
		return err
	}
	if h.Database != "" {
		if _, ok := app.DatabaseConfig(h.Database); !ok {
			return fmt.Errorf("sql_query %q references unknown database %q", h.Name, h.Database)
		}
	}
	query := h.Query
	if h.File != "" {
		info, err := os.Stat(h.File)
		if err != nil {
			return fmt.Errorf("sql_query %q file is unavailable", h.Name)
		}
		if !info.Mode().IsRegular() || info.Size() > 1<<20 {
			return fmt.Errorf("sql_query %q file must be a regular file no larger than 1 MiB", h.Name)
		}
		data, err := os.ReadFile(h.File)
		if err != nil {
			return fmt.Errorf("sql_query %q file is unavailable", h.Name)
		}
		query = string(data)
	}
	compiledQuery, err := validateSQLIdentifiers(query, h.Identifiers)
	if err != nil {
		return fmt.Errorf("sql_query %q identifier contract: %w", h.Name, err)
	}
	if err := configValidateQuery(compiledQuery); err != nil {
		return fmt.Errorf("sql_query %q: %w", h.Name, err)
	}
	if h.Model != "" {
		schema, ok := app.Model(h.Model)
		if !ok {
			return fmt.Errorf("sql_query %q references unknown model %q", h.Name, h.Model)
		}
		h.schema = &schema
	}
	values := make(map[string]any, len(h.Binds))
	for _, bind := range h.Binds {
		values[bind.Name] = nil
	}
	driver := "postgres"
	if h.Database != "" {
		databaseConfig, _ := app.DatabaseConfig(h.Database)
		driver = databaseConfig.Driver
	}
	if _, _, err := database.RewriteNamedParameters(compiledQuery, driver, values); err != nil {
		return fmt.Errorf("sql_query %q bind contract: %w", h.Name, err)
	}
	for _, expose := range h.Expose {
		if h.ResultMode != "row" && h.ResultMode != "scalar" {
			return fmt.Errorf("sql_query %q can expose fields only for row or scalar results", h.Name)
		}
		if h.schema == nil {
			return fmt.Errorf("sql_query %q expose requires a result model", h.Name)
		}
		field, ok := findModelField(*h.schema, expose)
		if !ok || field.Type == "json" {
			return fmt.Errorf("sql_query %q cannot expose field %q", h.Name, expose)
		}
	}
	if err := h.validateInvalidations(app); err != nil {
		return fmt.Errorf("sql_query %q: %w", h.Name, err)
	}
	h.app = app
	h.query = query
	return nil
}

func (h *SQLQueryHandler) validateInvalidations(app runtime.Application) error {
	for _, invalidation := range h.Invalidate {
		resource, ok := app.Resource(invalidation.Resource)
		if !ok {
			return fmt.Errorf("unknown resource %q", invalidation.Resource)
		}
		if invalidation.All {
			if len(invalidation.Keys) != 0 {
				return errors.New("resource all invalidation cannot include keys")
			}
			continue
		}
		if len(invalidation.Keys) != len(resource.Keys) {
			return fmt.Errorf("resource %q invalidation requires all keys", invalidation.Resource)
		}
		seen := map[string]bool{}
		for _, key := range invalidation.Keys {
			if seen[key.Field] {
				return fmt.Errorf("resource %q key %q is duplicated", invalidation.Resource, key.Field)
			}
			seen[key.Field] = true
			if err := params.ValidateSource(key.Source); err != nil {
				return err
			}
			found := false
			for _, def := range resource.Keys {
				if def.Name == key.Field {
					found = true
					break
				}
			}
			if !found {
				return fmt.Errorf("resource %q has no key %q", invalidation.Resource, key.Field)
			}
		}
	}
	return nil
}

func (h *SQLQueryHandler) ServeHTTP(w http.ResponseWriter, r *http.Request, next caddyhttp.Handler) error {
	r, state := ensureSQLRequestState(r)
	if h.app == nil {
		setSQLError(r, state, "service_unavailable")
		return caddyhttp.Error(http.StatusServiceUnavailable, errors.New("service_unavailable"))
	}
	databaseName := h.Database
	if state.transaction != nil {
		if databaseName != "" && databaseName != state.transactionDB {
			setSQLError(r, state, "database_mismatch")
			return caddyhttp.Error(http.StatusInternalServerError, errors.New("database_mismatch"))
		}
		databaseName = state.transactionDB
	} else if databaseName == "" {
		state.mu.RLock()
		databaseName = state.cacheDatabase
		state.mu.RUnlock()
	}
	config, ok := h.app.DatabaseConfig(databaseName)
	db := h.app.Database(databaseName)
	if !ok || db == nil {
		setSQLError(r, state, "database_unavailable")
		return caddyhttp.Error(http.StatusServiceUnavailable, errors.New("database_unavailable"))
	}
	state.mu.RLock()
	_, duplicateName := state.results[h.Name]
	state.mu.RUnlock()
	if duplicateName {
		setSQLError(r, state, "duplicate_result_name")
		return caddyhttp.Error(http.StatusInternalServerError, errors.New("duplicate_result_name"))
	}
	binds, err := h.resolveBinds(r, state)
	if err != nil {
		setSQLError(r, state, "invalid_parameter")
		return caddyhttp.Error(http.StatusBadRequest, errors.New("invalid_parameter"))
	}
	query := h.query
	if query == "" {
		query = h.Query
	}
	query, _, err = resolveSQLIdentifiers(query, h.Identifiers, r, state, requestPlaceholder(r))
	if err != nil {
		setSQLError(r, state, "invalid_identifier")
		return caddyhttp.Error(http.StatusBadRequest, errors.New("invalid_identifier"))
	}
	timeout := time.Duration(h.Timeout)
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	ownTransaction := state.transaction == nil
	if !ownTransaction && h.Retries != 0 {
		setSQLError(r, state, "invalid_query_configuration")
		return caddyhttp.Error(http.StatusInternalServerError, errors.New("invalid_query_configuration"))
	}
	var schema *model.Model
	if h.schema != nil {
		schema = h.schema
	} else if h.Model != "" {
		if resolved, exists := h.app.Model(h.Model); exists {
			schema = &resolved
		} else {
			setSQLError(r, state, "invalid_model")
			return caddyhttp.Error(http.StatusInternalServerError, errors.New("invalid_model"))
		}
	}
	var invals []runtime.Invalidation
	attempt := func() error {
		runner := executor.Runner(db)
		var tx *sql.Tx
		if ownTransaction {
			tx, err = db.BeginTx(ctx, nil)
			if err != nil {
				return err
			}
			runner = tx
		} else {
			runner = state.transaction
		}
		queryResult, executeErr := executor.Execute(ctx, runner, config.Driver, query, binds, h.ResultMode, schema)
		if executeErr != nil {
			if ownTransaction {
				_ = tx.Rollback()
			}
			return executeErr
		}
		if storeErr := h.storeResult(r, state, queryResult); storeErr != nil {
			if ownTransaction {
				_ = tx.Rollback()
			}
			return storeErr
		}
		invals, err = h.resolveInvalidations(r, state)
		if err != nil {
			if ownTransaction {
				_ = tx.Rollback()
			}
			return err
		}
		if ownTransaction {
			if commitErr := tx.Commit(); commitErr != nil {
				if executor.IsRetryableError(commitErr) {
					_ = tx.Rollback()
					return commitErr
				}
				for i := range invals {
					invals[i].All = true
					invals[i].Keys = nil
				}
				h.app.ApplyInvalidations(r, databaseName, invals)
				return errCommitOutcomeUnknown
			}
			h.app.ApplyInvalidations(r, databaseName, invals)
		} else if len(invals) > 0 {
			state.mu.Lock()
			state.invalidations = append(state.invalidations, invals...)
			state.mu.Unlock()
		}
		return nil
	}
	resetResult := func() { h.clearResult(r, state) }
	if ownTransaction {
		err = executor.RunWithRetries(ctx, h.Retries, attempt, resetResult, func() {
			if metrics := h.app.Metrics(); metrics != nil {
				metrics.RecordRetry()
			}
		})
	} else {
		err = attempt()
	}
	if errors.Is(err, errCommitOutcomeUnknown) {
		setSQLError(r, state, "commit_outcome_unknown")
		return caddyhttp.Error(http.StatusServiceUnavailable, errors.New("commit_outcome_unknown"))
	}
	if err != nil {
		status, code := queryError(err)
		setSQLError(r, state, code)
		return caddyhttp.Error(status, errors.New(code))
	}
	if next == nil {
		return nil
	}
	return next.ServeHTTP(w, r)
}

func (h *SQLQueryHandler) resolveBinds(r *http.Request, state *sqlRequestState) (map[string]any, error) {
	values := make(map[string]any, len(h.Binds))
	for _, bind := range h.Binds {
		value, found, err := state.sources.ResolveValue(r, bind.Source, requestPlaceholder(r))
		if err != nil || !found {
			return nil, errors.New("required SQL bind is missing")
		}
		if strings.HasPrefix(bind.Source, "input.") {
			parts := strings.Split(bind.Source, ".")
			input, ok := state.inputs[parts[1]]
			if !ok {
				return nil, errors.New("referenced input is unavailable")
			}
			field, ok := findModelField(input.Model, parts[2])
			if !ok {
				return nil, errors.New("referenced input field is unavailable")
			}
			if bind.Type != "" && bind.Type != field.Type {
				return nil, errors.New("SQL bind type does not match model field")
			}
			if bind.Type != "" {
				value, err = field.Convert(value)
				if err != nil {
					return nil, err
				}
			}
		} else if bind.Type != "" {
			value, err = (model.Field{Type: bind.Type}).Convert(value)
			if err != nil {
				return nil, err
			}
		}
		values[bind.Name] = value
	}
	return values, nil
}

func (h *SQLQueryHandler) storeResult(r *http.Request, state *sqlRequestState, queryResult executor.Result) error {
	state.mu.Lock()
	state.results[h.Name] = queryResult
	if h.schema != nil {
		state.resultModels[h.Name] = *h.schema
	}
	state.mu.Unlock()
	refs := map[string]any{}
	switch value := queryResult.Value.(type) {
	case map[string]any:
		for key, fieldValue := range value {
			refs[key] = fieldValue
		}
	case nil:
	case any:
		if queryResult.Shape == "scalar" {
			refs["value"] = value
		}
	}
	if err := state.sources.SetResult(h.Name, refs); err != nil {
		return err
	}
	setSQLVar(r, "sql."+h.Name+".row_count", queryResult.RowCount)
	setSQLVar(r, "sql."+h.Name+".ok", true)
	if len(queryResult.JSON) > 0 {
		setSQLVar(r, "sql."+h.Name+".json", string(queryResult.JSON))
	} else {
		setSQLVar(r, "sql."+h.Name+".json", nil)
	}
	for _, expose := range h.Expose {
		if value, ok := refs[expose]; ok {
			setSQLVar(r, "sql."+h.Name+".field."+expose, value)
		}
	}
	return nil
}

func (h *SQLQueryHandler) clearResult(r *http.Request, state *sqlRequestState) {
	state.mu.Lock()
	delete(state.results, h.Name)
	delete(state.resultModels, h.Name)
	state.mu.Unlock()
	state.sources.DeleteResult(h.Name)
	for _, suffix := range []string{"row_count", "ok", "json"} {
		deleteSQLVar(r, "sql."+h.Name+"."+suffix)
	}
	for _, expose := range h.Expose {
		deleteSQLVar(r, "sql."+h.Name+".field."+expose)
	}
}

func deleteSQLVar(r *http.Request, name string) {
	if vars, ok := r.Context().Value(caddyhttp.VarsCtxKey).(map[string]any); ok {
		delete(vars, name)
	}
	if replacer, ok := r.Context().Value(caddy.ReplacerCtxKey).(*caddy.Replacer); ok {
		replacer.Delete("http.vars." + name)
	}
}

func (h *SQLQueryHandler) resolveInvalidations(r *http.Request, state *sqlRequestState) ([]runtime.Invalidation, error) {
	resolved := make([]runtime.Invalidation, 0, len(h.Invalidate))
	for _, spec := range h.Invalidate {
		invalidation := runtime.Invalidation{Resource: spec.Resource, All: spec.All}
		if !spec.All {
			invalidation.Keys = make(map[string]any, len(spec.Keys))
			for _, key := range spec.Keys {
				value, ok, err := state.sources.ResolveValue(r, key.Source, requestPlaceholder(r))
				if err != nil || !ok {
					return nil, errors.New("resource invalidation key is missing")
				}
				invalidation.Keys[key.Field] = value
			}
		}
		resolved = append(resolved, invalidation)
	}
	return resolved, nil
}

func configuredApp(ctx caddy.Context) (runtime.Application, error) {
	mod, err := ctx.AppIfConfigured(runtime.AppModuleID)
	if err != nil {
		return nil, fmt.Errorf("handler requires the reactive_sql global option: %w", err)
	}
	app, ok := mod.(runtime.Application)
	if !ok {
		return nil, fmt.Errorf("%s app has unexpected type %T", runtime.AppModuleID, mod)
	}
	return app, nil
}

func validateModelBindings(schema model.Model, bindings []params.Binding) error {
	seen := make(map[string]bool, len(bindings))
	for _, binding := range bindings {
		field, ok := findModelField(schema, binding.Field)
		if !ok {
			return fmt.Errorf("unknown model field %q", binding.Field)
		}
		if seen[binding.Field] {
			return fmt.Errorf("field %q is bound more than once", binding.Field)
		}
		if err := params.ValidateSource(binding.Source); err != nil {
			return err
		}
		_ = field
		seen[binding.Field] = true
	}
	for _, field := range schema.Fields {
		if field.Required && len(field.Default) == 0 && !seen[field.Name] {
			return fmt.Errorf("required field %q has no source or default", field.Name)
		}
	}
	return nil
}

func configValidateQuery(query string) error { return config.ValidateSQL(query) }

func requestPlaceholder(r *http.Request) params.Placeholder {
	return func(name string) (any, bool) {
		if replacer, ok := r.Context().Value(caddy.ReplacerCtxKey).(*caddy.Replacer); ok {
			return replacer.Get(name)
		}
		return nil, false
	}
}

func queryError(err error) (int, string) {
	switch {
	case errors.Is(err, executor.ErrNotFound):
		return http.StatusNotFound, "not_found"
	case errors.Is(err, executor.ErrLimit):
		return http.StatusInternalServerError, "result_limit_exceeded"
	case errors.Is(err, executor.ErrContract):
		return http.StatusInternalServerError, "result_contract_error"
	case errors.Is(err, context.DeadlineExceeded):
		return http.StatusGatewayTimeout, "sql_timeout"
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch {
		case pgErr.Code == "42501":
			return http.StatusForbidden, "database_forbidden"
		case pgErr.Code == "23505":
			return http.StatusConflict, "constraint_conflict"
		case strings.HasPrefix(pgErr.Code, "23"):
			return http.StatusUnprocessableEntity, "constraint_violation"
		case pgErr.Code == "57014":
			return http.StatusGatewayTimeout, "sql_timeout"
		case pgErr.Code == "40001", pgErr.Code == "40P01":
			return http.StatusConflict, "database_conflict"
		}
	}
	var coded interface{ Code() int }
	if errors.As(err, &coded) {
		switch coded.Code() & 0xff {
		case 19:
			return http.StatusUnprocessableEntity, "constraint_violation"
		case 5, 6:
			return http.StatusConflict, "database_busy"
		case 8:
			return http.StatusForbidden, "database_forbidden"
		}
	}
	var netErr interface{ Timeout() bool }
	if errors.As(err, &netErr) && netErr.Timeout() {
		return http.StatusGatewayTimeout, "database_timeout"
	}
	return http.StatusInternalServerError, "database_error"
}

func findModelField(schema model.Model, name string) (model.Field, bool) {
	for _, field := range schema.Fields {
		if field.Name == name {
			return field, true
		}
	}
	return model.Field{}, false
}

func validFieldName(value string) bool {
	if value == "" || !(value[0] == '_' || value[0] >= 'A' && value[0] <= 'Z' || value[0] >= 'a' && value[0] <= 'z') {
		return false
	}
	for i := 1; i < len(value); i++ {
		c := value[i]
		if !(c == '_' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

var _ caddy.Validator = (*SQLInputHandler)(nil)
var _ caddy.Provisioner = (*SQLInputHandler)(nil)
var _ caddy.Validator = (*SQLQueryHandler)(nil)
var _ caddy.Provisioner = (*SQLQueryHandler)(nil)
var _ caddyhttp.MiddlewareHandler = (*SQLInputHandler)(nil)
var _ caddyhttp.MiddlewareHandler = (*SQLQueryHandler)(nil)
