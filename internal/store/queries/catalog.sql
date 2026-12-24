-- It has no files yet, so their items are current.
-- name: AddCollection :one
INSERT INTO collections (slug, name, kind, state, label_name, copies, color, settings, created_at, items_behind)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0) RETURNING id;

-- The totals are those of the root. CROSS JOIN keeps SQLite from sorting.
-- name: ListCollections :many
SELECT sqlc.embed(collections), sqlc.embed(d)
FROM collections CROSS JOIN dirs d ON d.collection_id = collections.id AND d.parent_id IS NULL
ORDER BY collections.id;

-- name: SetCollection :exec
UPDATE collections SET name = ?, kind = ?, state = ?, label_name = ?, copies = ?, color = ?, settings = ?, version = ? WHERE id = ?;

-- name: SetCollectionStartOn :exec
UPDATE collections SET start_on = ? WHERE id = ?;

-- Its folders go with it. Everything else must be gone before.
-- name: DeleteCollection :exec
DELETE FROM collections WHERE id = ?;

-- name: GetCollectionTotals :one
SELECT sqlc.embed(d), c.on_tape_bytes
FROM collections c JOIN dirs d ON d.collection_id = c.id AND d.parent_id IS NULL
WHERE c.id = ?;

-- A few rows for each collection, whatever the number of files. CROSS JOIN keeps
-- SQLite from starting with the directories.
-- name: GetCatalogTotals :one
SELECT count(*) AS collections, CAST(coalesce(sum(collections.items), 0) AS INTEGER) AS items,
    CAST(coalesce(sum(d.files), 0) AS INTEGER) AS files, CAST(coalesce(sum(d.gone_files), 0) AS INTEGER) AS gone_files
FROM collections CROSS JOIN dirs d ON d.collection_id = collections.id AND d.parent_id IS NULL;

-- name: AddFolder :one
INSERT INTO folders (collection_id, path, include_subfolders) VALUES (?, ?, ?) RETURNING id;

-- name: ListFolders :many
SELECT f.*, s.started_at AS scanned_at
FROM folders f LEFT JOIN scans s ON s.id = f.scan_id
WHERE f.collection_id = ? ORDER BY f.id;

-- name: ListAllFolders :many
SELECT folders.*, s.started_at AS scanned_at
FROM folders LEFT JOIN scans s ON s.id = folders.scan_id
ORDER BY folders.id;

-- name: DeleteFolder :exec
DELETE FROM folders WHERE id = ?;

-- name: ListExclusions :many
SELECT path FROM exclusions ORDER BY path;

-- name: AddExclusion :exec
INSERT INTO exclusions (path) VALUES (?);

-- name: DeleteExclusions :exec
DELETE FROM exclusions;

-- name: ListLeftOutPatterns :many
SELECT pattern FROM left_out_patterns ORDER BY position;

-- name: AddLeftOutPattern :exec
INSERT INTO left_out_patterns (position, pattern) VALUES (?, ?);

-- name: DeleteLeftOutPatterns :exec
DELETE FROM left_out_patterns;

-- name: SetFolderScan :exec
UPDATE folders SET scan_id = ? WHERE id = ?;

-- name: SetAllFoldersUnseen :exec
UPDATE folders SET unseen = 1;

-- name: SetFolderSeen :exec
UPDATE folders SET unseen = 0 WHERE id = ?;

-- name: AddScan :one
INSERT INTO scans (started_at) VALUES (?) RETURNING id;

-- name: FinishScan :exec
UPDATE scans SET finished_at = ? WHERE id = ?;

-- name: AddRootDir :exec
INSERT INTO dirs (collection_id, name) VALUES (?, '');

-- name: GetRootDir :one
SELECT * FROM dirs WHERE collection_id = ? AND parent_id IS NULL;

-- name: GetDir :one
SELECT * FROM dirs WHERE id = ?;

-- name: FindDir :one
SELECT * FROM dirs WHERE parent_id = ? AND name = ?;

-- name: AddDir :one
INSERT INTO dirs (parent_id, collection_id, name) VALUES (?, ?, ?) RETURNING id;

-- name: ListDirs :many
SELECT * FROM dirs WHERE parent_id = @parent AND name > @after ORDER BY name LIMIT @count;

-- A directory and all below it, with their paths. Each comes after the one above.
-- name: ListDirTree :many
WITH RECURSIVE tree (id, path) AS (
    SELECT CAST(@dir AS INTEGER), CAST(@path AS TEXT)
    UNION ALL
    SELECT d.id, tree.path || iif(tree.path = '', '', '/') || d.name FROM tree JOIN dirs d ON d.parent_id = tree.id
)
SELECT CAST(tree.id AS INTEGER) AS id, CAST(tree.path AS TEXT) AS path, d.files FROM tree CROSS JOIN dirs d ON d.id = tree.id;

-- name: DeleteDirs :exec
DELETE FROM dirs WHERE id IN (sqlc.slice(ids));

-- The next directory with something that a walk looks for; see catalog.walk.
-- name: NextDir :one
SELECT d.id FROM dirs d
WHERE d.parent_id = @parent AND d.name > @after
    AND (CAST(@present AS INTEGER) = 0 OR d.files > 0)
    AND (CAST(@waiting AS INTEGER) = 0 OR d.waiting_files > 0)
    AND (CAST(@later AS INTEGER) = 0 OR d.later_files > 0)
    AND (CAST(@tape AS INTEGER) = 0 OR EXISTS (SELECT 1 FROM dir_tapes t WHERE t.dir_id = d.id AND t.tape_id = @tape))
ORDER BY d.name LIMIT 1;

-- The names from each directory up to the root, for its path.
-- name: ListDirNames :many
WITH RECURSIVE up (start, depth, parent_id, name) AS (
    SELECT d.id, 0, d.parent_id, d.name FROM dirs d WHERE d.id IN (sqlc.slice(ids))
    UNION ALL
    SELECT up.start, up.depth + 1, p.parent_id, p.name FROM up JOIN dirs p ON p.id = up.parent_id
)
SELECT CAST(start AS INTEGER) AS dir_id, CAST(depth AS INTEGER) AS depth, CAST(name AS TEXT) AS name
FROM up WHERE parent_id IS NOT NULL;

-- name: AddItem :one
INSERT INTO items (collection_id, dir_id, name, folder_id, later, made_by)
SELECT d.collection_id, d.id, CAST(@name AS TEXT), iif(CAST(@name AS TEXT) = '', coalesce(d.parent_id, d.id), d.id), CAST(@later AS INTEGER), sqlc.narg(made_by)
FROM dirs d WHERE d.id = @dir RETURNING id;

-- The items that are a directory or one above it. The files directly in the directory belong
-- to the one with the smallest depth.
-- name: ListItemsAround :many
WITH RECURSIVE up (id, parent_id, depth) AS (
    SELECT d.id, d.parent_id, 0 FROM dirs d WHERE d.id = @dir
    UNION ALL
    SELECT p.id, p.parent_id, up.depth + 1 FROM up CROSS JOIN dirs p ON p.id = up.parent_id)
SELECT i.later, i.written, CAST(up.depth AS INTEGER) AS depth
FROM up CROSS JOIN items i ON i.dir_id = up.id AND i.name = ''
WHERE i.state <> 3;

-- What no tape has of the items that are a directory or below it, by their choice.
-- name: SumItemsBelow :one
WITH RECURSIVE tree (id) AS (
    SELECT d.id FROM dirs d WHERE d.id = @dir
    UNION ALL
    SELECT d.id FROM tree CROSS JOIN dirs d ON d.parent_id = tree.id WHERE d.waiting_items + d.later_items > 0)
SELECT CAST(coalesce(sum(i.waiting_bytes), 0) AS INTEGER) AS waiting_bytes, CAST(coalesce(sum(i.later_bytes), 0) AS INTEGER) AS later_bytes
FROM tree CROSS JOIN items i ON i.dir_id = tree.id;

-- Whether one of the items below a directory is kept for later that would become a part of
-- it if the directory was an item: those of which no tape has anything, without those that
-- have a marker. -1 if there is none.
-- name: FindItemInside :one
WITH RECURSIVE tree (id) AS (
    SELECT d.id FROM dirs d WHERE d.id = @dir
    UNION ALL
    SELECT d.id FROM tree CROSS JOIN dirs d ON d.parent_id = tree.id WHERE d.items > 0)
SELECT CAST(coalesce(max(i.later), -1) AS INTEGER) AS later FROM tree CROSS JOIN items i ON i.dir_id = tree.id
WHERE i.state <> 3 AND i.written = 0
    AND NOT (i.name = '' AND EXISTS (SELECT 1 FROM files f WHERE f.dir_id = i.dir_id AND f.name = '.tapeshelf-item' AND f.nas = 0));

-- name: SetItemMadeBy :exec
UPDATE items SET made_by = ? WHERE id = ?;

-- Those of some items that are kept for later.
-- name: ListLaterItems :many
SELECT id FROM items WHERE id IN (sqlc.slice(ids)) AND later = 1;

-- The items that a folder shows, in some states, the newest change first. The first line of
-- the condition on changed follows from the second, as in ListTapeFiles.
-- name: ListItemsInFolder :many
SELECT * FROM items
WHERE folder_id = @folder AND changed <= @changed AND (changed, id) < (@changed, @id)
    AND (state = 0 AND CAST(@waiting AS INTEGER) = 1 OR state = 1 AND CAST(@later AS INTEGER) = 1 OR state = 2 AND CAST(@on_tape AS INTEGER) = 1)
ORDER BY changed DESC, id DESC LIMIT @count;

-- The folders in a folder that have items inside, and not only are one, by name.
-- name: ListDirsAboveItems :many
SELECT * FROM dirs d WHERE d.parent_id = @parent AND d.name > @after
    AND d.items > (SELECT count(*) FROM items i WHERE i.dir_id = d.id AND i.name = '' AND i.state <> 3)
    AND (CAST(@waiting AS INTEGER) = 1 AND d.waiting_items > 0 OR CAST(@later AS INTEGER) = 1 AND d.later_items > 0
        OR CAST(@on_tape AS INTEGER) = 1 AND d.items > d.waiting_items + d.later_items)
ORDER BY d.name LIMIT @count;

-- The directories from some directories up to the root, each with the one above it.
-- name: ListDirParents :many
WITH RECURSIVE up (id, parent_id) AS (
    SELECT d.id, d.parent_id FROM dirs d WHERE d.id IN (sqlc.slice(ids))
    UNION
    SELECT p.id, p.parent_id FROM up CROSS JOIN dirs p ON p.id = up.parent_id)
SELECT CAST(id AS INTEGER) AS id, CAST(coalesce(parent_id, 0) AS INTEGER) AS parent_id FROM up;

-- name: ListItemsByID :many
SELECT * FROM items WHERE id IN (sqlc.slice(ids));

-- name: GetItem :one
SELECT * FROM items WHERE id = ?;

-- name: FindItem :one
SELECT * FROM items WHERE dir_id = ? AND name = ?;

-- name: DeleteItemsIn :exec
DELETE FROM items WHERE dir_id IN (sqlc.slice(dirs));

-- The totals of an item do not have the changes of this transaction yet.
-- name: DeleteItemsWithoutFiles :exec
DELETE FROM items WHERE items.id IN (sqlc.slice(ids))
    AND items.files + items.gone_files
        + coalesce((SELECT sum(h.files + h.gone_files) FROM total_changes h WHERE h.item_id = items.id), 0) = 0
    AND NOT EXISTS (SELECT 1 FROM packs p WHERE p.item_id = items.id);

-- Something has changed on which the items of a collection depend.
-- name: SetItemsBehind :exec
UPDATE collections SET items_behind = items_behind + 1 WHERE id = ?;

-- It changes nothing if something has changed again.
-- name: SetItemsCurrent :execrows
UPDATE collections SET items_behind = 0 WHERE id = ? AND items_behind = ?;

-- The folders with files on the NAS, and whether they have a marker.
-- name: ListItemDirs :many
SELECT d.id, d.name,
    CAST(EXISTS (SELECT 1 FROM files f WHERE f.dir_id = d.id AND f.name = '.tapeshelf-item' AND f.nas = 0) AS INTEGER) AS marked
FROM dirs d WHERE d.parent_id = ? AND d.files > 0 ORDER BY d.name;

-- name: FindItemDir :one
SELECT d.id,
    CAST(EXISTS (SELECT 1 FROM files f WHERE f.dir_id = d.id AND f.name = '.tapeshelf-item' AND f.nas = 0) AS INTEGER) AS marked
FROM dirs d WHERE d.parent_id = ? AND d.name = ?;

-- The files of a folder that should be in another item: in that of the directory
-- item_dir, or with single each in its own, and then item_dir is the folder. Those of an
-- item that a tape has stay where they are.
-- name: ListMisplacedFiles :many
SELECT f.id, f.name, f.item_id FROM files f
WHERE f.dir_id = @dir AND f.name > @after AND f.nas = 0
    AND coalesce((SELECT i.written = 0 AND (i.dir_id <> @item_dir OR i.name <> iif(CAST(@single AS INTEGER), f.name, ''))
        FROM items i WHERE i.id = f.item_id), 1)
ORDER BY f.name LIMIT @count;

-- name: SetFileItem :exec
UPDATE files SET item_id = @item WHERE files.id = @id AND nas = 0
    AND NOT EXISTS (SELECT 1 FROM items i WHERE i.id = files.item_id AND i.written > 0);

-- What a preview needs of the files of a folder. The item is the one that a tape has, if
-- there is one. later is the choice of the item in which the file is now, or -1.
-- name: ListFilesToPreview :many
SELECT f.name, f.size,
    CAST(NOT coalesce((SELECT c.archived FROM contents c WHERE c.id = f.content_id), 0) AS INTEGER) AS unsaved,
    CAST(coalesce((SELECT own.later FROM items own WHERE own.id = f.item_id), -1) AS INTEGER) AS later,
    i.dir_id AS item_dir, i.name AS item_name
FROM files f LEFT JOIN items i ON i.id = f.item_id AND i.written > 0
WHERE f.dir_id = @dir AND f.name > @after AND f.nas = 0 ORDER BY f.name LIMIT @count;

-- name: ListWaitingItems :many
SELECT * FROM items WHERE collection_id = @collection AND state = 0 AND id > @after ORDER BY id LIMIT @count;

-- What the planner of volumes needs of the items that wait, without their paths.
-- name: ListItemsToPlan :many
SELECT id, dir_id, waiting_files, waiting_bytes, CAST(name <> '' AS INTEGER) AS single, CAST(written > 0 AS INTEGER) AS on_tape
FROM items WHERE collection_id = @collection AND state = 0 AND id > @after ORDER BY id LIMIT @count;

-- name: ListTapesOfDirs :many
SELECT dir_id, tape_id FROM dir_tapes WHERE dir_id IN (sqlc.slice(dirs)) AND tape_id NOT IN (SELECT id FROM tapes WHERE moved_by IS NOT NULL);

-- The parts of files that are items by themselves, as the files are now: those that count,
-- and those that nobody has read back yet.
-- name: ListPartsOfItems :many
SELECT i.id, t.tape_id, t.part_offset, t.size, t.readable, t.hash_state
FROM items i CROSS JOIN files f ON f.dir_id = i.dir_id AND f.name = i.name CROSS JOIN tape_files t ON t.content_id = f.content_id
WHERE i.id IN (sqlc.slice(ids)) AND (t.readable = 1 OR t.verified_at IS NULL AND t.tape_id NOT IN (SELECT id FROM tapes WHERE moved_by IS NOT NULL));

-- name: FindContent :one
SELECT * FROM contents WHERE sha256 = ? AND collection_id = ?;

-- chosen: a file on the NAS has it whose item is not kept for later.
-- name: ListContents :many
SELECT sqlc.embed(c), CAST(EXISTS (SELECT 1 FROM files f WHERE f.content_id = c.id AND f.nas = 0) AS INTEGER) AS on_nas,
    CAST(EXISTS (SELECT 1 FROM files f WHERE f.content_id = c.id AND f.nas = 0
        AND NOT coalesce((SELECT i.later FROM items i WHERE i.id = f.item_id), 0)) AS INTEGER) AS chosen
FROM contents c WHERE c.id IN (sqlc.slice(ids));

-- name: AddContent :one
INSERT INTO contents (collection_id, sha256, size) VALUES (?, ?, ?) RETURNING id;

-- A content that no tape has and no file refers to any more is only a hash.
-- name: DeleteUnusedContents :exec
DELETE FROM contents WHERE contents.id IN (sqlc.slice(ids))
    AND NOT EXISTS (SELECT 1 FROM files f WHERE f.content_id = contents.id)
    AND NOT EXISTS (SELECT 1 FROM past_versions v WHERE v.content_id = contents.id)
    AND NOT EXISTS (SELECT 1 FROM tape_files t WHERE t.content_id = contents.id)
    AND NOT EXISTS (SELECT 1 FROM pack_members m WHERE m.content_id = contents.id);

-- Whether a tape has the content, also one that was not read back yet or is
-- lost.
-- name: ContentIsRecorded :one
SELECT CAST(EXISTS (SELECT 1 FROM tape_files t WHERE t.content_id = @content)
    OR EXISTS (SELECT 1 FROM pack_members m JOIN tape_files t ON t.pack_id = m.pack_id WHERE m.content_id = @content) AS INTEGER) AS recorded;

-- name: GetFile :one
SELECT sqlc.embed(f), d.collection_id FROM files f JOIN dirs d ON d.id = f.dir_id WHERE f.id = ?;

-- name: FindFile :one
SELECT * FROM files WHERE dir_id = ? AND name = ?;

-- name: AddFile :one
INSERT INTO files (dir_id, name, item_id, size, mtime, content_id, scan_id, owner_id, attributes_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id;

-- name: SetFile :exec
UPDATE files SET item_id = ?, nas = ?, n = ?, size = ?, mtime = ?, content_id = ?, moved_to = ?, scan_id = ? WHERE id = ?;

-- The files whose current content no tape has, not even one that is lost, but that
-- have versions before it. This and the next three queries are about all files in
-- some directories, or with only, about some files there.
-- name: ListChangedSinceWritten :many
SELECT * FROM files f
WHERE (CAST(@only AS INTEGER) = 0 OR f.id IN (sqlc.slice(files))) AND f.dir_id IN (sqlc.slice(dirs)) AND EXISTS (SELECT 1 FROM past_versions v WHERE v.file_id = f.id)
    AND NOT EXISTS (SELECT 1 FROM tape_files t WHERE t.content_id = f.content_id)
    AND NOT EXISTS (SELECT 1 FROM pack_members m JOIN tape_files t ON t.pack_id = m.pack_id WHERE m.content_id = f.content_id);

-- Files that were moved to one that DeleteFilesWithoutTape is going to delete.
-- name: ForgetMovesWithoutTape :exec
UPDATE files SET nas = 1, moved_to = NULL WHERE files.moved_to IN (
    SELECT f.id FROM files f WHERE (CAST(@only AS INTEGER) = 0 OR f.id IN (sqlc.slice(files))) AND f.dir_id IN (sqlc.slice(dirs))
    AND NOT EXISTS (SELECT 1 FROM tape_files t WHERE t.content_id = f.content_id)
    AND NOT EXISTS (SELECT 1 FROM pack_members m JOIN tape_files t ON t.pack_id = m.pack_id WHERE m.content_id = f.content_id)
    AND NOT EXISTS (SELECT 1 FROM snapshot_changes s WHERE s.file_id = f.id));

-- The files without a version that a tape has. What a snapshot knows stays too, or its numbers
-- would not be those of its files any more.
-- name: DeleteFilesWithoutTape :many
DELETE FROM files
WHERE (CAST(@only AS INTEGER) = 0 OR files.id IN (sqlc.slice(files))) AND files.dir_id IN (sqlc.slice(dirs))
    AND NOT EXISTS (SELECT 1 FROM past_versions v WHERE v.file_id = files.id)
    AND NOT EXISTS (SELECT 1 FROM tape_files t WHERE t.content_id = files.content_id)
    AND NOT EXISTS (SELECT 1 FROM pack_members m JOIN tape_files t ON t.pack_id = m.pack_id WHERE m.content_id = files.content_id)
    AND NOT EXISTS (SELECT 1 FROM snapshot_changes s WHERE s.file_id = files.id)
RETURNING content_id, item_id;

-- name: SetFilesLeft :exec
UPDATE files SET nas = 3 WHERE (CAST(@only AS INTEGER) = 0 OR id IN (sqlc.slice(files))) AND dir_id IN (sqlc.slice(dirs)) AND nas = 0;

-- A file of which only a tape says that it exists.
-- name: SetFileUnseen :exec
UPDATE files SET nas = 3, moved_to = NULL WHERE id = ?;

-- name: ListFilesByID :many
SELECT sqlc.embed(f), d.collection_id FROM files f JOIN dirs d ON d.id = f.dir_id WHERE f.id IN (sqlc.slice(ids));

-- The files of one directory. The arguments from item on are 0 when they do not
-- matter; see catalog.walk. CROSS JOIN keeps SQLite from reading the whole tape
-- for every file.
-- name: ListFiles :many
SELECT sqlc.embed(f), d.collection_id FROM files f JOIN dirs d ON d.id = f.dir_id
WHERE f.dir_id = @dir AND f.name > @after
    AND (CAST(@item AS INTEGER) = 0 OR f.item_id = @item)
    AND (CAST(@present AS INTEGER) = 0 OR f.nas = 0)
    AND (CAST(@waiting AS INTEGER) = 0
        OR f.nas = 0 AND NOT coalesce((SELECT c.archived FROM contents c WHERE c.id = f.content_id), 0)
            AND NOT coalesce((SELECT i.later FROM items i WHERE i.id = f.item_id), 0))
    AND (CAST(@later AS INTEGER) = 0
        OR f.nas = 0 AND NOT coalesce((SELECT c.archived FROM contents c WHERE c.id = f.content_id), 0)
            AND (SELECT i.later FROM items i WHERE i.id = f.item_id) = 1)
    AND (CAST(@tape AS INTEGER) = 0
        OR EXISTS (SELECT 1 FROM tape_files t WHERE t.content_id = f.content_id AND t.file_id = f.id AND t.tape_id = @tape)
        OR EXISTS (SELECT 1 FROM pack_members m CROSS JOIN tape_files t ON t.pack_id = m.pack_id
            WHERE m.content_id = f.content_id AND m.file_id = f.id AND t.tape_id = @tape)
        OR EXISTS (SELECT 1 FROM past_versions v CROSS JOIN tape_files t ON t.content_id = v.content_id
            WHERE v.file_id = f.id AND t.file_id = f.id AND t.tape_id = @tape)
        OR EXISTS (SELECT 1 FROM past_versions v CROSS JOIN pack_members m ON m.content_id = v.content_id
                CROSS JOIN tape_files t ON t.pack_id = m.pack_id
            WHERE v.file_id = f.id AND m.file_id = f.id AND t.tape_id = @tape))
ORDER BY f.name LIMIT @count;

-- Each status by itself is in the order of the index, so a page reads nothing but its files.
-- name: ListFilesWithContent :many
SELECT sqlc.embed(f), d.collection_id FROM files f JOIN dirs d ON d.id = f.dir_id
WHERE f.id IN (
    SELECT found.id FROM (
        SELECT a.id FROM files a WHERE a.content_id = @content AND a.nas = 0 AND a.id > @after
        UNION
        SELECT a.id FROM files a WHERE a.content_id = @content AND a.nas = 1 AND a.id > @after
        UNION
        SELECT a.id FROM files a WHERE a.content_id = @content AND a.nas = 2 AND a.id > @after
        UNION
        SELECT a.id FROM files a WHERE a.content_id = @content AND a.nas = 3 AND a.id > @after
        UNION
        SELECT v.file_id FROM past_versions v WHERE v.content_id = @content AND v.file_id > @after
        ORDER BY 1 LIMIT @count) found)
ORDER BY f.id;

-- name: ListPastVersions :many
SELECT * FROM past_versions WHERE file_id IN (sqlc.slice(files)) ORDER BY file_id, n;

-- name: GetNewestPastVersion :one
SELECT * FROM past_versions WHERE file_id = ? ORDER BY n DESC LIMIT 1;

-- The owner and the extended attributes are those that the file has until now.
-- name: AddPastVersion :exec
INSERT INTO past_versions (file_id, n, size, mtime, content_id, owner_id, attributes_id)
SELECT f.id, @n, @size, @mtime, @content_id, f.owner_id, f.attributes_id FROM files f WHERE f.id = @file_id;

-- For a version of which nobody has noted the owner and the attributes.
-- name: AddPastVersionAlone :exec
INSERT INTO past_versions (file_id, n, size, mtime, content_id) VALUES (?, ?, ?, ?, ?);

-- name: DeletePastVersion :exec
DELETE FROM past_versions WHERE file_id = ? AND n = ?;

-- name: RenumberPastVersion :exec
UPDATE past_versions SET n = @to WHERE file_id = @file AND n = @n;

-- name: AddPack :one
INSERT INTO packs (item_id) VALUES (?) RETURNING id;

-- name: AddPackMember :exec
INSERT INTO pack_members (pack_id, offset, content_id, file_id) VALUES (?, ?, ?, ?);

-- name: DeletePackWithoutTape :exec
DELETE FROM packs WHERE packs.id = ? AND NOT EXISTS (SELECT 1 FROM tape_files t WHERE t.pack_id = packs.id);

-- name: AddTapeFile :one
INSERT INTO tape_files (tape_id, partition, start_block, size, pack_id, content_id, file_id, part_offset, part_sha256, hash_state, job_id, written_at, name)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id;

-- name: GetTapeFile :one
SELECT * FROM tape_files WHERE id = ?;

-- Two kinds of tapes do not count: one that has not taken the place of the old ones yet, see
-- tapes.moved_by, and one that is damaged, of which a check can add files.
-- name: SetTapeFileVerified :exec
UPDATE tape_files SET verified_at = coalesce(verified_at, @at),
    readable = CASE WHEN EXISTS (SELECT 1 FROM tapes WHERE tapes.id = tape_files.tape_id AND (tapes.moved_by IS NOT NULL OR tapes.condition <> 'ok')) THEN readable ELSE 1 END
WHERE tape_files.id = @id;

-- name: SetTapeFileReadable :exec
UPDATE tape_files SET readable = ? WHERE id = ?;

-- What was never read back stays unreadable, and so does what the last check could not read.
-- name: SetTapeFilesReadable :exec
UPDATE tape_files SET readable = 1 - readable
WHERE tape_files.tape_id = @tape AND readable <> CAST(@readable AS INTEGER) AND verified_at IS NOT NULL
    AND NOT EXISTS (SELECT 1 FROM unreadable_files u WHERE u.tape_file = tape_files.id);

-- For parts that do not make the content together.
-- name: SetPartsUnreadable :exec
UPDATE tape_files SET readable = 0
WHERE content_id = @content AND readable = 1 AND size < (SELECT c.size FROM contents c WHERE c.id = tape_files.content_id);

-- name: DeleteTapeFile :exec
DELETE FROM tape_files WHERE id = ?;

-- The first line of the condition follows from the second. It tells sqlc the types
-- of the parameters; a CAST in the second would keep SQLite from using the index.
-- name: ListTapeFiles :many
SELECT * FROM tape_files
WHERE tape_id = @tape AND (partition <> @partition OR start_block >= @start_block) AND id <> @id
    AND (partition, start_block, id) > (@partition, @start_block, @id)
ORDER BY partition, start_block, id LIMIT @count;

-- What nobody has read back yet, in the order of the tape. For a pack, the columns of
-- the content are NULL.
-- name: ListUnverified :many
SELECT sqlc.embed(t), c.sha256, c.size AS content_size, f.item_id AS file_item, p.item_id AS pack_item
FROM tape_files t
LEFT JOIN contents c ON c.id = t.content_id
LEFT JOIN files f ON f.id = t.file_id
LEFT JOIN packs p ON p.id = t.pack_id
WHERE t.tape_id = @tape AND t.verified_at IS NULL
    AND (t.partition <> @partition OR t.start_block >= @start_block) AND t.id <> @id -- as in ListTapeFiles
    AND (t.partition, t.start_block, t.id) > (@partition, @start_block, @id)
ORDER BY t.partition, t.start_block, t.id LIMIT @count;

-- What a tape has of each item that was not read back, as far as the files are still the
-- same and no tape that counts has them.
-- name: SumUnverifiedByItem :many
SELECT CAST(item_id AS INTEGER) AS item_id, count(*) AS files, CAST(sum(size) AS INTEGER) AS bytes
FROM (
    SELECT f.id, f.item_id, f.size
    FROM tape_files t CROSS JOIN files f ON f.id = t.file_id CROSS JOIN contents c ON c.id = f.content_id
    WHERE t.tape_id = @tape AND t.verified_at IS NULL AND f.content_id = t.content_id AND t.size = f.size AND f.nas = 0 AND c.archived = 0
    UNION ALL
    SELECT f.id, f.item_id, f.size
    FROM tape_files t CROSS JOIN pack_members m ON m.pack_id = t.pack_id CROSS JOIN files f ON f.id = m.file_id CROSS JOIN contents c ON c.id = f.content_id
    WHERE t.tape_id = @tape AND t.verified_at IS NULL AND f.content_id = m.content_id AND f.nas = 0 AND c.archived = 0
)
WHERE item_id IS NOT NULL GROUP BY item_id;

-- name: ListPackMembers :many
SELECT m.offset, m.file_id, c.sha256, c.size
FROM pack_members m JOIN contents c ON c.id = m.content_id WHERE m.pack_id = ? ORDER BY m.offset;

-- What a tape has in the order in which it was written, with the members of
-- packs. A page goes on after the entry with the id and, in a pack, the offset.
-- name: ListWritten :many
SELECT sqlc.embed(t), m.offset AS member_offset, m.content_id AS member_content, m.file_id AS member_file
FROM tape_files t
LEFT JOIN pack_members m ON m.pack_id = t.pack_id AND m.offset > CASE WHEN t.id = @id THEN CAST(@offset AS INTEGER) ELSE -1 END
WHERE t.tape_id = @tape AND (t.partition <> @partition OR t.start_block >= @start_block) -- as in ListTapeFiles
    AND (t.partition, t.start_block, t.id) >= (@partition, @start_block, @id)
    AND (m.pack_id IS NOT NULL OR t.pack_id IS NULL AND t.id <> @id)
ORDER BY t.partition, t.start_block, t.id, m.offset LIMIT @count;

-- Where contents are on tape: on their own, and in packs. A tape that has not taken the place of the
-- old ones yet is not among them, unless somebody asks about exactly that one; see tapes.moved_by.
-- name: ListDirectLocations :many
SELECT * FROM tape_files WHERE tape_id NOT IN (SELECT x.id FROM tapes x WHERE x.moved_by IS NOT NULL AND x.id <> @tape)
    AND content_id IN (sqlc.slice(contents));

-- name: ListPackLocations :many
SELECT sqlc.embed(t), m.offset, m.content_id, m.file_id FROM pack_members m JOIN tape_files t ON t.pack_id = m.pack_id
WHERE t.tape_id NOT IN (SELECT x.id FROM tapes x WHERE x.moved_by IS NOT NULL AND x.id <> @tape)
    AND m.content_id IN (sqlc.slice(contents));

-- What a scan compares with a folder on the NAS.
-- name: ListKnownFiles :many
SELECT f.id, f.name, f.nas, f.size, f.mtime, f.content_id, o.uid, o.gid, o.mode, a.hash AS attributes
FROM files f LEFT JOIN owners o ON o.id = f.owner_id LEFT JOIN attribute_sets a ON a.id = f.attributes_id
WHERE f.dir_id = @dir AND f.name > @after ORDER BY f.name LIMIT @count;

-- name: ListSubdirs :many
SELECT id, name, files FROM dirs WHERE parent_id = ? ORDER BY name;

-- name: ListSubdirTotals :many
SELECT name, files, bytes, gone_files FROM dirs WHERE parent_id = ?;

-- The order is that of the folders as they were found, so a disk reads what lies
-- together.
-- name: ListUnreadFiles :many
SELECT sqlc.embed(f), d.collection_id FROM files f JOIN dirs d ON d.id = f.dir_id
WHERE f.content_id IS NULL AND f.nas = 0 AND f.dir_id >= @dir AND (f.dir_id, f.id) > (@dir, @id)
ORDER BY f.dir_id, f.id LIMIT @count;

-- The condition on dir_id is always true. It makes SQLite search the index.
-- name: CountUnreadFiles :one
SELECT count(*) AS files, CAST(coalesce(sum(size), 0) AS INTEGER) AS bytes FROM files
WHERE content_id IS NULL AND nas = 0 AND dir_id > 0;

-- The same bytes are another content in another collection.
-- name: ListFilesNowWithContent :many
SELECT sqlc.embed(f), d.collection_id FROM contents a CROSS JOIN contents c ON c.sha256 = a.sha256
    CROSS JOIN files f ON f.content_id = c.id CROSS JOIN dirs d ON d.id = f.dir_id WHERE a.id = ?;

-- Unsaved is what no readable tape has, whatever the choice of the item is.
-- name: ListFilesUnsaved :many
SELECT f.id, f.dir_id, f.size, f.mtime, f.content_id,
    CAST(NOT coalesce((SELECT c.archived FROM contents c WHERE c.id = f.content_id), 0) AS INTEGER) AS unsaved
FROM files f WHERE f.id IN (sqlc.slice(ids)) AND f.nas = 0;

-- name: ListLastScans :many
SELECT * FROM scans ORDER BY id DESC LIMIT ?;

-- name: SetScanResult :exec
UPDATE scans SET result = ? WHERE id = ?;

-- name: ListScannedMounts :many
SELECT * FROM scanned_mounts ORDER BY path;

-- name: SetScannedMount :exec
INSERT INTO scanned_mounts (path, identity) VALUES (?, ?) ON CONFLICT (path) DO UPDATE SET identity = excluded.identity;

-- name: DeleteScannedMount :exec
DELETE FROM scanned_mounts WHERE path = ?;

-- name: ListFolderStats :many
SELECT sqlc.embed(folder_stats), scans.started_at FROM folder_stats JOIN scans ON scans.id = folder_stats.scan_id
ORDER BY folder_stats.parent, folder_stats.name;

-- name: ListFolderSums :many
SELECT folder_stats.parent, folder_stats.name, folder_stats.files, folder_stats.bytes, scans.started_at
FROM folder_stats JOIN scans ON scans.id = folder_stats.scan_id
ORDER BY folder_stats.parent, folder_stats.name;

-- name: ListFolderStatsIn :many
SELECT name, files, bytes FROM folder_stats WHERE parent = ? AND name <> '';

-- name: SetFolderStats :exec
INSERT INTO folder_stats (parent, name, scan_id, files, bytes, details) VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT (parent, name) DO UPDATE SET
    scan_id = excluded.scan_id, files = excluded.files, bytes = excluded.bytes, details = excluded.details;

-- name: DeleteFolderStats :exec
DELETE FROM folder_stats WHERE parent = ? AND name = ?;

-- How many files are on each tape.
-- name: CountFilesOnTapes :many
SELECT t.tape_id, t.files FROM collections
    CROSS JOIN dirs d ON d.collection_id = collections.id AND d.parent_id IS NULL
    CROSS JOIN dir_tapes t ON t.dir_id = d.id;

-- How many files of a collection are gone from the NAS while readable tapes have a version of them.
-- Only folders with gone files below them are looked at. A file that was moved (nas = 2) before
-- anything was written under its path counts for no tape: this is File.NeverHere of internal/catalog.
-- dirs.kept_files has the same number, kept by the triggers of add_kept_files with the same rule.
-- This goes through every gone file, seconds for millions, so only tests ask it, to compare.
-- name: CountGoneOnTapes :one
WITH RECURSIVE down (id) AS (
    SELECT d.id FROM dirs d WHERE d.collection_id = @collection AND d.parent_id IS NULL AND d.gone_files > 0
    UNION ALL
    SELECT d.id FROM down CROSS JOIN dirs d ON d.parent_id = down.id WHERE d.gone_files > 0
)
SELECT count(*) AS files FROM down CROSS JOIN files f ON f.dir_id = down.id
WHERE f.nas <> 0 AND (
    EXISTS (SELECT 1 FROM past_versions v CROSS JOIN contents c ON c.id = v.content_id WHERE v.file_id = f.id AND c.archived = 1)
    OR EXISTS (SELECT 1 FROM contents c WHERE c.id = f.content_id AND c.archived = 1) AND (f.nas <> 2
        OR EXISTS (SELECT 1 FROM past_versions v WHERE v.file_id = f.id)
        OR EXISTS (SELECT 1 FROM tape_files t WHERE t.content_id = f.content_id AND t.file_id = f.id)
        OR EXISTS (SELECT 1 FROM pack_members m WHERE m.content_id = f.content_id AND m.file_id = f.id)));

-- name: ListFirstOrder :many
SELECT collection_id FROM first_order ORDER BY turn;

-- name: DeleteFirstOrder :exec
DELETE FROM first_order;

-- name: AddToFirstOrder :exec
INSERT INTO first_order (collection_id, turn) VALUES (?, ?);

-- name: ListWriteHolds :many
SELECT * FROM write_holds;

-- name: SetWriteHold :exec
INSERT OR REPLACE INTO write_holds (collection_id, job, reason, waiting_bytes) VALUES (?, ?, ?, ?);

-- name: DeleteWriteHold :exec
DELETE FROM write_holds WHERE collection_id = ?;

-- name: ListAcceptedSuggestions :many
SELECT * FROM accepted_suggestions ORDER BY collection_id;

-- name: AddAcceptedSuggestion :exec
INSERT INTO accepted_suggestions (collection_id, suggestion, details) VALUES (?, ?, ?);

-- What of each item a tape has, without what nobody has read back yet. The title and the
-- edition are those of its entry in the summary of the collection, or empty.
-- name: ListItemsOnTape :many
SELECT i.id, CAST(iif(i.name = '', d.name, i.name) AS TEXT) AS name, CAST(parts.bytes AS INTEGER) AS bytes,
    CAST(coalesce(e.title, '') AS TEXT) AS title, CAST(coalesce(e.edition, '') AS TEXT) AS edition
FROM (SELECT x.item, sum(x.bytes) AS bytes FROM (
        SELECT f.item_id AS item, t.size AS bytes FROM tape_files t CROSS JOIN files f ON f.id = t.file_id
        WHERE t.tape_id = @tape AND t.verified_at IS NOT NULL
        UNION ALL
        SELECT p.item_id AS item, t.size AS bytes FROM tape_files t CROSS JOIN packs p ON p.id = t.pack_id
        WHERE t.tape_id = @tape AND t.verified_at IS NOT NULL
    ) x WHERE x.item IS NOT NULL GROUP BY x.item) parts
    CROSS JOIN items i ON i.id = parts.item CROSS JOIN dirs d ON d.id = i.dir_id
    LEFT JOIN summaries s ON s.collection_id = i.collection_id
    LEFT JOIN files f ON i.name <> '' AND f.dir_id = i.dir_id AND f.name = i.name
    LEFT JOIN summary_entries e ON e.id = iif(i.name = '',
        (SELECT a.id FROM summary_entries a WHERE a.dir_id = i.dir_id AND a.run = s.run),
        (SELECT a.id FROM summary_entries a WHERE a.file_id = f.id AND a.run = s.run));

-- Whether the NAS has another file of the same collection with a content, as far as the last scan knows. The +
-- keeps the query on the index of the contents.
-- name: HasOtherFileWithContent :one
SELECT CAST(EXISTS (SELECT 1 FROM files a CROSS JOIN dirs d ON d.id = a.dir_id CROSS JOIN contents c ON c.collection_id = d.collection_id AND c.sha256 = @sha256
    CROSS JOIN files o ON o.content_id = c.id AND o.nas = 0 AND +o.id <> a.id WHERE a.id = @file) AS INTEGER) AS other;
