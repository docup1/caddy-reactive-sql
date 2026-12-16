package executor

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/docup1/caddy-reactive-sql/internal/config"
	"github.com/docup1/caddy-reactive-sql/internal/database"
	"github.com/docup1/caddy-reactive-sql/internal/model"
	"github.com/jackc/pgx/v5/pgconn"
)

const MaxRows = 10000
const MaxResultBytes = 4 << 20

var ErrContract = errors.New("SQL result violates its declared shape or model")
var ErrNotFound = errors.New("row not found")
var ErrLimit = errors.New("result limit exceeded")

// IsRetryableError reports only adapter errors that guarantee the current
// statement transaction was aborted and can safely be run again.
func IsRetryableError(err error) bool {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code == "40001" || pgErr.Code == "40P01"
	}
	var coded interface{ Code() int }
	if errors.As(err, &coded) {
		code := coded.Code() & 0xff
		return code == 5 || code == 6
	}
	return false
}

// RunWithRetries retries only adapter errors that guarantee the current
// statement transaction was aborted. Callers can reset request-scoped result
// state between attempts and observe each retry without exposing driver details.
func RunWithRetries(ctx context.Context, retries int, attempt func() error, reset func(), onRetry func()) error {
	for number := 0; ; number++ {
		err := attempt()
		if err == nil {
			return nil
		}
		if reset != nil {
			reset()
		}
		if number >= retries || ctx.Err() != nil || !IsRetryableError(err) {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		if onRetry != nil {
			onRetry()
		}
		delay := 10 * time.Millisecond << number
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

type Runner interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

type Result struct {
	Shape    string
	Value    any
	RowCount int64
	JSON     []byte
}

func Execute(ctx context.Context, runner Runner, driver, query string, bindings map[string]any, shape string, schema *model.Model) (Result, error) {
	return execute(ctx, runner, driver, query, bindings, shape, schema, false)
}

// ExecuteStrictRows also checks the declared columns when the result is empty.
func ExecuteStrictRows(ctx context.Context, runner Runner, driver, query string, schema *model.Model) (Result, error) {
	return execute(ctx, runner, driver, query, nil, "rows", schema, true)
}

func execute(ctx context.Context, runner Runner, driver, query string, bindings map[string]any, shape string, schema *model.Model, strictColumns bool) (Result, error) {
	var output Result
	output.Shape = shape
	if runner == nil {
		return output, errors.New("database runner is unavailable")
	}
	if err := config.ValidateSQL(query); err != nil {
		return output, err
	}
	statement, args, err := database.RewriteNamedParameters(query, driver, bindings)
	if err != nil {
		return output, err
	}
	if shape == "" {
		shape = "rows"
		output.Shape = shape
	}
	switch shape {
	case "rows", "row", "scalar", "none":
	default:
		return output, errors.New("invalid SQL result shape")
	}
	if shape != "none" && driver == "sqlite" && schema == nil {
		return output, errors.New("sqlite result models are required")
	}
	if shape == "none" {
		execResult, err := runner.ExecContext(ctx, statement, args...)
		if err != nil {
			return output, err
		}
		if affected, err := execResult.RowsAffected(); err == nil {
			output.RowCount = affected
		}
		return output, nil
	}
	rows, err := runner.QueryContext(ctx, statement, args...)
	if err != nil {
		return output, err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return output, err
	}
	columnTypes, err := rows.ColumnTypes()
	if err != nil {
		return output, err
	}
	if len(columns) == 0 || len(columns) != len(columnTypes) {
		return output, ErrContract
	}
	if shape == "scalar" && len(columns) != 1 {
		return output, fmt.Errorf("%w: scalar requires one column", ErrContract)
	}
	seen := make(map[string]bool, len(columns))
	for _, name := range columns {
		if name == "" || seen[name] {
			return output, fmt.Errorf("%w: duplicate or empty column name", ErrContract)
		}
		seen[name] = true
	}
	if strictColumns && schema != nil {
		if len(columns) != len(schema.Fields) {
			return output, ErrContract
		}
		for _, field := range schema.Fields {
			if !seen[field.Name] {
				return output, ErrContract
			}
		}
	}
	typedRows := make([]map[string]any, 0)
	wireRows := make([]map[string]any, 0)
	for rows.Next() {
		if len(typedRows) >= MaxRows {
			return output, ErrLimit
		}
		values := make([]any, len(columns))
		destinations := make([]any, len(columns))
		for i := range values {
			destinations[i] = &values[i]
		}
		if err = rows.Scan(destinations...); err != nil {
			return output, err
		}
		row := make(map[string]any, len(columns))
		for i, name := range columns {
			row[name] = rawSQLValue(values[i])
		}
		if schema != nil && shape == "scalar" {
			if len(schema.Fields) != 1 {
				return output, fmt.Errorf("%w: scalar result model must have exactly one field", ErrContract)
			}
			row = map[string]any{schema.Fields[0].Name: sqliteBoolean(row[columns[0]], schema.Fields[0].Type, driver)}
		} else if schema != nil && driver == "sqlite" {
			for _, field := range schema.Fields {
				if raw, ok := row[field.Name]; ok {
					row[field.Name] = sqliteBoolean(raw, field.Type, driver)
				}
			}
		}
		if schema != nil {
			row, err = schema.Normalize(row)
			if err != nil {
				return output, fmt.Errorf("%w: model validation failed", ErrContract)
			}
		} else {
			for i, name := range columns {
				row[name], err = genericSQLValue(columnTypes[i].DatabaseTypeName(), values[i])
				if err != nil {
					return output, fmt.Errorf("%w: unsupported database value", ErrContract)
				}
			}
		}
		wire := make(map[string]any, len(row))
		if schema == nil {
			for key, value := range row {
				wire[key] = value
			}
		} else {
			fields := make(map[string]model.Field, len(schema.Fields))
			for _, field := range schema.Fields {
				fields[field.Name] = field
			}
			for key, value := range row {
				encoded, e := wireValue(fields[key].Type, value)
				if e != nil {
					return output, fmt.Errorf("%w: model value cannot be encoded", ErrContract)
				}
				wire[key] = encoded
			}
		}
		typedRows = append(typedRows, row)
		wireRows = append(wireRows, wire)
	}
	if err = rows.Err(); err != nil {
		return output, err
	}
	output.RowCount = int64(len(typedRows))
	if (shape == "row" || shape == "scalar") && len(typedRows) == 0 {
		return output, ErrNotFound
	}
	if (shape == "row" || shape == "scalar") && len(typedRows) != 1 {
		return output, fmt.Errorf("%w: expected exactly one row", ErrContract)
	}
	switch shape {
	case "rows":
		output.Value = typedRows
		output.JSON, err = json.Marshal(wireRows)
	case "row":
		output.Value = typedRows[0]
		output.JSON, err = json.Marshal(wireRows[0])
	case "scalar":
		field := ""
		if schema == nil {
			field = columns[0]
		} else {
			field = schema.Fields[0].Name
		}
		output.Value = typedRows[0][field]
		output.JSON, err = json.Marshal(wireRows[0][field])
	}
	if err != nil {
		return output, err
	}
	if len(output.JSON) > MaxResultBytes {
		return output, ErrLimit
	}
	return output, nil
}

func rawSQLValue(value any) any {
	if data, ok := value.([]byte); ok {
		return string(data)
	}
	return value
}

func sqliteBoolean(value any, typ, driver string) any {
	if driver != "sqlite" || typ != "bool" {
		return value
	}
	switch n := value.(type) {
	case int64:
		if n == 0 {
			return false
		}
		if n == 1 {
			return true
		}
	case int:
		if n == 0 {
			return false
		}
		if n == 1 {
			return true
		}
	}
	return value
}

func genericSQLValue(databaseType string, raw any) (any, error) {
	typ := strings.ToUpper(databaseType)
	switch value := raw.(type) {
	case nil, bool, string:
		return value, nil
	case int64:
		if typ == "INT8" || typ == "BIGINT" {
			return strconv.FormatInt(value, 10), nil
		}
		return value, nil
	case float64:
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return nil, errors.New("non-finite SQL result")
		}
		if typ == "NUMERIC" || typ == "DECIMAL" {
			return strconv.FormatFloat(value, 'f', -1, 64), nil
		}
		return value, nil
	case []byte:
		text := string(value)
		if typ == "JSON" || typ == "JSONB" {
			if !json.Valid(value) {
				return nil, errors.New("invalid JSON result")
			}
			return json.RawMessage(value), nil
		}
		if typ == "NUMERIC" || typ == "DECIMAL" {
			return text, nil
		}
		return text, nil
	case time.Time:
		return value.UTC().Format(time.RFC3339Nano), nil
	default:
		return nil, fmt.Errorf("unsupported SQL type %T", raw)
	}
}

func wireValue(typ string, value any) (any, error) {
	if value == nil {
		return nil, nil
	}
	switch typ {
	case "int64":
		if number, ok := value.(int64); ok {
			return strconv.FormatInt(number, 10), nil
		}
	case "numeric":
		if number, ok := value.(string); ok {
			return number, nil
		}
	case "uuid":
		if uuid, ok := value.(string); ok {
			return strings.ToLower(uuid), nil
		}
	case "json":
		if data, ok := value.(json.RawMessage); ok && json.Valid(data) {
			return data, nil
		}
	case "timestamptz":
		if stamp, ok := value.(time.Time); ok {
			return stamp.UTC().Format(time.RFC3339Nano), nil
		}
	case "text", "bool":
		return value, nil
	}
	return nil, errors.New("incompatible typed SQL result")
}

func WireValue(typ string, value any) (any, error) { return wireValue(typ, value) }
