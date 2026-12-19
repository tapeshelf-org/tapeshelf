-- name: ListMigrations :many
SELECT name, checksum, applied_at FROM schema_migrations ORDER BY name;

-- name: RecordMigration :exec
INSERT INTO schema_migrations (name, checksum, applied_at) VALUES (?, ?, ?);
