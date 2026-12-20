-- The chains of copy 2 and 3 of a collection of snapshots. The first chain is in the table
-- snapshots, and it alone decides what a snapshot has. Another chain gets the same files of the
-- same snapshot from the NAS, later, so it can lack some that have changed in between.

-- How many copies the collection kept when the snapshot was taken. An older one than the choice
-- of a second copy never gets that by itself: the new chain begins with the next snapshot.
ALTER TABLE snapshots ADD COLUMN copies INTEGER NOT NULL DEFAULT 1;

CREATE TABLE snapshot_copies (
    snapshot_id INTEGER NOT NULL REFERENCES snapshots (id) ON DELETE CASCADE,
    tape_id     INTEGER NOT NULL REFERENCES tapes (id) ON DELETE CASCADE,
    job_id      INTEGER,          -- that works on it; NULL when it is on the tape for certain
    full        INTEGER NOT NULL, -- everything was written for it
    bytes       INTEGER NOT NULL, -- that were written
    lacks       INTEGER NOT NULL, -- files of the snapshot that the tape does not have
    PRIMARY KEY (snapshot_id, tape_id)
) STRICT, WITHOUT ROWID;

CREATE INDEX snapshot_copies_by_tape ON snapshot_copies (tape_id);

-- Which snapshots are on which tape, of all chains.
CREATE VIEW snapshot_tapes AS
SELECT snapshots.id AS snapshot_id, tapes.id AS tape_id, snapshots.job_id, snapshots.full, snapshots.bytes, 0 AS lacks
FROM snapshots JOIN tapes ON tapes.volume_id = snapshots.volume_id AND tapes.copy = 1
UNION ALL
SELECT snapshot_id, tape_id, job_id, full, bytes, lacks FROM snapshot_copies;

-- The copies of a snapshot for which no job is added by itself, because the last one did not make
-- them. The next snapshot begins anew. It is like copy_holds, which belong to a volume.
CREATE TABLE snapshot_holds (
    snapshot_id INTEGER NOT NULL REFERENCES snapshots (id) ON DELETE CASCADE,
    copy        INTEGER NOT NULL CHECK (copy BETWEEN 2 AND 3),
    job         INTEGER NOT NULL, -- it can be gone
    reason      TEXT    NOT NULL CHECK (reason IN ('cancelled', 'failed')),
    PRIMARY KEY (snapshot_id, copy)
) STRICT;

CREATE TRIGGER snapshot_holds_end AFTER UPDATE OF state, settings, copies ON collections
WHEN NEW.state <> OLD.state OR NEW.settings <> OLD.settings OR NEW.copies <> OLD.copies BEGIN
    DELETE FROM snapshot_holds WHERE snapshot_id IN (SELECT id FROM snapshots WHERE collection_id = NEW.id);
END;
