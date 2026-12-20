package store

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// onConn calls f with the only connection that the readers of a store have then.
func onConn(t *testing.T, s *Store, f func(*conn)) {
	t.Helper()
	s.readers.SetMaxOpenConns(1)
	c, err := s.readers.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.Raw(func(c any) error { f(c.(*conn)); return nil }); err != nil {
		t.Fatal(err)
	}
}

func TestStatements(t *testing.T) {
	s := mustOpen(t, t.TempDir(), nil)
	err := inTx(t.Context(), s.writer, "BEGIN IMMEDIATE", func(c *sql.Conn) error {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		r := runner{c, false}
		for i := range 3 {
			if _, err := r.ExecContext(ctx, "INSERT INTO scans (started_at) VALUES (?)", i); err != nil {
				return err
			}
			var n int
			if err := r.QueryRowContext(ctx, "SELECT count(*) FROM scans").Scan(&n); err != nil || n != i+1 {
				t.Errorf("%d rows, %v, want %d", n, err, i+1)
			}
			rows, err := r.QueryContext(ctx, "SELECT id FROM scans WHERE started_at = ?", i)
			if err != nil {
				return err
			}
			if !rows.Next() {
				t.Errorf("row %d is missing", i)
			}
			if err := rows.Close(); err != nil {
				return err
			}
			// A query that cannot be compiled says so each time.
			if err := r.QueryRowContext(ctx, "SELECT x FROM scans").Scan(&n); err == nil || !strings.Contains(err.Error(), "no such column") {
				t.Errorf("time %d: %v", i, err)
			}
		}
		cancel()
		if _, err := r.ExecContext(ctx, "INSERT INTO scans (started_at) VALUES (?)", 9); !errors.Is(err, context.Canceled) {
			t.Errorf("after cancelling: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Error(err)
	}
}

// A connection compiles a query once, also over several transactions, and not more queries
// than maxStatements stay.
func TestStatementsStay(t *testing.T) {
	s := mustOpen(t, t.TempDir(), nil)
	s.readers.SetMaxOpenConns(1)
	list := func() {
		t.Helper()
		if err := s.ReadTx(t.Context(), func(q *gen.Queries) error { _, err := q.ListSettings(t.Context()); return err }); err != nil {
			t.Fatal(err)
		}
	}
	kept := func() (one *statement, all int) {
		onConn(t, s, func(c *conn) {
			for query, s := range c.statements {
				if strings.Contains(query, "name: ListSettings ") {
					one = s
				}
			}
			all = len(c.statements)
		})
		return one, all
	}
	list()
	first, _ := kept()
	list()
	if again, _ := kept(); first == nil || again != first {
		t.Errorf("the statement %p became %p", first, again)
	}
	for i := range maxStatements + 10 {
		var n int
		if err := s.readers.QueryRowContext(t.Context(), "SELECT "+strconv.Itoa(i)).Scan(&n); err != nil || n != i {
			t.Fatalf("%d, %v, want %d", n, err, i)
		}
	}
	if _, all := kept(); all > maxStatements {
		t.Errorf("the connection keeps %d statements", all)
	}
	list()
}

// A statement that was kept sees a schema that another connection has changed.
func TestStatementsAfterAChangeOfTheSchema(t *testing.T) {
	s := mustOpen(t, t.TempDir(), nil)
	for _, schema := range []string{"CREATE TABLE things (a) STRICT", "DROP TABLE things", "CREATE TABLE things (b TEXT, a TEXT) STRICT"} {
		schema = strings.Replace(schema, "(a)", "(a INTEGER)", 1)
		if _, err := s.writer.ExecContext(t.Context(), schema); err != nil {
			t.Fatal(err)
		}
		rows, err := s.readers.QueryContext(t.Context(), "SELECT * FROM things")
		if strings.HasPrefix(schema, "DROP") {
			if err == nil || !strings.Contains(err.Error(), "no such table") {
				t.Errorf("after %s: %v", schema, err)
			}
			continue
		}
		if err != nil {
			t.Fatalf("after %s: %v", schema, err)
		}
		columns, err := rows.Columns()
		if want := strings.Count(schema, ",") + 1; err != nil || len(columns) != want {
			t.Errorf("after %s: the columns %v, %v", schema, columns, err)
		}
		rows.Close()
	}
}

// A query can run while somebody still reads its rows.
func TestStatementWithinItself(t *testing.T) {
	s := mustOpen(t, t.TempDir(), nil)
	err := s.ReadTx(t.Context(), func(q *gen.Queries) error {
		const query = "SELECT value FROM json_each('[1, 2, 3]') WHERE value <= ?"
		outer, err := q.DB().QueryContext(t.Context(), query, 3)
		if err != nil {
			return err
		}
		defer outer.Close()
		sum := 0
		for outer.Next() {
			var n, inner int
			if err := outer.Scan(&n); err != nil {
				return err
			}
			if err := q.DB().QueryRowContext(t.Context(), "SELECT sum(value) FROM ("+query+")", n).Scan(&inner); err != nil {
				return err
			}
			rows, err := q.DB().QueryContext(t.Context(), query, n)
			if err != nil {
				return err
			}
			for rows.Next() {
				sum++
			}
			if err := errors.Join(rows.Err(), rows.Close()); err != nil {
				return err
			}
		}
		if sum != 6 {
			t.Errorf("%d rows, want 1 + 2 + 3", sum)
		}
		return outer.Err()
	})
	if err != nil {
		t.Error(err)
	}
}

const endless = "WITH RECURSIVE n (i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n) "

// Reading stops when its context ends: in the middle of a statement that takes long, also
// when the connection knows it, and before the next row.
func TestReadingStops(t *testing.T) {
	s := mustOpen(t, t.TempDir(), nil)
	s.readers.SetMaxOpenConns(1)
	for name, read := range map[string]func(context.Context) error{
		"Read": func(ctx context.Context) error {
			return s.Read().DB().QueryRowContext(ctx, endless+"SELECT count(*) FROM n").Scan(new(int))
		},
		"ReadTx": func(ctx context.Context) error {
			return s.ReadTx(ctx, func(q *gen.Queries) error {
				return q.DB().QueryRowContext(ctx, endless+"SELECT count(*) FROM n").Scan(new(int))
			})
		},
		"rows": func(ctx context.Context) error {
			return s.ReadTx(ctx, func(q *gen.Queries) error {
				rows, err := q.DB().QueryContext(ctx, endless+"SELECT i FROM n")
				if err != nil {
					return err
				}
				defer rows.Close()
				for rows.Next() {
				}
				return rows.Err()
			})
		},
	} {
		for i := range 3 {
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
			if err := read(ctx); !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("%s, time %d: %v", name, i, err)
			}
			cancel()
		}
	}
	if got := settings(t, s.Read()); len(got) != 0 {
		t.Errorf("settings = %v", got)
	}
}

// A statement that did not begin, because its context ended at the last moment, is not a quick
// one. Otherwise nothing could stop it the next time.
func TestStatementsThatDidNotRunStayWatched(t *testing.T) {
	s := mustOpen(t, t.TempDir(), nil)
	const query = endless + "SELECT count(*) FROM n"
	onConn(t, s, func(c *conn) {
		kept, err := c.statement(t.Context(), query)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := c.QueryContext(ctx, query, nil); !errors.Is(err, context.Canceled) {
			t.Errorf("the query ends with %v", err)
		}
		if kept.quick {
			t.Error("it counts as quick")
		}
	})
}

// A statement that has become slow is watched the next time.
func TestSlowStatementsAreWatched(t *testing.T) {
	s := mustOpen(t, t.TempDir(), nil)
	s.readers.SetMaxOpenConns(1)
	const query = endless + "SELECT count(*) FROM (SELECT i FROM n LIMIT ?)"
	quick := func(limit int) (is bool) {
		t.Helper()
		var n int
		if err := s.Read().DB().QueryRowContext(t.Context(), query, limit).Scan(&n); err != nil || n != limit {
			t.Fatalf("%d, %v, want %d", n, err, limit)
		}
		onConn(t, s, func(c *conn) { is = c.statements[query].quick })
		return is
	}
	for tries := 0; !quick(1); tries++ { // this computer may be busy
		if tries == 100 {
			t.Fatal("a small statement never counts as quick")
		}
	}
	if quick(3_000_000) {
		t.Error("a statement counts as quick, and was not")
	}
}

// A statement that was kept does not keep its transaction, or the log of the database would
// grow for ever.
func TestStatementsEndTheirTransaction(t *testing.T) {
	s := mustOpen(t, t.TempDir(), nil)
	s.readers.SetMaxOpenConns(1)
	put := func(key string) {
		t.Helper()
		if err := s.WriteTx(t.Context(), func(q *gen.Queries) error { return set(t.Context(), q, key, "1") }); err != nil {
			t.Fatal(err)
		}
	}
	put("a")
	put("b")
	r := s.Read().DB()
	if err := r.QueryRowContext(t.Context(), "SELECT key FROM settings").Scan(new(string)); err != nil { // the first of two rows
		t.Error(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	if err := r.QueryRowContext(ctx, endless+"SELECT count(*) FROM n, settings").Scan(new(int)); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a query that was stopped: %v", err)
	}
	if err := r.QueryRowContext(t.Context(), "SELECT abs(-9223372036854775808) FROM settings").Scan(new(int)); err == nil {
		t.Error("the query of a number that is too large has no error")
	}
	put("c")
	var busy int
	if err := s.writer.QueryRowContext(t.Context(), "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, new(int), new(int)); err != nil || busy != 0 {
		t.Errorf("busy %d, %v: somebody still reads an old state", busy, err)
	}
	if got := settings(t, s.Read()); len(got) != 3 {
		t.Errorf("settings = %v", got)
	}
}
