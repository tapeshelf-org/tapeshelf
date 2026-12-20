package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"strings"
	"time"

	"modernc.org/sqlite"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// maxStatements is how many statements a connection keeps. The queries of the application are
// fewer. Only those with a list of values have a text for each length.
const maxStatements = 500

// openDB opens the database with connections that keep their statements. SQLite compiles a
// statement together with its triggers, and for most queries that takes longer than running it.
//
// SQLite itself compiles a statement again when the schema has changed, so one that was kept is
// never out of date.
func openDB(dsn string) (*sql.DB, error) {
	c, err := sqlite.NewConnector(dsn)
	if err != nil {
		return nil, err
	}
	return sql.OpenDB(connector{c}), nil
}

type connector struct{ driver.Connector }

func (c connector) Connect(ctx context.Context) (driver.Conn, error) {
	opened, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	inner, ok := opened.(driverConn)
	if !ok {
		return nil, fmt.Errorf("the driver of SQLite has another connection than expected: %T", opened)
	}
	return &conn{driverConn: inner, statements: map[string]*statement{}}, nil
}

// driverConn is everything that database/sql uses of a connection of the driver.
type driverConn interface {
	driver.Conn
	driver.ConnBeginTx
	driver.ConnPrepareContext
	driver.ExecerContext
	driver.QueryerContext
	driver.Pinger
	driver.SessionResetter
	driver.Validator
}

// conn is a connection that keeps its statements. Like every connection, it is for one
// goroutine at a time; database/sql sees to that.
type conn struct {
	driverConn
	statements map[string]*statement
}

// statement is one that was compiled.
type statement struct {
	driver.Stmt
	// open means that somebody still reads its rows. It can run only once at a time.
	open bool
	// quick is true if it was fast the last time. See quickLimit.
	quick bool
}

// statement returns the statement of a query, or nil if the query must be compiled each time.
func (c *conn) statement(ctx context.Context, query string) (*statement, error) {
	if s := c.statements[query]; s != nil {
		if s.open {
			return nil, nil
		}
		return s, nil
	}
	// Some pragmas do their work while they are compiled.
	if strings.HasPrefix(query, "PRAGMA") {
		return nil, nil
	}
	if len(c.statements) >= maxStatements {
		for text, s := range c.statements {
			if !s.open {
				s.Close()
				delete(c.statements, text)
			}
		}
	}
	compiled, err := c.PrepareContext(ctx, query)
	if err != nil {
		return nil, err
	}
	s := &statement{Stmt: compiled}
	c.statements[query] = s
	return s, nil
}

func (c *conn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	s, err := c.statement(ctx, query)
	if err != nil {
		return nil, err
	}
	if s == nil {
		return c.driverConn.ExecContext(ctx, query, args)
	}
	return s.Stmt.(driver.StmtExecContext).ExecContext(ctx, args)
}

func (c *conn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if w, ok := ctx.(watched); ok {
		ctx = w.Context
	}
	s, err := c.statement(ctx, query)
	if err != nil {
		return nil, err
	}
	if s == nil {
		return c.driverConn.QueryContext(ctx, query, args)
	}
	running := ctx
	if s.quick {
		running = context.WithoutCancel(ctx)
	}
	began := time.Now()
	found, err := s.Stmt.(driver.StmtQueryContext).QueryContext(running, args)
	// With an error, it may not even have begun.
	s.quick = err == nil && time.Since(began) < quickLimit
	if err != nil {
		return nil, err
	}
	s.open = true
	return &rows{found, s, ctx}, nil
}

func (c *conn) Close() error {
	for _, s := range c.statements {
		s.Close()
	}
	clear(c.statements)
	return c.driverConn.Close()
}

// rows are those of a statement that the connection keeps.
type rows struct {
	driver.Rows
	of  *statement
	ctx context.Context // of the caller
}

func (r *rows) Next(into []driver.Value) error {
	if err := r.ctx.Err(); err != nil {
		return err
	}
	return r.Rows.Next(into)
}

func (r *rows) Close() error {
	defer func() { r.of.open = false }()
	return r.Rows.Close()
}

// quickLimit is how long a statement may take to its first row without being watched the next
// time. To stop one when a context ends, the driver starts a goroutine each time, which takes
// about as long as a small query. And database/sql starts another one, also in every
// transaction. So runner leaves database/sql no context that can end, and conn decides:
// a statement is watched the first time, and as long as it is slow.
const quickLimit = 10 * time.Millisecond

// watched is a context that cannot end, for database/sql, around the one of the caller.
type watched struct{ context.Context }

func (watched) Deadline() (time.Time, bool) { return time.Time{}, false }
func (watched) Done() <-chan struct{}       { return nil }
func (watched) Err() error                  { return nil }

// runner runs queries on a pool or on one of its connections. No statement begins after the
// context has ended.
type runner struct {
	gen.DBTX
	// reads is true if a statement may take long, and must stop when the context ends. Those
	// that write are short, so only the next one is stopped.
	reads bool
}

func (r runner) context(ctx context.Context) context.Context {
	switch {
	case ctx.Err() != nil:
		return ctx
	case r.reads:
		return watched{ctx}
	}
	return context.WithoutCancel(ctx)
}

func (r runner) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return r.DBTX.ExecContext(r.context(ctx), query, args...)
}

func (r runner) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return r.DBTX.QueryContext(r.context(ctx), query, args...)
}

func (r runner) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return r.DBTX.QueryRowContext(r.context(ctx), query, args...)
}
