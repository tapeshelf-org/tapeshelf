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

-- What has to be written for a snapshot, by items: what tape does not have. With a job, only
-- what that one has written counts as there, for a full copy next to an older one. A file that
-- is not on the NAS any more cannot be written, and neither can one that has changed since, as far
-- as the last scan knows; see Catalog.InSnapshot.
-- name: ListSnapshotItems :many
SELECT CAST(f.item_id AS INTEGER) AS item, i.name <> '' AS single, count(*) AS files, CAST(sum(s.size) AS INTEGER) AS bytes
FROM snapshot_files s CROSS JOIN files f ON f.id = s.file_id CROSS JOIN items i ON i.id = f.item_id
WHERE s.snapshot_id = @snapshot AND s.state = 0 AND f.nas = 0
    AND iif(s.content_id IS NULL, f.size = s.size AND f.mtime = s.mtime, f.content_id = s.content_id)
    AND NOT EXISTS (SELECT 1 FROM tape_files t WHERE t.content_id = s.content_id AND t.tape_id = @tape
        AND (t.readable = 1 OR t.verified_at IS NULL) AND (CAST(@job AS INTEGER) = 0 OR t.job_id = @job))
    AND NOT EXISTS (SELECT 1 FROM pack_members m CROSS JOIN tape_files t ON t.pack_id = m.pack_id WHERE m.content_id = s.content_id AND t.tape_id = @tape
        AND (t.readable = 1 OR t.verified_at IS NULL) AND (CAST(@job AS INTEGER) = 0 OR t.job_id = @job))
GROUP BY f.item_id ORDER BY f.item_id;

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

-- The files of which the tape has not got the content that they had.
-- name: LeaveOutOfSnapshot :exec
INSERT INTO snapshot_changes (file_id, snapshot_id, state, content_id, size, mtime)
SELECT s.file_id, s.snapshot_id, 2, NULL, s.size, s.mtime FROM snapshot_files s
WHERE s.snapshot_id = @snapshot AND s.state = 0
    AND NOT EXISTS (SELECT 1 FROM tape_files t WHERE t.content_id = s.content_id AND t.tape_id = @tape AND t.readable = 1)
    AND NOT EXISTS (SELECT 1 FROM pack_members m CROSS JOIN tape_files t ON t.pack_id = m.pack_id
        WHERE m.content_id = s.content_id AND t.tape_id = @tape AND t.readable = 1)
ON CONFLICT (file_id, snapshot_id) DO UPDATE SET state = 2, content_id = NULL;

-- name: CountSnapshotFiles :one
SELECT CAST(coalesce(sum(state = 0), 0) AS INTEGER) AS files, CAST(coalesce(sum(state = 2), 0) AS INTEGER) AS left_out
FROM snapshot_files WHERE snapshot_id = ?;

-- earlier is what the snapshot before had of the file, or -1. One that was left out there counts
-- as changed, because nobody knows.
-- name: CountSnapshotChanges :one
SELECT CAST(coalesce(sum(state = 0 AND earlier IN (-1, 1)), 0) AS INTEGER) AS new,
    CAST(coalesce(sum(state = 0 AND earlier IN (0, 2)), 0) AS INTEGER) AS changed,
    CAST(coalesce(sum(state = 1), 0) AS INTEGER) AS deleted
FROM (SELECT c.state, coalesce((SELECT p.state FROM snapshot_changes p
        WHERE p.file_id = c.file_id AND p.snapshot_id < c.snapshot_id ORDER BY p.snapshot_id DESC LIMIT 1), -1) AS earlier
    FROM snapshot_changes c WHERE c.snapshot_id = ?);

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

-- How many files of a snapshot a tape lacks, for those on it of which that is not certain: the one
-- that a job has just written, and older ones that lack some. A file can have its old content
-- again, or another one can have it now.
-- name: CountLacking :many
SELECT c.snapshot_id, (SELECT count(*) FROM snapshot_files s WHERE s.snapshot_id = c.snapshot_id AND s.state = 0
    AND NOT EXISTS (SELECT 1 FROM tape_files t WHERE t.content_id = s.content_id AND t.tape_id = c.tape_id AND t.readable = 1)
    AND NOT EXISTS (SELECT 1 FROM pack_members m CROSS JOIN tape_files t ON t.pack_id = m.pack_id
        WHERE m.content_id = s.content_id AND t.tape_id = c.tape_id AND t.readable = 1)) AS lacks
FROM snapshot_copies c WHERE c.tape_id = ? AND (c.lacks > 0 OR c.job_id IS NOT NULL);

-- name: SetLacking :exec
UPDATE snapshot_copies SET lacks = ? WHERE snapshot_id = ? AND tape_id = ?;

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
-- row for each different set of tapes. With an item, only the files of that one. tapes has the
-- number of each tape times 2, plus 1 if what it has counts as a copy. A tape that has it twice is there twice. CROSS JOIN fixes the
-- order, which follows the files and never a tape.
-- name: SumSnapshotBelow :many
WITH RECURSIVE tree (id) AS (
    SELECT CAST(@dir AS INTEGER)
    UNION ALL
    SELECT d.id FROM tree CROSS JOIN dirs d ON d.parent_id = tree.id)
SELECT s.state, CAST(s.tapes AS TEXT) AS tapes, count(*) AS files, CAST(sum(s.size) AS INTEGER) AS bytes
FROM (SELECT c.state, c.size, iif(c.state <> 0, '', coalesce((SELECT group_concat(has.tape, ' ') FROM (
            SELECT t.tape_id * 2 + t.readable AS tape FROM tape_files t WHERE t.content_id = c.content_id AND t.size = c.size
            UNION ALL
            SELECT t.tape_id * 2 + t.readable FROM pack_members m CROSS JOIN tape_files t ON t.pack_id = m.pack_id WHERE m.content_id = c.content_id) has), '')) AS tapes
    FROM tree CROSS JOIN files f ON f.dir_id = tree.id CROSS JOIN snapshot_changes c ON c.file_id = f.id
        AND c.snapshot_id = (SELECT max(x.snapshot_id) FROM snapshot_changes x WHERE x.file_id = f.id AND x.snapshot_id <= @snapshot)
    WHERE c.state <> 1 AND (CAST(@item AS INTEGER) = 0 OR f.item_id = @item)) s
GROUP BY s.state, s.tapes;

-- Some of the files there that were left out of a snapshot.
-- name: ListLeftOutBelow :many
WITH RECURSIVE tree (id) AS (
    SELECT CAST(@dir AS INTEGER)
    UNION ALL
    SELECT d.id FROM tree CROSS JOIN dirs d ON d.parent_id = tree.id)
SELECT f.id FROM tree CROSS JOIN files f ON f.dir_id = tree.id CROSS JOIN snapshot_changes c ON c.file_id = f.id
    AND c.snapshot_id = (SELECT max(x.snapshot_id) FROM snapshot_changes x WHERE x.file_id = f.id AND x.snapshot_id <= @snapshot)
WHERE c.state = 2 AND (CAST(@item AS INTEGER) = 0 OR f.item_id = @item) LIMIT @count;
