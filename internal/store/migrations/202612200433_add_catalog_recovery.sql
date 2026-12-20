-- The recovery of the catalog from the tapes. Only the package recovery uses these two
-- tables, and its package comment explains them.

-- How far this instance is, in one row. Without it, nobody has thought about a recovery.
CREATE TABLE recovery_state (
    id    INTEGER PRIMARY KEY CHECK (id = 1),
    -- recovered: everything here came from the tapes, and the setup has not ended since.
    -- fresh: somebody wants an empty catalog, although there may be tapes.
    state TEXT    NOT NULL CHECK (state IN ('recovered', 'fresh')),
    -- From which tapes the catalog was made, as a hash. So after a power cut it is certain
    -- whether this is already the catalog that was prepared.
    made_of TEXT  NOT NULL DEFAULT ''
) STRICT;

-- The tapes that can have files of which the catalog does not know, because nobody has read
-- them when it was recovered. Nothing is written to them until then.
CREATE TABLE recovery_tapes (
    volume_uuid TEXT    PRIMARY KEY,
    state       TEXT    NOT NULL CHECK (state IN ('skipped', 'damaged')),
    since       INTEGER NOT NULL -- Unix seconds; what was written later is missing
) STRICT, WITHOUT ROWID;
