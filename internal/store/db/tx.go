package db

import (
	"context"
	"database/sql"
	"errors"
)

// InTx runs fn with queries bound to one transaction. It commits when fn
// returns nil and rolls back otherwise. Called on queries that are already in
// a transaction, fn simply joins it.
//
// Write first inside fn: a transaction that starts by reading and then writes
// can fail with SQLITE_BUSY without waiting.
func (q *Queries) InTx(ctx context.Context, fn func(*Queries) error) error {
	if _, ok := q.db.(*sql.Tx); ok {
		return fn(q)
	}
	b, ok := q.db.(interface {
		BeginTx(ctx context.Context, opts *sql.TxOptions) (*sql.Tx, error)
	})
	if !ok {
		return errors.New("db: transactions not supported by this connection")
	}
	tx, err := b.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(q.WithTx(tx)); err != nil {
		return err
	}
	return tx.Commit()
}
