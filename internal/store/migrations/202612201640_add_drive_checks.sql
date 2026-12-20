-- What came of reading a few files of a tape in a drive that has not written it. It belongs to the
-- volume, so it is worth nothing any more once the tape has been formatted again.
CREATE TABLE drive_checks (
    drive       TEXT    NOT NULL REFERENCES drives (serial) ON DELETE CASCADE,
    volume_uuid TEXT    NOT NULL,
    checked_at  INTEGER NOT NULL, -- Unix seconds
    files       INTEGER NOT NULL, -- that were tried
    unreadable  INTEGER NOT NULL, -- of them
    readable    INTEGER NOT NULL, -- 0 also if LTFS could not open the tape, so that no file was tried
    PRIMARY KEY (drive, volume_uuid)
) STRICT, WITHOUT ROWID;
