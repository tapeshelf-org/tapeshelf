package store

import (
	"context"
	"database/sql"
)

// prepared runs the queries of one transaction and prepares those that come more
// than once. SQLite compiles a statement together with its triggers, and for
// many small writes that takes longer than running it. The statements are closed
// with the transaction.
//
// Like the transaction, it is for one goroutine.
type prepared struct {
	tx *sql.Tx
	// short is true when every statement is so short that a cancelled context
	// needs to stop only the next one. For a context that can stop a running
	// statement, the driver starts a goroutine each time.
	short bool
	// statements has nil for a query that came once.
	statements map[string]*sql.Stmt
}

func prepare(tx *sql.Tx, short bool) *prepared {
	return &prepared{tx: tx, short: short, statements: map[string]*sql.Stmt{}}
}

// context returns the context for running one statement.
func (p *prepared) context(ctx context.Context) context.Context {
	if p.short && ctx.Err() == nil {
		return context.WithoutCancel(ctx)
	}
	return ctx
}

// statement returns nil for a query that comes for the first time.
func (p *prepared) statement(ctx context.Context, query string) (*sql.Stmt, error) {
	stmt, known := p.statements[query]
	if known && stmt == nil {
		var err error
		if stmt, err = p.tx.PrepareContext(ctx, query); err != nil {
			return nil, err
		}
	}
	p.statements[query] = stmt
	return stmt, nil
}

func (p *prepared) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	ctx = p.context(ctx)
	stmt, err := p.statement(ctx, query)
	if err != nil {
		return nil, err
	}
	if stmt == nil {
		return p.tx.ExecContext(ctx, query, args...)
	}
	return stmt.ExecContext(ctx, args...)
}

func (p *prepared) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	ctx = p.context(ctx)
	stmt, err := p.statement(ctx, query)
	if err != nil {
		return nil, err
	}
	if stmt == nil {
		return p.tx.QueryContext(ctx, query, args...)
	}
	return stmt.QueryContext(ctx, args...)
}

func (p *prepared) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	ctx = p.context(ctx)
	stmt, err := p.statement(ctx, query)
	if err != nil || stmt == nil {
		// It returns the error of a query that cannot be prepared.
		return p.tx.QueryRowContext(ctx, query, args...)
	}
	return stmt.QueryRowContext(ctx, args...)
}

func (p *prepared) PrepareContext(ctx context.Context, query string) (*sql.Stmt, error) {
	return p.tx.PrepareContext(ctx, query)
}
