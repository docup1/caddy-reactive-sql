// Package jobs executes periodic SQL inside a managed transaction.
package jobs

import (
	"context"
	"database/sql"
	"errors"

	"github.com/docup1/caddy-reactive-sql/internal/executor"
	"github.com/docup1/caddy-reactive-sql/internal/model"
)

// ErrCommitUnknown means the statement may have committed. The caller must
// invalidate conservatively and stop scheduling this job until an operator reloads.
var ErrCommitUnknown = errors.New("job commit outcome unknown")

// Run executes one statement and returns validated rows only after commit.
func Run(ctx context.Context, db *sql.DB, driver, query string, schema model.Model) ([]map[string]any, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	result, err := executor.ExecuteStrictRows(ctx, tx, driver, query, &schema)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		if executor.IsRetryableError(err) {
			return nil, err
		}
		return nil, ErrCommitUnknown
	}
	return result.Value.([]map[string]any), nil
}
