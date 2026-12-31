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

	"golang.org/x/sys/unix"

	"github.com/tapeshelf-org/tapeshelf/internal/store/gen/previews"
)

// PreviewsFileName is the name of the database with the previews in the data directory.
const PreviewsFileName = "previews.db"

//go:embed previews/migrations/*.sql
var previewMigrations embed.FS

// Previews is the open database with the previews. It is safe for concurrent use. It has
// nothing that cannot be made or loaded again, so it is in no copy of the catalog.
type Previews struct {
	writer, readers *sql.DB
	dir             string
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
	p := &Previews{dir: filepath.Dir(path)}
	// A power cut may take the last previews, because they are made again.
	if p.writer, err = openWriter(ctx, path, migrations, url.Values{"_synchronous": {"NORMAL"}}); err != nil {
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

// Spare is how much stays free on the disk with the catalog, besides room for a copy of the
// catalog, which a backup needs: Store.Size. docs/install.md has the number.
const Spare = 2_000_000_000

// Room returns how many bytes are free where the database is. The catalog needs some too.
func (p *Previews) Room() (int64, error) {
	var disk unix.Statfs_t
	if err := unix.Statfs(p.dir, &disk); err != nil {
		return 0, &fs.PathError{Op: "statfs", Path: p.dir, Err: err}
	}
	return int64(disk.Bavail) * int64(disk.Bsize), nil
}

// Read returns the queries for reading.
func (p *Previews) Read() *previews.Queries { return previews.New(runner{p.readers, true}) }

// WriteTx runs fn in the write transaction and commits if fn returns nil. The rules of
// Store.WriteTx hold here too.
func (p *Previews) WriteTx(ctx context.Context, fn func(*previews.Queries) error) error {
	return inTx(ctx, p.writer, "BEGIN IMMEDIATE", func(c *sql.Conn) error { return fn(previews.New(runner{c, false})) })
}

// Clean deletes pictures that were dropped, and gives their room back to the disk. Each call
// does a part, so that others can write in between, and done says that nothing is left.
// Without it, the file keeps its size.
func (p *Previews) Clean(ctx context.Context) (done bool, err error) {
	var dropped int64
	err = p.WriteTx(ctx, func(q *previews.Queries) (err error) {
		if _, err = q.DeleteDroppedImages(ctx, cleanPictures); err == nil {
			dropped, err = q.ForgetDroppedImages(ctx, cleanPictures)
		}
		return err
	})
	if err != nil || dropped > 0 {
		return false, err
	}
	free, err := p.freePages(ctx)
	if err != nil || free == 0 {
		return err == nil, err
	}
	// It frees one page for each row that is read, so all of them must be.
	rows, err := p.writer.QueryContext(ctx, fmt.Sprintf("PRAGMA incremental_vacuum(%d)", cleanPages))
	if err != nil {
		return false, err
	}
	for rows.Next() {
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return false, err
	}
	left, err := p.freePages(ctx)
	return left == 0 || left >= free, err
}

// One call of Clean deletes at most so many pictures, or moves so many pages, which are 8 MB.
const (
	cleanPictures = 200
	cleanPages    = 2000
)

func (p *Previews) freePages(ctx context.Context) (n int64, err error) {
	err = p.writer.QueryRowContext(ctx, "PRAGMA freelist_count").Scan(&n)
	return n, err
}
