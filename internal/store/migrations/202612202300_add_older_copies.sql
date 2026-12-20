-- When new tapes take the place of the old ones of a collection, an old tape can stay as a further
-- copy of its part. docs/product.md, "Old tapes after the replacement", has the rules.

-- The tape that has everything that this one has, and maybe more: other volumes, or files that were
-- added later. NULL for an ordinary copy of a volume, and for every tape that does not count.
ALTER TABLE tapes ADD COLUMN part_of INTEGER REFERENCES tapes (id);
-- written_at of the tape in part_of or replaced_by when this one had the same files as it. If that
-- tape has another time now, files were added that this one does not have. NULL if nobody knows.
ALTER TABLE tapes ADD COLUMN part_at INTEGER;

-- Such a tape can have the same volume and number of a copy as an ordinary one.
DROP INDEX tapes_by_copy;
CREATE UNIQUE INDEX tapes_by_copy ON tapes (volume_id, copy)
    WHERE condition = 'ok' AND replaces IS NULL AND volume_id IS NOT NULL AND moved_by IS NULL AND part_of IS NULL;

-- The note on an old tape that says what has become of it. A tape without a row gets none.
CREATE TABLE tape_marks (
    tape_id INTEGER PRIMARY KEY REFERENCES tapes (id),
    state   TEXT    NOT NULL CHECK (state IN ('waiting', 'later', 'writing', 'done', 'partly')),
    -- What could not be written, if the state is partly: file, or chip and file.
    missing TEXT    NOT NULL DEFAULT '',
    -- The stay in a drive during which nothing more is tried; see drives.Loaded.
    stay    TEXT    NOT NULL DEFAULT '',
    at      INTEGER NOT NULL -- when the state began
) STRICT;
