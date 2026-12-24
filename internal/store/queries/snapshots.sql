-- Snapshots; see the migration add_snapshots and internal/catalog/snapshots.go. The state of a
-- file is 0 for one that is there, 1 for deleted and 2 for left out.

-- name: AddSnapshot :one
INSERT INTO snapshots (collection_id, job_id, taken_at)
SELECT c.id, @job, @taken_at FROM collections c WHERE c.slug = @slug RETURNING id, collection_id;

-- What is not as in the newest snapshot before. It reads every file of the collection once.
-- name: FreezeFiles :exec
INSERT INTO snapshot_changes (file_id, snapshot_id, state, content_id, size, mtime)
SELECT f.id, @snapshot, f.nas <> 0, CASE f.nas WHEN 0 THEN f.content_id END, f.size, f.mtime
FROM dirs d CROSS JOIN files f ON f.dir_id = d.id
    LEFT JOIN snapshot_changes c ON c.file_id = f.id AND c.snapshot_id = (SELECT max(x.snapshot_id) FROM snapshot_changes x WHERE x.file_id = f.id)
WHERE d.collection_id = @collection
    AND CASE f.nas WHEN 0 THEN c.state IS NOT 0 OR f.content_id IS NULL OR c.content_id IS NOT f.content_id ELSE c.state <> 1 END;

-- What has to be written for a snapshot, by items: what no tape has of the chain to which a tape
-- belongs. On the tape that is written, what was not read back yet counts as there too. With a job, only
-- what that one has written counts, for a full copy next to an older one. A file that
-- is not on the NAS any more cannot be written, and neither can one that has changed since, as far
-- as the last scan knows; see Catalog.InSnapshot. The + keeps the query on the index of the contents.
-- name: ListSnapshotItems :many
SELECT CAST(f.item_id AS INTEGER) AS item, i.name <> '' AS single, count(*) AS files, CAST(sum(s.size) AS INTEGER) AS bytes
FROM snapshot_files s CROSS JOIN files f ON f.id = s.file_id CROSS JOIN items i ON i.id = f.item_id
WHERE s.snapshot_id = @snapshot AND s.state = 0 AND f.nas = 0
    AND iif(s.content_id IS NULL, f.size = s.size AND f.mtime = s.mtime, f.content_id = s.content_id)
    AND NOT EXISTS (SELECT 1 FROM tape_files t WHERE t.content_id = s.content_id
        AND (t.readable = 1 AND +t.tape_id IN (SELECT tapes.id FROM tapes WHERE tapes.id = @chain OR tapes.chain = (SELECT x.chain FROM tapes x WHERE x.id = @chain))
            OR +t.tape_id = @tape AND t.verified_at IS NULL) AND (CAST(@job AS INTEGER) = 0 OR t.job_id = @job))
    AND NOT EXISTS (SELECT 1 FROM pack_members m CROSS JOIN tape_files t ON t.pack_id = m.pack_id WHERE m.content_id = s.content_id
        AND (t.readable = 1 AND +t.tape_id IN (SELECT tapes.id FROM tapes WHERE tapes.id = @chain OR tapes.chain = (SELECT x.chain FROM tapes x WHERE x.id = @chain))
            OR +t.tape_id = @tape AND t.verified_at IS NULL) AND (CAST(@job AS INTEGER) = 0 OR t.job_id = @job))
GROUP BY f.item_id ORDER BY f.item_id;

-- name: HasSnapshotChanges :one
SELECT EXISTS (SELECT 1 FROM snapshot_changes WHERE snapshot_id = ?);

-- The state of some files in a snapshot.
-- name: ListSnapshotFiles :many
SELECT c.file_id, c.state, c.content_id, n.sha256, c.size, c.mtime
FROM files f CROSS JOIN snapshot_changes c ON c.file_id = f.id
    AND c.snapshot_id = (SELECT max(x.snapshot_id) FROM snapshot_changes x WHERE x.file_id = f.id AND x.snapshot_id <= @snapshot)
    LEFT JOIN contents n ON n.id = c.content_id
WHERE f.id IN (sqlc.slice(files));

-- Everything that the snapshots up to one know about some files. The list has to be the last
-- parameter, because sqlc numbers the others as if it was only one.
-- name: ListSnapshotChanges :many
SELECT c.file_id, c.snapshot_id, c.state, n.sha256 FROM snapshot_changes c LEFT JOIN contents n ON n.id = c.content_id
WHERE c.snapshot_id <= @snapshot AND c.file_id IN (sqlc.slice(files)) ORDER BY c.file_id, c.snapshot_id;

-- name: SetSnapshotContent :exec
INSERT INTO snapshot_changes (file_id, snapshot_id, state, content_id, size, mtime) VALUES (?, ?, 0, ?, ?, ?)
ON CONFLICT (file_id, snapshot_id) DO UPDATE SET state = 0, content_id = excluded.content_id, size = excluded.size, mtime = excluded.mtime;

-- The files of which no tape of the chain has the content that they had. The tape is the last one of it.
-- name: LeaveOutOfSnapshot :exec
INSERT INTO snapshot_changes (file_id, snapshot_id, state, content_id, size, mtime)
SELECT s.file_id, s.snapshot_id, 2, NULL, s.size, s.mtime FROM snapshot_files s
WHERE s.snapshot_id = @snapshot AND s.state = 0
    AND NOT EXISTS (SELECT 1 FROM tape_files t WHERE t.content_id = s.content_id AND t.readable = 1
        AND +t.tape_id IN (SELECT tapes.id FROM tapes WHERE tapes.id = @tape OR tapes.chain = (SELECT x.chain FROM tapes x WHERE x.id = @tape)))
    AND NOT EXISTS (SELECT 1 FROM pack_members m CROSS JOIN tape_files t ON t.pack_id = m.pack_id
        WHERE m.content_id = s.content_id AND t.readable = 1
        AND +t.tape_id IN (SELECT tapes.id FROM tapes WHERE tapes.id = @tape OR tapes.chain = (SELECT x.chain FROM tapes x WHERE x.id = @tape)))
ON CONFLICT (file_id, snapshot_id) DO UPDATE SET state = 2, content_id = NULL;

-- The files of a snapshot whose history lacks the content that they had: a scan has found another one
-- there before any tape had it, and then a tape got it from a duplicate.
-- name: ListUnknownVersions :many
SELECT s.file_id, CAST(s.content_id AS INTEGER) AS content_id, s.size, s.mtime FROM snapshot_files s CROSS JOIN files f ON f.id = s.file_id
WHERE s.snapshot_id = @snapshot AND s.state = 0 AND s.content_id IS NOT NULL AND f.content_id IS NOT s.content_id
    AND NOT EXISTS (SELECT 1 FROM past_versions v WHERE v.file_id = s.file_id AND v.content_id = s.content_id);

-- The sums of a snapshot for each directory in which something differs, as in the migration
-- add_snapshot_folders.
-- name: SumSnapshotFolders :many
WITH RECURSIVE up (dir_id, files, bytes, new, new_bytes, changed, changed_bytes, was_bytes, deleted, deleted_bytes, left_out) AS (
    SELECT f.dir_id,
        sum((x.state = 0) - (x.was IS 0)), sum(iif(x.state = 0, x.size, 0) - iif(x.was = 0, x.was_size, 0)),
        sum(x.kind = 1), sum(iif(x.kind = 1, x.size, 0)),
        sum(x.kind = 2), sum(iif(x.kind = 2, x.size, 0)), sum(iif(x.kind = 2 AND x.was = 0, x.was_size, 0)),
        sum(x.kind = 3), sum(iif(x.kind = 3 AND x.was = 0, x.was_size, 0)), sum(x.kind = 4)
    FROM snapshot_differences x CROSS JOIN files f ON f.id = x.file_id WHERE x.snapshot_id = @snapshot GROUP BY f.dir_id
    UNION ALL
    SELECT d.parent_id, up.files, up.bytes, up.new, up.new_bytes, up.changed, up.changed_bytes, up.was_bytes, up.deleted, up.deleted_bytes, up.left_out
    FROM up CROSS JOIN dirs d ON d.id = up.dir_id WHERE d.parent_id IS NOT NULL)
SELECT CAST(dir_id AS INTEGER) AS dir_id,
    CAST(sum(files) AS INTEGER) AS files, CAST(sum(bytes) AS INTEGER) AS bytes, CAST(sum(new) AS INTEGER) AS new, CAST(sum(new_bytes) AS INTEGER) AS new_bytes,
    CAST(sum(changed) AS INTEGER) AS changed, CAST(sum(changed_bytes) AS INTEGER) AS changed_bytes, CAST(sum(was_bytes) AS INTEGER) AS was_bytes,
    CAST(sum(deleted) AS INTEGER) AS deleted, CAST(sum(deleted_bytes) AS INTEGER) AS deleted_bytes, CAST(sum(left_out) AS INTEGER) AS left_out
FROM up GROUP BY dir_id;

-- name: AddSnapshotFolder :exec
INSERT INTO snapshot_folders (dir_id, snapshot_id, files, bytes, new, new_bytes, changed, changed_bytes, was_bytes, deleted, deleted_bytes, left_out)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: GetRootDirOfSnapshot :one
SELECT d.id FROM snapshots s JOIN dirs d ON d.collection_id = s.collection_id WHERE s.id = ? AND d.parent_id IS NULL;

-- name: DeleteSnapshotFolders :exec
DELETE FROM snapshot_folders WHERE snapshot_id = ?;

-- The first snapshot on a volume is a full copy, whatever the settings say.
-- name: PutSnapshotOnTape :exec
UPDATE snapshots SET volume_id = (SELECT t.volume_id FROM tapes t WHERE t.id = @tape), full = @full, bytes = @bytes,
    copies = (SELECT c.copies FROM collections c WHERE c.id = snapshots.collection_id), files = @files, new = @new, changed = @changed, deleted = @deleted, left_out = @left_out
WHERE snapshots.id = @id;

-- name: FinishSnapshot :exec
UPDATE snapshots SET job_id = NULL WHERE id = ? AND volume_id IS NOT NULL;

-- name: TakeSnapshotOffTape :exec
UPDATE snapshots SET volume_id = NULL WHERE id = ? AND job_id IS NOT NULL;

-- What was left out may be readable when it is written to the next tape.
-- name: RetryLeftOut :exec
UPDATE snapshot_changes SET state = 0 WHERE snapshot_id = ? AND state = 2;

-- name: DeleteUnfinishedSnapshot :exec
DELETE FROM snapshots WHERE job_id = ?;

-- The newest first, without the one in the making.
-- name: ListSnapshots :many
SELECT sqlc.embed(s), CAST(v.number AS INTEGER) AS volume FROM snapshots s JOIN volumes v ON v.id = s.volume_id
WHERE s.collection_id = ? AND s.job_id IS NULL ORDER BY s.id DESC;

-- Those on a tape, the oldest first, with the one that its job is about to finish.
-- name: ListSnapshotsOnTape :many
SELECT sqlc.embed(snapshots), snapshot_tapes.full, snapshot_tapes.bytes, snapshot_tapes.lacks
FROM snapshot_tapes JOIN snapshots ON snapshots.id = snapshot_tapes.snapshot_id
WHERE snapshot_tapes.tape_id = ? ORDER BY snapshots.id;

-- The tapes of all complete snapshots of a collection, or of all collections for 0.
-- name: ListSnapshotTapes :many
SELECT snapshots.collection_id, snapshots.copies, snapshot_tapes.snapshot_id, snapshot_tapes.tape_id, snapshot_tapes.full,
    snapshot_tapes.bytes, snapshot_tapes.lacks
FROM snapshot_tapes JOIN snapshots ON snapshots.id = snapshot_tapes.snapshot_id
WHERE (CAST(@collection AS INTEGER) = 0 OR snapshots.collection_id = @collection) AND snapshot_tapes.job_id IS NULL AND snapshots.job_id IS NULL
ORDER BY snapshot_tapes.snapshot_id, snapshot_tapes.tape_id;

-- The snapshot is on the tape of another chain, or a part of it.
-- name: PutSnapshotCopy :exec
INSERT OR REPLACE INTO snapshot_copies (snapshot_id, tape_id, job_id, full, bytes, lacks) VALUES (?, ?, ?, ?, ?, 0);

-- The snapshots on a tape of which it is not certain what they lack there: the one that a job has
-- just written, and older ones that lack some files. A file can have its old content again, or
-- another one can have it now.
-- name: ListUncertainCopies :many
SELECT snapshot_id FROM snapshot_copies WHERE tape_id = ? AND (lacks > 0 OR job_id IS NOT NULL);

-- The files of a snapshot that the chain of a tape lacks. The tape is the last one of it.
-- name: CountLacking :one
SELECT count(*) AS files, CAST(coalesce(sum(s.size), 0) AS INTEGER) AS bytes FROM snapshot_files s
WHERE s.snapshot_id = @snapshot AND s.state = 0
    AND NOT EXISTS (SELECT 1 FROM tape_files t WHERE t.content_id = s.content_id AND t.readable = 1
        AND +t.tape_id IN (SELECT tapes.id FROM tapes WHERE tapes.id = @tape OR tapes.chain = (SELECT x.chain FROM tapes x WHERE x.id = @tape)))
    AND NOT EXISTS (SELECT 1 FROM pack_members m CROSS JOIN tape_files t ON t.pack_id = m.pack_id
        WHERE m.content_id = s.content_id AND t.readable = 1
        AND +t.tape_id IN (SELECT tapes.id FROM tapes WHERE tapes.id = @tape OR tapes.chain = (SELECT x.chain FROM tapes x WHERE x.id = @tape)));

-- Some of the files that CountLacking counts: those that are not on the NAS any more as the snapshot has them, as far as the
-- last scan knows. It is the opposite of what ListSnapshotItems looks for.
-- name: ListLackingAndChanged :many
SELECT f.id FROM snapshot_files s CROSS JOIN files f ON f.id = s.file_id
WHERE s.snapshot_id = @snapshot AND s.state = 0
    AND (f.nas <> 0 OR iif(s.content_id IS NULL, f.size = s.size AND f.mtime = s.mtime, f.content_id = s.content_id) IS NOT 1)
    AND NOT EXISTS (SELECT 1 FROM tape_files t WHERE t.content_id = s.content_id AND t.readable = 1
        AND +t.tape_id IN (SELECT tapes.id FROM tapes WHERE tapes.id = @tape OR tapes.chain = (SELECT x.chain FROM tapes x WHERE x.id = @tape)))
    AND NOT EXISTS (SELECT 1 FROM pack_members m CROSS JOIN tape_files t ON t.pack_id = m.pack_id
        WHERE m.content_id = s.content_id AND t.readable = 1
        AND +t.tape_id IN (SELECT tapes.id FROM tapes WHERE tapes.id = @tape OR tapes.chain = (SELECT x.chain FROM tapes x WHERE x.id = @tape)))
LIMIT @count;

-- What the tapes of a chain have of a snapshot, by the numbers of their volumes. A file that several of
-- them have counts for the newest one, so that a snapshot needs an old tape only if it has to.
-- name: SumSnapshotOnChain :many
SELECT CAST(h.volume AS INTEGER) AS volume, count(*) AS files, CAST(sum(h.size) AS INTEGER) AS bytes FROM (
    SELECT s.size, max(
        coalesce((SELECT max(v.number) FROM tape_files t CROSS JOIN tapes l ON l.id = t.tape_id CROSS JOIN volumes v ON v.id = l.volume_id
            WHERE t.content_id = s.content_id AND t.readable = 1 AND l.chain = @chain), 0),
        coalesce((SELECT max(v.number) FROM pack_members m CROSS JOIN tape_files t ON t.pack_id = m.pack_id CROSS JOIN tapes l ON l.id = t.tape_id CROSS JOIN volumes v ON v.id = l.volume_id
            WHERE m.content_id = s.content_id AND t.readable = 1 AND l.chain = @chain), 0)) AS volume
    FROM snapshot_files s WHERE s.snapshot_id = @snapshot AND s.state = 0) h
WHERE h.volume > 0 GROUP BY h.volume ORDER BY h.volume;

-- name: SetLacking :exec
UPDATE snapshot_copies SET lacks = ? WHERE snapshot_id = ? AND tape_id = ?;

-- The tapes of the chains of one copy of a collection, in the order in which they were written.
-- name: ListChains :many
SELECT tapes.id, CAST(tapes.chain AS INTEGER) AS chain FROM tapes CROSS JOIN volumes v ON v.id = tapes.volume_id
WHERE v.collection_id = ? AND tapes.copy = ? AND tapes.chain IS NOT NULL ORDER BY v.number, +tapes.id;

-- The tapes of the chain to which a tape belongs, in the same order.
-- name: ListChainOfTape :many
SELECT tapes.id, CAST(tapes.chain AS INTEGER) AS chain, v.number AS volume FROM tapes CROSS JOIN volumes v ON v.id = tapes.volume_id
WHERE tapes.chain = (SELECT x.chain FROM tapes x WHERE x.id = @tape) ORDER BY v.number, +tapes.id;

-- What a tape says about each tape of its chain up to itself.
-- name: ListChainUpTo :many
SELECT tapes.id, tapes.prefix, tapes.number, tapes.digits, CAST(coalesce(tapes.barcode, '') AS TEXT) AS barcode,
    CAST(coalesce(tapes.volume_uuid, '') AS TEXT) AS volume_uuid, v.number AS volume
FROM tapes CROSS JOIN volumes v ON v.id = tapes.volume_id
WHERE tapes.chain = (SELECT x.chain FROM tapes x WHERE x.id = @tape)
    AND v.number <= (SELECT y.number FROM tapes z JOIN volumes y ON y.id = z.volume_id WHERE z.id = @tape) ORDER BY v.number, +tapes.id;

-- Whether nobody has noted the name of something on a tape of a chain.
-- name: ChainLacksNames :one
SELECT EXISTS (SELECT 1 FROM tapes CROSS JOIN tape_files t ON t.tape_id = tapes.id AND t.name IS NULL WHERE tapes.chain = ?);

-- name: SetSnapshotNeed :exec
INSERT INTO snapshot_needs (snapshot_id, tape_id, needs, files, bytes) VALUES (?, ?, ?, ?, ?)
ON CONFLICT (snapshot_id, tape_id, needs) DO UPDATE SET files = excluded.files, bytes = excluded.bytes, unreadable = 0;

-- The tapes from which the files of a snapshot are read that is on a tape, the earliest first.
-- name: ListSnapshotNeeds :many
SELECT n.needs, n.files, n.bytes FROM snapshot_needs n JOIN tapes t ON t.id = n.needs JOIN volumes v ON v.id = t.volume_id
WHERE n.snapshot_id = ? AND n.tape_id = ? ORDER BY v.number, t.id;

-- name: DeleteSnapshotNeeds :exec
DELETE FROM snapshot_needs WHERE snapshot_id = ?;

-- name: DeleteSnapshotNeedsOnTape :exec
DELETE FROM snapshot_needs WHERE snapshot_id = ? AND tape_id = ?;

-- name: DeleteNeedsOfUnfinishedCopy :exec
DELETE FROM snapshot_needs WHERE (snapshot_id, tape_id) IN (SELECT snapshot_copies.snapshot_id, snapshot_copies.tape_id FROM snapshot_copies WHERE snapshot_copies.job_id = ?);

-- name: FinishSnapshotCopy :exec
UPDATE snapshot_copies SET job_id = NULL WHERE job_id = ?;

-- name: DeleteUnfinishedSnapshotCopy :exec
DELETE FROM snapshot_copies WHERE job_id = ?;

-- name: ListSnapshotHolds :many
SELECT * FROM snapshot_holds;

-- name: SetSnapshotHold :exec
INSERT OR REPLACE INTO snapshot_holds (snapshot_id, copy, job, reason) VALUES (?, ?, ?, ?);

-- name: DeleteSnapshotHold :exec
DELETE FROM snapshot_holds WHERE snapshot_id = ? AND copy = ?;

-- The last complete snapshot of each collection up to a time, and the last turn without one.
-- name: ListLastSnapshots :many
SELECT collection_id, CAST(max(taken_at) AS INTEGER) AS taken_at FROM snapshots
WHERE job_id IS NULL AND taken_at <= ? GROUP BY collection_id;

-- name: ListSnapshotSkips :many
SELECT * FROM snapshot_skips WHERE skipped_at <= ?;

-- name: SetSnapshotSkip :exec
INSERT OR REPLACE INTO snapshot_skips (collection_id, skipped_at) VALUES (?, ?);

-- How many snapshots are on each tape, without the one in the making.
-- name: CountSnapshotsOnTapes :many
SELECT tape_id AS id, count(*) AS snapshots FROM snapshot_tapes WHERE job_id IS NULL GROUP BY tape_id;

-- What a snapshot has of a directory and everything below it, by the tapes that have it: one
-- row for each different set of tapes. With a kind, only the files that differ in that way in the
-- snapshot changed_in, see snapshot_differences. With an item, only the files of that one. tapes has the
-- number of each tape times 2, plus 1 if what it has counts as a copy. A tape that has it twice is there twice. CROSS JOIN fixes the
-- order, which follows the files and never a tape.
-- name: SumSnapshotBelow :many
WITH RECURSIVE tree (id) AS (
    SELECT CAST(@dir AS INTEGER)
    UNION ALL
    SELECT d.id FROM tree CROSS JOIN dirs d ON d.parent_id = tree.id
    WHERE CAST(@kind AS INTEGER) = 0 OR EXISTS (SELECT 1 FROM snapshot_folders s WHERE s.dir_id = d.id AND s.snapshot_id = @changed_in))
SELECT s.state, CAST(s.tapes AS TEXT) AS tapes, count(*) AS files, CAST(sum(s.size) AS INTEGER) AS bytes
FROM (SELECT c.state, c.size, iif(c.state <> 0, '', coalesce((SELECT group_concat(has.tape, ' ') FROM (
            SELECT t.tape_id * 2 + t.readable AS tape FROM tape_files t WHERE t.content_id = c.content_id AND t.size = c.size
            UNION ALL
            SELECT t.tape_id * 2 + t.readable FROM pack_members m CROSS JOIN tape_files t ON t.pack_id = m.pack_id WHERE m.content_id = c.content_id) has), '')) AS tapes
    FROM tree CROSS JOIN files f ON f.dir_id = tree.id CROSS JOIN snapshot_changes c ON c.file_id = f.id
        AND c.snapshot_id = (SELECT max(x.snapshot_id) FROM snapshot_changes x WHERE x.file_id = f.id AND x.snapshot_id <= @snapshot)
    WHERE c.state <> 1 AND (CAST(@item AS INTEGER) = 0 OR f.item_id = @item)
        AND (CAST(@kind AS INTEGER) = 0 OR EXISTS (SELECT 1 FROM snapshot_differences x WHERE x.file_id = f.id AND x.snapshot_id = @changed_in AND x.kind = @kind))) s
GROUP BY s.state, s.tapes;

-- Some of the files there that were left out of a snapshot.
-- name: ListLeftOutBelow :many
WITH RECURSIVE tree (id) AS (
    SELECT CAST(@dir AS INTEGER)
    UNION ALL
    SELECT d.id FROM tree CROSS JOIN dirs d ON d.parent_id = tree.id
    WHERE CAST(@kind AS INTEGER) = 0 OR EXISTS (SELECT 1 FROM snapshot_folders s WHERE s.dir_id = d.id AND s.snapshot_id = @changed_in))
SELECT f.id FROM tree CROSS JOIN files f ON f.dir_id = tree.id CROSS JOIN snapshot_changes c ON c.file_id = f.id
    AND c.snapshot_id = (SELECT max(x.snapshot_id) FROM snapshot_changes x WHERE x.file_id = f.id AND x.snapshot_id <= @snapshot)
WHERE c.state = 2 AND (CAST(@item AS INTEGER) = 0 OR f.item_id = @item)
        AND (CAST(@kind AS INTEGER) = 0 OR EXISTS (SELECT 1 FROM snapshot_differences x WHERE x.file_id = f.id AND x.snapshot_id = @changed_in AND x.kind = @kind)) LIMIT @count;

-- Some directories in one, by name, with what a snapshot has in each of them, and with the sums of
-- the snapshot changed_in. Most have nothing to show, so the caller reads on.
-- name: ListDirsAsOf :many
SELECT sqlc.embed(dirs),
    CAST(coalesce(sum(iif(s.snapshot_id <= @snapshot, s.files, 0)), 0) AS INTEGER) AS files,
    CAST(coalesce(sum(iif(s.snapshot_id <= @snapshot, s.bytes, 0)), 0) AS INTEGER) AS bytes,
    CAST(coalesce(sum(iif(s.snapshot_id = @snapshot, s.left_out, 0)), 0) AS INTEGER) AS left_out,
    CAST(coalesce(sum(iif(s.snapshot_id = @changed_in, s.new + s.changed + s.deleted + s.left_out, 0)), 0) AS INTEGER) AS different,
    CAST(coalesce(sum(iif(s.snapshot_id = @changed_in, s.new, 0)), 0) AS INTEGER) AS new,
    CAST(coalesce(sum(iif(s.snapshot_id = @changed_in, s.new_bytes, 0)), 0) AS INTEGER) AS new_bytes,
    CAST(coalesce(sum(iif(s.snapshot_id = @changed_in, s.changed, 0)), 0) AS INTEGER) AS changed,
    CAST(coalesce(sum(iif(s.snapshot_id = @changed_in, s.changed_bytes, 0)), 0) AS INTEGER) AS changed_bytes,
    CAST(coalesce(sum(iif(s.snapshot_id = @changed_in, s.was_bytes, 0)), 0) AS INTEGER) AS was_bytes,
    CAST(coalesce(sum(iif(s.snapshot_id = @changed_in, s.deleted, 0)), 0) AS INTEGER) AS deleted,
    CAST(coalesce(sum(iif(s.snapshot_id = @changed_in, s.deleted_bytes, 0)), 0) AS INTEGER) AS deleted_bytes
FROM dirs LEFT JOIN snapshot_folders s ON s.dir_id = dirs.id AND s.snapshot_id <= max(@snapshot, @changed_in)
WHERE dirs.id IN (SELECT d.id FROM dirs d WHERE d.parent_id = @parent AND d.name > @after ORDER BY d.name LIMIT @count)
GROUP BY dirs.id ORDER BY dirs.name;

-- The same for one directory.
-- name: GetDirAsOf :one
SELECT CAST(coalesce(sum(iif(s.snapshot_id <= @snapshot, s.files, 0)), 0) AS INTEGER) AS files,
    CAST(coalesce(sum(iif(s.snapshot_id <= @snapshot, s.bytes, 0)), 0) AS INTEGER) AS bytes,
    CAST(coalesce(sum(iif(s.snapshot_id = @snapshot, s.left_out, 0)), 0) AS INTEGER) AS left_out,
    CAST(coalesce(sum(iif(s.snapshot_id = @changed_in, s.new + s.changed + s.deleted + s.left_out, 0)), 0) AS INTEGER) AS different,
    CAST(coalesce(sum(iif(s.snapshot_id = @changed_in, s.new, 0)), 0) AS INTEGER) AS new,
    CAST(coalesce(sum(iif(s.snapshot_id = @changed_in, s.new_bytes, 0)), 0) AS INTEGER) AS new_bytes,
    CAST(coalesce(sum(iif(s.snapshot_id = @changed_in, s.changed, 0)), 0) AS INTEGER) AS changed,
    CAST(coalesce(sum(iif(s.snapshot_id = @changed_in, s.changed_bytes, 0)), 0) AS INTEGER) AS changed_bytes,
    CAST(coalesce(sum(iif(s.snapshot_id = @changed_in, s.was_bytes, 0)), 0) AS INTEGER) AS was_bytes,
    CAST(coalesce(sum(iif(s.snapshot_id = @changed_in, s.deleted, 0)), 0) AS INTEGER) AS deleted,
    CAST(coalesce(sum(iif(s.snapshot_id = @changed_in, s.deleted_bytes, 0)), 0) AS INTEGER) AS deleted_bytes
FROM snapshot_folders s WHERE s.dir_id = @dir AND s.snapshot_id <= max(@snapshot, @changed_in);

-- Those of the next files in a directory, by name, that differ in one way in a snapshot. It looks
-- at as many as read_at_once.
-- name: ListDifferencesIn :many
SELECT f.id, f.name FROM (SELECT files.id, files.name FROM files WHERE files.dir_id = @dir AND files.name > @after ORDER BY files.name LIMIT @read_at_once) f
    CROSS JOIN snapshot_differences x ON x.file_id = f.id AND x.snapshot_id = @snapshot
WHERE x.kind = CAST(@kind AS INTEGER) ORDER BY f.name;

-- The last one of these files, if there are as many.
-- name: GetFileNameAhead :one
SELECT files.name FROM files WHERE files.dir_id = @dir AND files.name > @after ORDER BY files.name LIMIT 1 OFFSET @skip;

-- The files in a directory and everything below it that differ in one way in a snapshot, by their
-- numbers. This one goes through all differences of the snapshot.
-- name: ListDifferencesBelow :many
WITH RECURSIVE tree (id) AS (
    SELECT CAST(@dir AS INTEGER)
    UNION ALL
    SELECT d.id FROM tree CROSS JOIN dirs d ON d.parent_id = tree.id
    WHERE EXISTS (SELECT 1 FROM snapshot_folders s WHERE s.dir_id = d.id AND s.snapshot_id = @snapshot))
SELECT x.file_id FROM snapshot_differences x CROSS JOIN files f ON f.id = x.file_id
WHERE x.snapshot_id = @snapshot AND x.file_id > @after AND f.dir_id IN (SELECT tree.id FROM tree) AND x.kind = CAST(@kind AS INTEGER)
ORDER BY x.file_id LIMIT @count;

-- This one goes through the files of the directories that have such files somewhere, but not through
-- more than read_at_once. So it finds too few if there are more.
-- name: ListDifferencesInTree :many
WITH RECURSIVE tree (id) AS (
    SELECT CAST(@dir AS INTEGER)
    UNION ALL
    SELECT d.id FROM tree CROSS JOIN dirs d ON d.parent_id = tree.id
    WHERE EXISTS (SELECT 1 FROM snapshot_folders s WHERE s.dir_id = d.id AND s.snapshot_id = @snapshot
        AND CASE CAST(@kind AS INTEGER) WHEN 1 THEN s.new WHEN 2 THEN s.changed WHEN 3 THEN s.deleted ELSE s.left_out END > 0))
SELECT f.id FROM (SELECT files.id FROM tree CROSS JOIN files ON files.dir_id = tree.id LIMIT @read_at_once) f
    CROSS JOIN snapshot_differences x ON x.file_id = f.id AND x.snapshot_id = @snapshot
WHERE x.kind = CAST(@kind AS INTEGER);

-- Which of some files differ in one way in a snapshot.
-- name: ListDifferencesOf :many
SELECT x.file_id FROM files f CROSS JOIN snapshot_differences x ON x.file_id = f.id AND x.snapshot_id = @snapshot
WHERE x.kind = CAST(@kind AS INTEGER) AND f.id IN (sqlc.slice(files));
