package transaction

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"sync/atomic"
	"time"

	"github.com/docup1/caddy-reactive-sql/internal/result"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrCommitUnknown = errors.New("commit outcome unknown")
var retriesTotal atomic.Uint64

func RetryCount() uint64 { return retriesTotal.Load() }

type Options struct {
	Isolation string
	ReadOnly  bool
	Timeout   time.Duration
	Retries   int
}

func Execute(ctx context.Context, pool *pgxpool.Pool, opts Options, query string, args []any, shape string) ([]byte, error) {
	if opts.Timeout <= 0 {
		opts.Timeout = 5 * time.Second
	}
	if opts.Retries < 0 || opts.Retries > 5 {
		return nil, errors.New("invalid retry count")
	}
	ctx, cancel := context.WithTimeout(ctx, opts.Timeout)
	defer cancel()
	var level pgx.TxIsoLevel
	switch opts.Isolation {
	case "", "read_committed":
		level = pgx.ReadCommitted
	case "repeatable_read":
		level = pgx.RepeatableRead
	case "serializable":
		level = pgx.Serializable
	default:
		return nil, errors.New("invalid isolation")
	}
	txOptions := pgx.TxOptions{IsoLevel: level, AccessMode: accessMode(opts.ReadOnly)}
	return executeWithRetries(ctx, opts.Retries, func() ([]byte, error) {
		return executeOnce(ctx, pool, txOptions, query, args, shape)
	})
}

func executeWithRetries(ctx context.Context, retries int, execute func() ([]byte, error)) ([]byte, error) {
	for attempt := 0; ; attempt++ {
		data, err := execute()
		if err == nil || !retryableTransactionError(err) || attempt >= retries {
			return data, err
		}
		retriesTotal.Add(1)
		delay := time.Duration(10*(1<<attempt)+rand.Intn(10)) * time.Millisecond
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func retryableTransactionError(err error) bool {
	if errors.Is(err, ErrCommitUnknown) {
		return false
	}
	var pgerr *pgconn.PgError
	return errors.As(err, &pgerr) && (pgerr.Code == "40001" || pgerr.Code == "40P01")
}
func accessMode(readOnly bool) pgx.TxAccessMode {
	if readOnly {
		return pgx.ReadOnly
	}
	return pgx.ReadWrite
}
func executeOnce(ctx context.Context, pool *pgxpool.Pool, opts pgx.TxOptions, query string, args []any, shape string) ([]byte, error) {
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Release()
	tx, err := conn.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	defer func() {
		rollbackCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = tx.Rollback(rollbackCtx)
	}()
	rows, err := tx.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	fields := rows.FieldDescriptions()
	columns := make([]result.Column, len(fields))
	for i, f := range fields {
		columns[i].Name = f.Name
		if typ, ok := conn.Conn().TypeMap().TypeForOID(f.DataTypeOID); ok {
			columns[i].Type = typ.Name
		}
	}
	values := make([][]any, 0)
	for rows.Next() {
		v, e := rows.Values()
		if e != nil {
			rows.Close()
			return nil, e
		}
		for i, val := range v {
			if n, ok := val.(pgtype.Numeric); ok {
				if x, e := n.Value(); e == nil {
					v[i] = x
				} else {
					rows.Close()
					return nil, e
				}
			}
		}
		values = append(values, v)
		if len(values) > 10000 {
			rows.Close()
			return nil, result.ErrLimit
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	data, err := result.Encode(columns, values, shape)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(ctx); err != nil {
		var p *pgconn.PgError
		if errors.As(err, &p) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %v", ErrCommitUnknown, err)
	}
	return data, nil
}
