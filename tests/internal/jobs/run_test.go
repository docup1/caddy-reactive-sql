package jobs_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"sync/atomic"
	"testing"

	"github.com/docup1/caddy-reactive-sql/internal/jobs"
	"github.com/docup1/caddy-reactive-sql/internal/model"
	"github.com/jackc/pgx/v5/pgconn"
)

// A driver boundary is needed to reproduce a lost commit acknowledgement.
type commitConnector struct {
	commitErr  error
	wrongEmpty bool
	queries    atomic.Int32
}

func (c *commitConnector) Connect(context.Context) (driver.Conn, error) { return &commitConn{c}, nil }
func (c *commitConnector) Driver() driver.Driver                        { return commitDriver{c} }

type commitDriver struct{ c *commitConnector }

func (d commitDriver) Open(string) (driver.Conn, error) { return &commitConn{d.c}, nil }

type commitConn struct{ c *commitConnector }

func (c *commitConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("unsupported") }
func (c *commitConn) Close() error                        { return nil }
func (c *commitConn) Begin() (driver.Tx, error)           { return commitTx{c.c.commitErr}, nil }
func (c *commitConn) QueryContext(context.Context, string, []driver.NamedValue) (driver.Rows, error) {
	c.c.queries.Add(1)
	if c.c.wrongEmpty {
		return &wrongRows{}, nil
	}
	return &oneRow{}, nil
}

type commitTx struct{ err error }

func (tx commitTx) Commit() error   { return tx.err }
func (tx commitTx) Rollback() error { return nil }

type oneRow struct{ read bool }

func (r *oneRow) Columns() []string { return []string{"id"} }
func (r *oneRow) Close() error      { return nil }
func (r *oneRow) Next(values []driver.Value) error {
	if r.read {
		return io.EOF
	}
	r.read = true
	values[0] = int64(42)
	return nil
}

func TestCommitAcknowledgementLostReturnsUnknownWithoutRetry(t *testing.T) {
	connector := &commitConnector{commitErr: errors.New("connection lost")}
	db := sql.OpenDB(connector)
	defer db.Close()
	rows, err := jobs.Run(context.Background(), db, "postgres", "SELECT 42 AS id", model.Model{Name: "game", Fields: []model.Field{{Name: "id", Type: "int64", Required: true}}})
	if !errors.Is(err, jobs.ErrCommitUnknown) || rows != nil {
		t.Fatalf("rows=%v err=%v", rows, err)
	}
	if n := connector.queries.Load(); n != 1 {
		t.Fatalf("queries=%d, want 1", n)
	}
}

func TestKnownTransactionAbortIsNotUnknown(t *testing.T) {
	abort := &pgconn.PgError{Code: "40001"}
	connector := &commitConnector{commitErr: abort}
	db := sql.OpenDB(connector)
	defer db.Close()
	_, err := jobs.Run(context.Background(), db, "postgres", "SELECT 42 AS id", model.Model{Name: "game", Fields: []model.Field{{Name: "id", Type: "int64", Required: true}}})
	if !errors.Is(err, abort) || errors.Is(err, jobs.ErrCommitUnknown) {
		t.Fatalf("err=%v", err)
	}
	if n := connector.queries.Load(); n != 1 {
		t.Fatalf("queries=%d, want 1", n)
	}
}

type wrongRows struct{}

func (*wrongRows) Columns() []string         { return []string{"wrong"} }
func (*wrongRows) Close() error              { return nil }
func (*wrongRows) Next([]driver.Value) error { return io.EOF }

func TestEmptyResultStillRequiresDeclaredColumns(t *testing.T) {
	connector := &commitConnector{wrongEmpty: true}
	db := sql.OpenDB(connector)
	defer db.Close()
	_, err := jobs.Run(context.Background(), db, "postgres", "SELECT 42 AS wrong WHERE false", model.Model{Name: "game", Fields: []model.Field{{Name: "id", Type: "int64", Required: true}}})
	if err == nil {
		t.Fatal("expected a result contract error before commit")
	}
}
