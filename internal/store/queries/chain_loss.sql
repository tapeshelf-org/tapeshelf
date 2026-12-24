-- What a chain of snapshots loses with one of its tapes; see internal/catalog/chain_loss.go. Two of
-- the queries return files by runs: the content of a file is as it was from the snapshot first_in on, up
-- to the one before gone_in, or to the newest one if that is 0. There are few different runs, so
-- the caller can count for each snapshot without another look at the files.

-- From which tapes the files of the complete snapshots are read. There is always a row for the tape itself.
-- name: ListNeedsOfAll :many
SELECT n.snapshot_id, n.tape_id, n.needs, n.files, n.unreadable
FROM snapshot_needs n JOIN snapshots s ON s.id = n.snapshot_id WHERE s.job_id IS NULL
ORDER BY n.snapshot_id, n.tape_id, n.needs;

-- The snapshots on other tapes that need one.
-- name: ListNeedingTape :many
SELECT snapshot_id, tape_id FROM snapshot_needs WHERE needs = @tape AND tape_id <> @tape;

-- name: SetUnreadableNeeds :exec
UPDATE snapshot_needs SET unreadable = min(files, CAST(@unreadable AS INTEGER)) WHERE snapshot_id = @snapshot AND tape_id = @tape AND needs = @needs;

-- What the snapshots of a collection up to one have and no tape of a chain, if one of its tapes does not count.
-- elsewhere says whether a tape outside of the chain that counts has it. It goes through everything
-- that the snapshots have ever added, once. CROSS JOIN keeps it on the files, as in SumSnapshotBelow.
-- name: SumMissingInChain :many
SELECT first_in, CAST(gone_in AS INTEGER) AS gone_in, CAST(elsewhere AS INTEGER) AS elsewhere, count(*) AS files, CAST(sum(size) AS INTEGER) AS bytes
FROM (SELECT c.snapshot_id AS first_in, c.size,
        coalesce((SELECT min(x.snapshot_id) FROM snapshot_changes x WHERE x.file_id = c.file_id AND x.snapshot_id > c.snapshot_id), 0) AS gone_in,
        EXISTS (SELECT 1 FROM tape_files t WHERE t.content_id = c.content_id AND t.size = c.size AND t.readable = 1
                AND +t.tape_id NOT IN (SELECT tapes.id FROM tapes WHERE tapes.chain = @chain))
            OR EXISTS (SELECT 1 FROM pack_members m CROSS JOIN tape_files t ON t.pack_id = m.pack_id WHERE m.content_id = c.content_id AND t.readable = 1
                AND +t.tape_id NOT IN (SELECT tapes.id FROM tapes WHERE tapes.chain = @chain)) AS elsewhere
    FROM snapshots s CROSS JOIN snapshot_changes c ON c.snapshot_id = s.id
    WHERE s.collection_id = @collection AND s.id <= @last AND c.state = 0
        AND NOT EXISTS (SELECT 1 FROM tape_files t WHERE t.content_id = c.content_id AND t.readable = 1
            AND +t.tape_id IN (SELECT tapes.id FROM tapes WHERE tapes.chain = @chain AND tapes.id <> @without))
        AND NOT EXISTS (SELECT 1 FROM pack_members m CROSS JOIN tape_files t ON t.pack_id = m.pack_id WHERE m.content_id = c.content_id AND t.readable = 1
            AND +t.tape_id IN (SELECT tapes.id FROM tapes WHERE tapes.chain = @chain AND tapes.id <> @without)))
GROUP BY first_in, gone_in, elsewhere;

-- The files of snapshots that a check could not read on a tape, unless the tape or a newer one of its
-- chain has the same content once more. It does not matter whether the tapes count, so that the answer
-- still holds when they do again.
-- name: SumUnreadableInSnapshots :many
WITH bad (content) AS (
    SELECT t.content_id FROM unreadable_files u CROSS JOIN tape_files t ON t.id = u.tape_file WHERE u.tape_id = @tape AND t.content_id IS NOT NULL
    UNION
    SELECT m.content_id FROM unreadable_files u CROSS JOIN tape_files t ON t.id = u.tape_file CROSS JOIN pack_members m ON m.pack_id = t.pack_id WHERE u.tape_id = @tape),
newer (id) AS (
    SELECT o.id FROM tapes o JOIN volumes v ON v.id = o.volume_id
    WHERE o.chain = (SELECT x.chain FROM tapes x WHERE x.id = @tape)
        AND v.number >= (SELECT w.number FROM tapes x JOIN volumes w ON w.id = x.volume_id WHERE x.id = @tape))
SELECT first_in, CAST(gone_in AS INTEGER) AS gone_in, count(*) AS files
FROM (SELECT c.snapshot_id AS first_in,
        coalesce((SELECT min(x.snapshot_id) FROM snapshot_changes x WHERE x.file_id = c.file_id AND x.snapshot_id > c.snapshot_id), 0) AS gone_in
    FROM bad CROSS JOIN snapshot_changes c ON c.content_id = bad.content
    WHERE c.state = 0
        AND NOT EXISTS (SELECT 1 FROM tape_files t WHERE t.content_id = c.content_id AND t.verified_at IS NOT NULL
            AND +t.tape_id IN (SELECT newer.id FROM newer) AND NOT EXISTS (SELECT 1 FROM unreadable_files u WHERE u.tape_file = t.id))
        AND NOT EXISTS (SELECT 1 FROM pack_members m CROSS JOIN tape_files t ON t.pack_id = m.pack_id WHERE m.content_id = c.content_id AND t.verified_at IS NOT NULL
            AND +t.tape_id IN (SELECT newer.id FROM newer) AND NOT EXISTS (SELECT 1 FROM unreadable_files u WHERE u.tape_file = t.id)))
GROUP BY first_in, gone_in;
