-- How a snapshot differs from the one before, one row for each file that does. This is the only
-- place that says what counts as new, changed or deleted. All counts, lists and restores use it, so
-- they agree. Ask for one snapshot_id.
--
--   1 new       it is there, and was not there before
--   2 changed   it is there with another content. One that the snapshot before could not read
--               counts too, because nobody knows
--   3 deleted   it was there, or somebody could not read it, and it is gone
--   4 left out  it is there and could not be read, also if it was left out before
--
-- A file that was moved is deleted at one path and new at the other one. was is the state in the
-- snapshot before, or NULL if that did not know the file, and was_size its size there.
CREATE VIEW snapshot_differences AS
SELECT c.snapshot_id, c.file_id, c.state, c.size, p.state AS was, p.size AS was_size,
    CASE c.state WHEN 1 THEN 3 WHEN 2 THEN 4 ELSE iif(coalesce(p.state, 1) = 1, 1, 2) END AS kind
FROM snapshot_changes c LEFT JOIN snapshot_changes p ON p.file_id = c.file_id
    AND p.snapshot_id = (SELECT max(x.snapshot_id) FROM snapshot_changes x WHERE x.file_id = c.file_id AND x.snapshot_id < c.snapshot_id);

-- The sums of these rows for each directory with everything below it, set together with the
-- numbers of the snapshot. So nobody has to look at each file to say what a directory had, or where
-- the deleted files are. A directory without a difference has no row.
CREATE TABLE snapshot_folders (
    dir_id        INTEGER NOT NULL REFERENCES dirs (id) ON DELETE CASCADE,
    snapshot_id   INTEGER NOT NULL REFERENCES snapshots (id) ON DELETE CASCADE,
    -- How many more files the snapshot has than the one before, so this can be negative. The sum
    -- up to a snapshot is what it has.
    files         INTEGER NOT NULL,
    bytes         INTEGER NOT NULL,
    new           INTEGER NOT NULL,
    new_bytes     INTEGER NOT NULL,
    changed       INTEGER NOT NULL,
    changed_bytes INTEGER NOT NULL, -- that they have now
    was_bytes     INTEGER NOT NULL, -- that the changed ones had before
    deleted       INTEGER NOT NULL,
    deleted_bytes INTEGER NOT NULL,
    left_out      INTEGER NOT NULL,
    PRIMARY KEY (dir_id, snapshot_id)
) STRICT, WITHOUT ROWID;

CREATE INDEX snapshot_folders_by_snapshot ON snapshot_folders (snapshot_id);

-- The snapshots that are there already. AddSnapshotFolders does the same for one.
WITH RECURSIVE up (dir_id, snapshot_id, files, bytes, new, new_bytes, changed, changed_bytes, was_bytes, deleted, deleted_bytes, left_out) AS (
    SELECT f.dir_id, x.snapshot_id,
        sum((x.state = 0) - (x.was IS 0)), sum(iif(x.state = 0, x.size, 0) - iif(x.was = 0, x.was_size, 0)),
        sum(x.kind = 1), sum(iif(x.kind = 1, x.size, 0)),
        sum(x.kind = 2), sum(iif(x.kind = 2, x.size, 0)), sum(iif(x.kind = 2 AND x.was = 0, x.was_size, 0)),
        sum(x.kind = 3), sum(iif(x.kind = 3 AND x.was = 0, x.was_size, 0)), sum(x.kind = 4)
    FROM snapshots s CROSS JOIN snapshot_differences x ON x.snapshot_id = s.id CROSS JOIN files f ON f.id = x.file_id
    WHERE s.volume_id IS NOT NULL GROUP BY f.dir_id, x.snapshot_id
    UNION ALL
    SELECT d.parent_id, up.snapshot_id, up.files, up.bytes, up.new, up.new_bytes, up.changed, up.changed_bytes, up.was_bytes, up.deleted, up.deleted_bytes, up.left_out
    FROM up CROSS JOIN dirs d ON d.id = up.dir_id WHERE d.parent_id IS NOT NULL)
INSERT INTO snapshot_folders (dir_id, snapshot_id, files, bytes, new, new_bytes, changed, changed_bytes, was_bytes, deleted, deleted_bytes, left_out)
SELECT dir_id, snapshot_id, sum(files), sum(bytes), sum(new), sum(new_bytes), sum(changed), sum(changed_bytes), sum(was_bytes),
    sum(deleted), sum(deleted_bytes), sum(left_out)
FROM up GROUP BY dir_id, snapshot_id;
