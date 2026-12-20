-- How far somebody has read a tape back, for the question what a damaged tape still has. Up to
-- this place, in the order of the tape, everything was compared with the catalog since
-- began_at, and what was wrong is in unreadable_files. A check that was cancelled has not
-- reached the end. The row is deleted when something happens to the tape after which its last
-- reading says nothing any more; internal/library decides that.
CREATE TABLE tape_readings (
    tape_id     INTEGER PRIMARY KEY REFERENCES tapes (id) ON DELETE CASCADE,
    began_at    INTEGER NOT NULL, -- Unix seconds: when the check began that has read up to there
    partition   TEXT    NOT NULL,
    start_block INTEGER NOT NULL,
    tape_file   INTEGER NOT NULL  -- several files can have the same place
) STRICT;
