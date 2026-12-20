-- What was in a drive when tapeshelf looked the last time, and whether a job has worked with that
-- tape since it was inserted. So the next job does not call it a wrong one, also after a restart.
-- Without a row, as after an update from a version without this table, nobody knows.
--
-- The package tape/drives owns this table.
CREATE TABLE drive_tapes (
    drive     TEXT    NOT NULL PRIMARY KEY, -- serial number
    cartridge TEXT,             -- serial number of the tape, or ''. NULL means that the drive was empty
    volume    TEXT,             -- UUID of the volume, or ''. NULL while a job formats or erases the tape
    used      INTEGER NOT NULL CHECK (used IN (0, 1))
) STRICT, WITHOUT ROWID;
