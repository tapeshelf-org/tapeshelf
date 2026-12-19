-- The migrations applied to this database. internal/store/migrate.go writes it.
CREATE TABLE schema_migrations (
    name       TEXT    NOT NULL PRIMARY KEY, -- file name without .sql
    checksum   TEXT    NOT NULL,             -- SHA-256 of the file, in hex
    applied_at INTEGER NOT NULL              -- Unix seconds
) STRICT, WITHOUT ROWID;

-- Settings changed in the UI. One that is missing here has its default value.
CREATE TABLE settings (
    key   TEXT NOT NULL PRIMARY KEY,
    value TEXT NOT NULL
) STRICT, WITHOUT ROWID;
