-- name: GetCatalogBackup :one
SELECT * FROM catalog_backup;

-- name: SetCatalogBackup :exec
UPDATE catalog_backup SET dir = ?, last_at = ?, failed_at = ?, problem = ?;
