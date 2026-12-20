-- What the last check of a tape could not read, or not as it was written. Usually there is
-- nothing here: a file that was read right needs no row, also not for the time of the check,
-- because tapes.checked_at holds for the whole tape.
--
-- tape_files.readable is 0 for everything that has a row here, and that alone decides what
-- counts. For a pack it is the whole pack, because that is one file on the tape. So this table
-- says only which of its files cannot be read, and that a tape which is found again does not
-- make them count again.
CREATE TABLE unreadable_files (
    tape_file INTEGER NOT NULL REFERENCES tape_files (id) ON DELETE CASCADE,
    offset    INTEGER NOT NULL, -- in the pack, or 0 for a file of its own
    tape_id   INTEGER NOT NULL, -- that of tape_file
    PRIMARY KEY (tape_file, offset)
) STRICT, WITHOUT ROWID;

CREATE INDEX unreadable_files_by_tape ON unreadable_files (tape_id);
