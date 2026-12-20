package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

//go:embed migrations/*.sql
var embedded embed.FS

// ErrNewerDatabase means that the database has migrations that this binary does
// not know, so a newer tapeshelf has used it.
var ErrNewerDatabase = errors.New("the database was written by a newer version of tapeshelf")

// migrationName is a UTC time to the minute and a description. Branches that
// add migrations in parallel do not have to agree on the next number.
var migrationName = regexp.MustCompile(`^\d{12}_[a-z0-9_]+\.sql$`)

type migration struct {
	name     string // file name without .sql
	sql      string
	checksum string
}

// loadMigrations returns the migrations in the order in which they are applied.
func loadMigrations(files fs.FS) ([]migration, error) {
	entries, err := fs.ReadDir(files, ".") // sorted by name
	if err != nil {
		return nil, err
	}
	var all []migration
	for _, e := range entries {
		if !migrationName.MatchString(e.Name()) {
			return nil, fmt.Errorf("migration %s: the name must look like 202612312359_add_tapes.sql", e.Name())
		}
		content, err := fs.ReadFile(files, e.Name())
		if err != nil {
			return nil, err
		}
		all = append(all, migration{
			name:     strings.TrimSuffix(e.Name(), ".sql"),
			sql:      string(content),
			checksum: fmt.Sprintf("%x", sha256.Sum256(content)),
		})
	}
	return all, nil
}

// openWriter returns the connection that writes to the database at path, with
// the given settings. It creates the database if it does not exist, puts it into
// WAL mode and applies the migrations it lacks.
func openWriter(ctx context.Context, path string, files fs.FS, settings url.Values) (*sql.DB, error) {
	migrations, err := loadMigrations(files)
	if err != nil {
		return nil, err
	}
	writer, err := openPool(path, 1, settings)
	if err != nil {
		return nil, err
	}
	// Almost always nothing is missing. Every new connection reads the whole
	// schema, so the one that stays looks, and only migrations get their own.
	current, err := isCurrent(ctx, writer, migrations)
	if current {
		return writer, nil
	}
	if err := errors.Join(err, writer.Close()); err != nil {
		return nil, err
	}
	if err := migrateFile(ctx, path, migrations); err != nil {
		return nil, err
	}
	return openPool(path, 1, settings)
}

// isCurrent returns whether the database lacks no migration. It fails for a
// database that this binary must not use.
func isCurrent(ctx context.Context, db *sql.DB, migrations []migration) (bool, error) {
	if err := requireWAL(ctx, db); err != nil {
		return false, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	missing, err := missingMigrations(ctx, tx, migrations)
	return err == nil && len(missing) == 0, err
}

// migrateFile applies the migrations that the database at path lacks.
func migrateFile(ctx context.Context, path string, migrations []migration) (err error) {
	// Foreign keys are off, because SQLite cannot turn them off inside a
	// transaction, and with them DROP TABLE deletes the rows that refer to the
	// table. Many changes to a table need it dropped and created again. migrate
	// checks the references at the end instead.
	db, err := openPool(path, 1, url.Values{"_txlock": {"immediate"}, "_foreign_keys": {"0"}})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()

	if err := requireWAL(ctx, db); err != nil {
		return err
	}
	return migrate(ctx, db, migrations)
}

// requireWAL fails if the database is not in WAL mode. SQLite reports no error
// when a file system, such as a network share, does not support the mode.
func requireWAL(ctx context.Context, db *sql.DB) error {
	var mode string
	if err := db.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); err != nil {
		return err
	}
	if mode != "wal" {
		return fmt.Errorf("SQLite cannot use WAL mode here (it uses %q); the data directory must be on a local disk", mode)
	}
	return nil
}

// migrate applies all missing migrations in one transaction. If one fails, the
// database stays as it was, and the version that used it before still can.
func migrate(ctx context.Context, db *sql.DB, migrations []migration) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	// This does nothing after a commit.
	defer tx.Rollback()

	// Another process may have applied some since isCurrent looked.
	missing, err := missingMigrations(ctx, tx, migrations)
	if err != nil || len(missing) == 0 {
		return err
	}
	for _, m := range missing {
		if _, err := tx.ExecContext(ctx, m.sql); err != nil {
			return fmt.Errorf("migration %s: %w", m.name, err)
		}
		err := gen.New(tx).RecordMigration(ctx, gen.RecordMigrationParams{
			Name:      m.name,
			Checksum:  m.checksum,
			AppliedAt: time.Now().Unix(),
		})
		if err != nil {
			return fmt.Errorf("record migration %s: %w", m.name, err)
		}
	}
	if err := checkForeignKeys(ctx, tx); err != nil {
		return err
	}
	return tx.Commit()
}

// missingMigrations returns the migrations that were not applied yet. It fails if
// one was changed since, or if the database has others.
//
// It goes by the name of each migration and not by the highest number, so a
// migration that was merged late is applied even if later ones already were.
func missingMigrations(ctx context.Context, tx *sql.Tx, migrations []migration) ([]migration, error) {
	applied, err := appliedMigrations(ctx, tx)
	if err != nil {
		return nil, err
	}
	var missing []migration
	for _, m := range migrations {
		checksum, ok := applied[m.name]
		if !ok {
			missing = append(missing, m)
		} else if checksum != m.checksum {
			return nil, fmt.Errorf("migration %s was changed after it was applied to this database; put it back and add a new one", m.name)
		}
		delete(applied, m.name)
	}
	if len(applied) > 0 {
		unknown := strings.Join(slices.Sorted(maps.Keys(applied)), ", ")
		return nil, fmt.Errorf("%w (unknown migrations: %s); use that version, or restore a backup of the catalog", ErrNewerDatabase, unknown)
	}
	return missing, nil
}

// appliedMigrations returns the checksums of the applied migrations by name.
func appliedMigrations(ctx context.Context, tx *sql.Tx) (map[string]string, error) {
	var tracked bool
	err := tx.QueryRowContext(ctx,
		"SELECT EXISTS (SELECT 1 FROM sqlite_schema WHERE name = 'schema_migrations')").Scan(&tracked)
	if err != nil || !tracked {
		return nil, err
	}
	rows, err := gen.New(tx).ListMigrations(ctx)
	if err != nil {
		return nil, err
	}
	applied := make(map[string]string, len(rows))
	for _, r := range rows {
		applied[r.Name] = r.Checksum
	}
	return applied, nil
}

// checkForeignKeys fails if a row refers to one that does not exist.
func checkForeignKeys(ctx context.Context, tx *sql.Tx) error {
	var table, parent string
	err := tx.QueryRowContext(ctx,
		`SELECT "table", "parent" FROM pragma_foreign_key_check LIMIT 1`).Scan(&table, &parent)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return fmt.Errorf("the migrations leave rows in %s that refer to missing rows in %s", table, parent)
}
