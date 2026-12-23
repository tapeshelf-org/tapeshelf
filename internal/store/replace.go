package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"syscall"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// ErrForeign means that a database has something that no version of tapeshelf has made.
var ErrForeign = errors.New("the database is not from tapeshelf")

// OpenCopy opens a copy of a catalog that lies under the name FileName in dir, where nothing
// else is. The copy comes from a tape, so anybody can have written it: it is read once from
// the beginning to the end before anything uses it, and it may have no table, trigger or
// index that the migrations do not make. Then it gets the migrations that it lacks. The
// tables that are in no copy are emptied, or a tape could bring a token with it.
//
// The error can be ErrDamaged, ErrNewerDatabase or ErrForeign. The files in dir are of no use
// after an error.
func OpenCopy(ctx context.Context, dir string) (*Store, error) {
	if err := checkIntegrity(ctx, filepath.Join(dir, FileName)); err != nil {
		return nil, reasonOf(err)
	}
	s, err := Open(ctx, dir)
	if err != nil {
		return nil, reasonOf(err)
	}
	err = s.sameSchema(ctx, dir)
	if err == nil {
		err = inTx(ctx, s.writer, "BEGIN IMMEDIATE", func(c *sql.Conn) error {
			for _, table := range notInCopies {
				if _, err := c.ExecContext(ctx, "DELETE FROM "+table); err != nil {
					return err
				}
			}
			return nil
		})
	}
	if err != nil {
		return nil, errors.Join(reasonOf(err), s.Close())
	}
	return s, nil
}

// OutOfRoom says whether an error, also one of a query, means that the disk is full.
func OutOfRoom(err error) bool {
	return errors.Is(reasonOf(err), ErrNoRoom) || errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT)
}

// Failed says whether an error, also one of a query, came from the database or from the disk, and not from what
// somebody wanted to store. Everything that has to do with it fails then, whatever it is.
func Failed(err error) bool {
	if failed, ok := errors.AsType[*sqlite.Error](err); ok {
		return failed.Code()&0xff != sqlite3.SQLITE_CONSTRAINT
	}
	_, system := errors.AsType[syscall.Errno](err)
	return system || errors.Is(err, sql.ErrConnDone) || errors.Is(err, sql.ErrTxDone) || errors.Is(err, driver.ErrBadConn)
}

// checkIntegrity reads a whole database that nobody has open.
func checkIntegrity(ctx context.Context, path string) (err error) {
	dsn := url.URL{Scheme: "file", Path: path, RawQuery: url.Values{"mode": {"ro"}, "immutable": {"1"}}.Encode()}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	var found string
	if err := db.QueryRowContext(ctx, "PRAGMA integrity_check(1)").Scan(&found); err != nil {
		return err
	}
	if found != "ok" {
		return fmt.Errorf("%w: %s", ErrDamaged, found)
	}
	return nil
}

// newSchema is that of a new database. It is the same as long as the process runs.
var newSchema atomic.Pointer[[]schemaEntry]

func schemaOfNew(ctx context.Context, dir string) (all []schemaEntry, err error) {
	if known := newSchema.Load(); known != nil {
		return *known, nil
	}
	fresh, err := os.MkdirTemp(dir, "schema-")
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(fresh)) }()
	s, err := Open(ctx, fresh)
	if err != nil {
		return nil, err
	}
	all, err = schema(ctx, s.readers)
	if err = errors.Join(err, s.Close()); err == nil {
		newSchema.Store(&all)
	}
	return all, err
}

// sameSchema compares the schema with that of a new database, which is made in dir. The
// columns of a table can be in another order, as its migrations can have run in another one.
// So of the tables it compares the names, and everything else as a whole.
func (s *Store) sameSchema(ctx context.Context, dir string) error {
	want, wantErr := schemaOfNew(ctx, dir)
	got, gotErr := schema(ctx, s.readers)
	if err := errors.Join(wantErr, gotErr); err != nil {
		return err
	}
	for _, one := range got {
		if !slices.Contains(want, one) {
			return fmt.Errorf("%w: it has the %s %q", ErrForeign, one.kind, one.name)
		}
	}
	if len(got) != len(want) {
		return fmt.Errorf("%w: it has %d tables, indexes and triggers instead of %d", ErrForeign, len(got), len(want))
	}
	return nil
}

type schemaEntry struct{ kind, name, table, sql string }

func schema(ctx context.Context, db *sql.DB) (all []schemaEntry, err error) {
	// The statistics of SQLite are there or not.
	rows, err := db.QueryContext(ctx, `SELECT type, name, tbl_name, CASE type WHEN 'table' THEN '' ELSE ifnull(sql, '') END
		FROM sqlite_schema WHERE NOT (type = 'table' AND name LIKE 'sqlite\_%' ESCAPE '\')`)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var e schemaEntry
		if err := rows.Scan(&e.kind, &e.name, &e.table, &e.sql); err != nil {
			return nil, err
		}
		all = append(all, e)
	}
	return all, rows.Err()
}

// Replace puts the content of another database in the place of everything in this one. It is
// one transaction of SQLite: whatever happens, also a power cut, the database has afterwards
// either all of the old content or all of the new one. The store stays open, and so does
// every connection.
//
// path is a database that a Store has opened and closed, so it has all migrations and no log
// beside it. It is only read. Stop whatever keeps something of the old content in memory
// before, and start it again after that.
//
// The log grows by the size of the new database, and shrinks again with the next writes.
func (s *Store) Replace(ctx context.Context, path string) error {
	c, err := s.writer.Conn(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	path, err = filepath.Abs(path)
	if err != nil {
		return err
	}
	from := url.URL{Scheme: "file", Path: path, RawQuery: url.Values{"mode": {"ro"}, "immutable": {"1"}}.Encode()}
	err = c.Raw(func(driver any) error {
		opened, ok := driver.(*conn)
		if !ok {
			return fmt.Errorf("the connection is a %T", driver)
		}
		to, ok := opened.driverConn.(interface {
			NewRestore(string) (*sqlite.Backup, error)
		})
		if !ok {
			return errors.New("the driver of SQLite cannot restore a database")
		}
		copying, err := to.NewRestore(from.String())
		if err != nil {
			return err
		}
		// All pages at once. SQLite commits with the last one, and rolls back without it.
		more, err := copying.Step(-1)
		if err == nil && more {
			err = errors.New("the database was not copied to its end")
		}
		return errors.Join(err, copying.Finish())
	})
	if err != nil {
		return fmt.Errorf("replace the catalog: %w", reasonOf(err))
	}
	return nil
}
