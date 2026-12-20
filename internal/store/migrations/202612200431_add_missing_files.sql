-- What the volume of a tape should have and the tape does not, because it was rebuilt without some
-- files: they were only on a tape that was away, or nowhere any more. tape_file and offset say
-- what is missing by the entry that an older tape of the volume has, as in unreadable_files. So
-- the catalog still knows the content, and where else it is.
--
-- While a job rebuilds the volume of a tape, its list of what that tape cannot give is here too,
-- with own = 1. It can be a million files, and too long for the checkpoint. A job that ends
-- without a new tape removes these rows.
CREATE TABLE missing_files (
    tape_id   INTEGER NOT NULL REFERENCES tapes (id) ON DELETE CASCADE,
    tape_file INTEGER NOT NULL REFERENCES tape_files (id) ON DELETE CASCADE,
    offset    INTEGER NOT NULL,           -- in the pack, or 0 for a file of its own
    own       INTEGER NOT NULL DEFAULT 0, -- 1 if tape_file is on tape_id itself
    -- What the job has of it: 0 nothing, 1 the file waits in the staging folder for the others of
    -- its pack, 2 it is in the staging folder as it goes on the new tape.
    state     INTEGER NOT NULL DEFAULT 0 CHECK (state BETWEEN 0 AND 2),
    PRIMARY KEY (tape_id, tape_file, offset)
) STRICT, WITHOUT ROWID;

CREATE INDEX missing_files_by_file ON missing_files (tape_file);
CREATE INDEX missing_files_for_good ON missing_files (tape_id) WHERE own = 0;
