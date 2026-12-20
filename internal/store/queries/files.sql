-- What the lists of files ask for; see internal/catalog/list.go.

-- The files directly in a directory. The columns are enough to leave out most of those
-- that a list does not show.
-- name: ListFilesIn :many
SELECT sqlc.embed(f), d.collection_id,
    CAST(coalesce((SELECT c.archived FROM contents c WHERE c.id = f.content_id), 0) AS INTEGER) AS archived
FROM files f JOIN dirs d ON d.id = f.dir_id
WHERE f.dir_id = @dir AND f.name > @after ORDER BY f.name LIMIT @count;

-- name: NextDirWithGone :one
SELECT id FROM dirs WHERE parent_id = @parent AND name > @after AND gone_files > 0 ORDER BY name LIMIT 1;

-- name: FirstDirWithMoved :one
SELECT id FROM dirs WHERE parent_id = @parent AND moved_files > 0 ORDER BY name LIMIT 1;

-- name: FirstMovedFile :one
SELECT * FROM files WHERE dir_id = @dir AND nas = 2 ORDER BY name LIMIT 1;

-- name: ListTapesIn :many
SELECT * FROM dir_tapes WHERE dir_id IN (sqlc.slice(dirs)) AND tape_id NOT IN (SELECT id FROM tapes WHERE moved_by IS NOT NULL);

-- The same for what was written under another path.
-- name: ListMovedTapesIn :many
SELECT * FROM dir_moved_tapes WHERE dir_id IN (sqlc.slice(dirs)) AND tape_id NOT IN (SELECT id FROM tapes WHERE moved_by IS NOT NULL);

-- name: ListItemsAtDirs :many
SELECT id, dir_id FROM items WHERE dir_id IN (sqlc.slice(dirs)) AND name = '';

-- The directories of a list that have others inside.
-- name: ListDirsWithDirs :many
SELECT d.id FROM dirs d WHERE d.id IN (sqlc.slice(dirs)) AND EXISTS (SELECT 1 FROM dirs c WHERE c.parent_id = d.id);

-- The files that are items themselves, of some items.
-- name: ListFilesThatAreItems :many
SELECT sqlc.embed(f), i.collection_id, i.id AS as_item
FROM items i JOIN files f ON f.dir_id = i.dir_id AND f.name = i.name WHERE i.id IN (sqlc.slice(ids));
