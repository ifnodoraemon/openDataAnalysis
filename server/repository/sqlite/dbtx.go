package sqlite

import (
	"context"
	"database/sql"
)

// DBTX is an abstraction over *sql.DB and *sql.Tx, allowing repository methods
// to run identically inside and outside explicit transactions.
type DBTX interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}
