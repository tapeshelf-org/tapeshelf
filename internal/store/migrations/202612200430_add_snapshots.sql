-- The snapshots of the collections of the kind snapshot. What a snapshot has is frozen when its
-- job begins to read, in one transaction. The newest snapshot of a collection can still be in
-- the making, and then it is gone when its job ends without it. So only the rows without a job
-- are snapshots for everybody else.
CREATE TABLE snapshots (
    id            INTEGER PRIMARY KEY, -- in the order of their times
    collection_id INTEGER NOT NULL REFERENCES collections (id) ON DELETE CASCADE,
    job_id        INTEGER,          -- that works on it; NULL when it is on its tape for certain
    taken_at      INTEGER NOT NULL, -- Unix seconds; when the folders were frozen
    -- The rest is set when everything was read back, right before the tape describes itself.
    -- The snapshots on one volume are a chain, and the first one is always a full copy.
    volume_id     INTEGER REFERENCES volumes (id) ON DELETE CASCADE,
    full          INTEGER NOT NULL DEFAULT 0,
    bytes         INTEGER NOT NULL DEFAULT 0, -- written for it
    files         INTEGER NOT NULL DEFAULT 0, -- in the folders at that time, without those left out
    new           INTEGER NOT NULL DEFAULT 0, -- these three compare it with the snapshot before
    changed       INTEGER NOT NULL DEFAULT 0,
    deleted       INTEGER NOT NULL DEFAULT 0,
    left_out      INTEGER NOT NULL DEFAULT 0, -- files that were there and could not be read as they were
    CHECK (job_id IS NOT NULL OR volume_id IS NOT NULL)
) STRICT;

CREATE INDEX snapshots_by_collection ON snapshots (collection_id);
CREATE INDEX snapshots_by_volume ON snapshots (volume_id) WHERE volume_id IS NOT NULL;

-- What a snapshot has of a file, if that is not the same as in the snapshot before. A full copy
-- is no exception: it writes everything again, but these rows only say what has changed.
CREATE TABLE snapshot_changes (
    file_id     INTEGER NOT NULL REFERENCES files (id) ON DELETE CASCADE,
    snapshot_id INTEGER NOT NULL REFERENCES snapshots (id) ON DELETE CASCADE,
    state       INTEGER NOT NULL CHECK (state IN (0, 1, 2)), -- 0 there, 1 deleted, 2 left out
    -- NULL unless the file is there. Until its job has written it, it is also NULL for a file
    -- that nobody has read yet. Size and time say which version that is.
    content_id  INTEGER REFERENCES contents (id) ON DELETE SET NULL,
    size        INTEGER NOT NULL,
    mtime       INTEGER NOT NULL, -- Unix nanoseconds
    PRIMARY KEY (file_id, snapshot_id)
) STRICT, WITHOUT ROWID;

CREATE INDEX snapshot_changes_by_snapshot ON snapshot_changes (snapshot_id);
CREATE INDEX snapshot_changes_by_content ON snapshot_changes (content_id) WHERE content_id IS NOT NULL;

-- Every file that a snapshot knows, as it was then: the newest row up to that snapshot. Ask for
-- one snapshot_id. since is the snapshot of that row.
CREATE VIEW snapshot_files AS
SELECT s.id AS snapshot_id, c.file_id, c.snapshot_id AS since, c.state, c.content_id, c.size, c.mtime
FROM snapshots s CROSS JOIN dirs d ON d.collection_id = s.collection_id CROSS JOIN files f ON f.dir_id = d.id
    CROSS JOIN snapshot_changes c ON c.file_id = f.id
        AND c.snapshot_id = (SELECT max(x.snapshot_id) FROM snapshot_changes x WHERE x.file_id = f.id AND x.snapshot_id <= s.id);
