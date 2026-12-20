// Package store keeps tapeshelf's data in SQLite. It is the only package that
// contains SQL. "Database" in AGENTS.md explains how to add to it.
package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"runtime"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// Without cgo, sqlc builds faster and needs no C compiler.
//
//go:generate env CGO_ENABLED=0 go -C ../../tools/sqlc tool sqlc generate -f ../../internal/store/sqlc.yaml

// FileName is the name of the catalog database in the data directory.
const FileName = "catalog.db"

// Store is the open catalog database. It is safe for concurrent use.
//
// No other code may open the database file while a Store has it open, not even
// to copy it: closing any descriptor of the file drops the locks that SQLite
// holds for the whole process. Use VACUUM INTO for a copy.
type Store struct {
	path string
	// writer has one connection, so writers queue in Go and never see
	// SQLITE_BUSY from each other.
	writer *sql.DB
	// readers are read-only. WAL mode lets them run while the writer works.
	readers *sql.DB
}

// Readers is how many queries and transactions can read at the same time. These are a few
// more than a small NAS has cores, because a long export may keep one.
var Readers = max(4, runtime.NumCPU())

// Open opens the catalog database in the data directory dir, creates it if
// needed and applies the migrations it lacks. If it fails, an existing database
// keeps its schema and data. It returns ErrNewerDatabase for a database that a
// newer tapeshelf has migrated.
func Open(ctx context.Context, dir string) (*Store, error) {
	migrations, err := fs.Sub(embedded, "migrations")
	if err != nil {
		return nil, err
	}
	s, err := open(ctx, dir, migrations)
	if err != nil {
		return nil, err
	}
	// A migration can leave work for the end of a transaction, such as the table photos.
	if err := s.WriteTx(ctx, func(*gen.Queries) error { return nil }); err != nil {
		return nil, errors.Join(fmt.Errorf("%s: %w", s.path, err), s.Close())
	}
	return s, nil
}

func open(ctx context.Context, dir string, migrations fs.FS) (*Store, error) {
	// SQLite says only "unable to open database file".
	if _, err := os.Stat(dir); err != nil {
		return nil, fmt.Errorf("data directory: %w", err)
	}
	path, err := filepath.Abs(filepath.Join(dir, FileName))
	if err != nil {
		return nil, err
	}
	s := &Store{path: path}
	if s.writer, err = openWriter(ctx, path, migrations, url.Values{
		// 64 MB instead of 2 MB. Hashes go to random places of their index, and
		// without this, writing becomes slower as soon as the index is larger than
		// the cache. SQLite takes the memory only when it needs it.
		"_pragma": {"cache_size(-65536)"},
	}); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if s.readers, err = openPool(path, Readers, url.Values{"_query_only": {"1"}}); err != nil {
		return nil, errors.Join(err, s.writer.Close())
	}
	return s, nil
}

// openPool returns a pool of at most size connections. The settings are part of
// the data source name, so the driver applies them to every connection that the
// pool opens, at any time. Values in extra override them, but pragmas are added.
func openPool(path string, size int, extra url.Values) (*sql.DB, error) {
	settings := url.Values{
		"_journal_mode": {"WAL"},
		// Sync the log at every commit. NORMAL could lose the last commits in a
		// power cut, and the catalog must not forget what is already on a tape.
		// It costs one sync per transaction, so write many rows in one.
		"_synchronous":  {"FULL"},
		"_foreign_keys": {"1"},
		// Connections of this process do not block each other. This is for other
		// processes, such as the sqlite3 shell.
		"_busy_timeout": {"5000"},
		// SQLite moves the log into the database once it has this many pages (40 MB
		// instead of 4). A page that several transactions changed is then written
		// once. A large transaction or a long read lets the log grow further, and
		// the limit shrinks the file again afterwards.
		"_pragma": {"wal_autocheckpoint(10000)", "journal_size_limit(67108864)"},
		// Without this, SQLite reads a misspelt "column" as a string.
		"_dqs": {"0"},
		// Without this, a file that cannot be opened is reported as "out of memory".
		"_error_rc": {"1"},
	}
	for key, values := range extra {
		if key == "_pragma" {
			values = append(settings[key], values...)
		}
		settings[key] = values
	}
	dsn := url.URL{Scheme: "file", Path: path, RawQuery: settings.Encode()}
	db, err := openDB(dsn.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(size)
	db.SetMaxIdleConns(size)
	return db, nil
}

// Close closes the database. Stop everything that uses the store first. SQLite
// then moves the log into the database file, so catalog.db is complete on its
// own.
func (s *Store) Close() error {
	return errors.Join(s.readers.Close(), s.writer.Close())
}

// Read returns the queries for reading outside a transaction. Queries that
// write fail on it. It sees only committed data, so inside WriteTx use the
// queries given to the function instead.
func (s *Store) Read() *gen.Queries {
	return gen.New(runner{s.readers, true})
}

// ReadTx runs fn with queries that all see the same state of the database. Keep
// it short: the log cannot be reused while a read transaction is open. fn must read only with
// the queries that it gets: Read and ReadTx would take a second connection, and transactions
// that have all connections and want another one wait for each other for ever.
func (s *Store) ReadTx(ctx context.Context, fn func(*gen.Queries) error) error {
	return inTx(ctx, s.readers, "BEGIN", func(c *sql.Conn) error { return fn(gen.New(runner{c, true})) })
}

// WriteTx runs fn in the write transaction and commits if fn returns nil.
// Otherwise it rolls back and returns the error of fn. All writes go through it.
//
// Only one write transaction runs at a time and the others wait. So fn must not
// call WriteTx, which would wait for itself, and must not do slow work such as
// reading files.
func (s *Store) WriteTx(ctx context.Context, fn func(*gen.Queries) error) error {
	return inTx(ctx, s.writer, "BEGIN IMMEDIATE", func(c *sql.Conn) error {
		r := runner{c, false}
		q := gen.New(r)
		if err := fn(q); err != nil {
			return err
		}
		if err := addPhotos(ctx, q); err != nil {
			return err
		}
		return addTotals(ctx, r)
	})
}

// inTx runs fn in a transaction on one connection. It does not use sql.Tx, because that
// starts a goroutine for every transaction and for every query in it.
func inTx(ctx context.Context, db *sql.DB, begin string, fn func(*sql.Conn) error) (err error) {
	c, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer c.Close()
	// These are short, and must not be half done.
	whole := context.WithoutCancel(ctx)
	if _, err := c.ExecContext(whole, begin); err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	committed := false
	defer func() { // also after a panic
		if committed {
			return
		}
		if _, err := c.ExecContext(whole, "ROLLBACK"); err != nil {
			// SQLite has done it already, or the connection is of no use any more.
			c.Raw(func(any) error { return driver.ErrBadConn })
		}
	}()
	if err := fn(c); err != nil {
		return err
	}
	if err = ctx.Err(); err == nil {
		_, err = c.ExecContext(whole, "COMMIT")
	}
	if err != nil {
		return fmt.Errorf("commit transaction: %w", err)
	}
	committed = true
	return nil
}
