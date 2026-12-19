package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen/previews"
)

// PreviewsFileName is the name of the database with the previews in the data directory.
const PreviewsFileName = "previews.db"

//go:embed previews/migrations/*.sql
var previewMigrations embed.FS

// Previews is the open database with the previews. It is safe for concurrent use. It has
// nothing that cannot be made or loaded again, so it is in no copy of the catalog.
type Previews struct {
	writer, readers *sql.DB
}

// OpenPreviews opens the database with the previews in the data directory dir. It creates
// one if there is none, and a new one in place of one that is damaged: then replaced says
// why. Like Open, it returns ErrNewerDatabase for one that a newer tapeshelf has changed.
func OpenPreviews(ctx context.Context, dir string) (p *Previews, replaced, err error) {
	path, err := filepath.Abs(filepath.Join(dir, PreviewsFileName))
	if err != nil {
		return nil, nil, err
	}
	p, err = openPreviews(ctx, path)
	if !errors.Is(err, ErrDamaged) {
		return p, nil, err
	}
	replaced = err
	for _, name := range []string{path, path + "-wal", path + "-shm"} {
		if err := os.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, replaced, err
		}
	}
	p, err = openPreviews(ctx, path)
	return p, replaced, err
}

func openPreviews(ctx context.Context, path string) (_ *Previews, err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("%s: %w", path, reasonOf(err))
		}
	}()
	migrations, err := fs.Sub(previewMigrations, "previews/migrations")
	if err != nil {
		return nil, err
	}
	if err := shrinkable(ctx, path); err != nil {
		return nil, err
	}
	if err := migrateFile(ctx, path, migrations); err != nil {
		return nil, err
	}
	p := &Previews{}
	// A power cut may take the last previews, because they are made again.
	if p.writer, err = openPool(path, 1, url.Values{"_txlock": {"immediate"}, "_synchronous": {"NORMAL"}}); err != nil {
		return nil, err
	}
	if p.readers, err = openPool(path, 4, url.Values{"_query_only": {"1"}}); err != nil {
		return nil, errors.Join(err, p.writer.Close())
	}
	return p, nil
}

// shrinkable makes a new database one that can become smaller when pictures are deleted.
// That is possible only before anything else is written to it, also before WAL mode.
func shrinkable(ctx context.Context, path string) (err error) {
	if info, err := os.Stat(path); err == nil && info.Size() > 0 {
		return nil
	}
	dsn := url.URL{Scheme: "file", Path: path}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	db.SetMaxOpenConns(1)
	// The last one writes the file, with a page that says it.
	for _, statement := range []string{"PRAGMA auto_vacuum = INCREMENTAL", "PRAGMA user_version = 1"} {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			return err
		}
	}
	return nil
}

// Close closes the database. Stop everything that uses it first.
func (p *Previews) Close() error { return errors.Join(p.readers.Close(), p.writer.Close()) }

// Read returns the queries for reading.
func (p *Previews) Read() *previews.Queries { return previews.New(p.readers) }

// WriteTx runs fn in the write transaction and commits if fn returns nil. The rules of
// Store.WriteTx hold here too.
func (p *Previews) WriteTx(ctx context.Context, fn func(*previews.Queries) error) error {
	return inTx(ctx, p.writer, func(tx *sql.Tx) error { return fn(previews.New(prepare(tx, true))) })
}

// Shrink gives room of deleted pictures back to the disk, some megabytes at a time, so
// that others can write in between. Without it, new pictures use that room.
func (p *Previews) Shrink(ctx context.Context) error {
	for {
		var free int64
		if err := p.writer.QueryRowContext(ctx, "PRAGMA freelist_count").Scan(&free); err != nil || free == 0 {
			return err
		}
		// It frees one page for each row that is read, so all of them must be.
		rows, err := p.writer.QueryContext(ctx, "PRAGMA incremental_vacuum(2000)")
		if err != nil {
			return err
		}
		for rows.Next() {
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		var left int64
		if err := p.writer.QueryRowContext(ctx, "PRAGMA freelist_count").Scan(&left); err != nil || left >= free {
			return err
		}
	}
}
