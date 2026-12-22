package db

import (
	"context"
	"database/sql"
)

// InTx runs fn in one transaction and rolls it all back if fn fails. Called on
// queries already in a transaction, fn joins it.
//
// Start fn with a write when it writes at all: SQLite then waits its turn up
// front, where a transaction that reads first can be refused later.
func (q *Queries) InTx(ctx context.Context, fn func(*Queries) error) error {
	conn, ok := q.db.(*sql.DB)
	if !ok {
		return fn(q)
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(q.WithTx(tx)); err != nil {
		return err
	}
	return tx.Commit()
}
