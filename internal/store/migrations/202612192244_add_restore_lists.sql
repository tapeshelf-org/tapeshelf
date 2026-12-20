-- What a job still has to bring back from the tapes. A collection can have millions of files,
-- so the list is not in the checkpoint. Both tables are empty when no such job is unfinished.

-- The files. A row goes when its file has come back, or when no tape has it any more.
CREATE TABLE restore_files (
    job     INTEGER NOT NULL REFERENCES jobs (id) ON DELETE CASCADE,
    n       INTEGER NOT NULL, -- from 1, in the order of the request
    path    TEXT    NOT NULL, -- where it goes, below the storage folder
    file_id INTEGER NOT NULL, -- in files
    version INTEGER NOT NULL,
    -- Of the content. If the file gets an older content back meanwhile, its versions get
    -- other numbers.
    sha256  BLOB    NOT NULL CHECK (length(sha256) = 32),
    -- JSON lists, or ''. failed has the rows of tape_files from which this file could not be
    -- read. done has what is on the disk already of a file in parts, as pairs of an offset
    -- and the end.
    failed  TEXT    NOT NULL DEFAULT '',
    done    TEXT    NOT NULL DEFAULT '',
    PRIMARY KEY (job, n)
) STRICT, WITHOUT ROWID;

CREATE UNIQUE INDEX restore_files_by_path ON restore_files (job, path);

-- What has to be read for them, in the order of each tape. A file has one row, or one for
-- each part of it.
CREATE TABLE restore_reads (
    job         INTEGER NOT NULL,
    tape_id     INTEGER NOT NULL, -- 0 for an empty file, for which no tape is necessary
    partition   TEXT    NOT NULL,
    start_block INTEGER NOT NULL,
    offset      INTEGER NOT NULL, -- in the pack, or 0
    n           INTEGER NOT NULL,
    tape_file   INTEGER NOT NULL, -- in tape_files
    size        INTEGER NOT NULL, -- of what is read
    PRIMARY KEY (job, tape_id, partition, start_block, offset, n),
    FOREIGN KEY (job, n) REFERENCES restore_files (job, n) ON DELETE CASCADE
) STRICT, WITHOUT ROWID;

CREATE INDEX restore_reads_by_file ON restore_reads (job, n);
