-- What the drive says about its health, with NULL for what it does not say. 0 would look
-- like a measured number, and until now it meant both.
ALTER TABLE drives ADD COLUMN hours_told INTEGER;
ALTER TABLE drives ADD COLUMN loads_told INTEGER;
UPDATE drives SET hours_told = nullif(power_on_hours, 0), loads_told = nullif(loads, 0);
ALTER TABLE drives DROP COLUMN power_on_hours;
ALTER TABLE drives DROP COLUMN loads;
ALTER TABLE drives RENAME COLUMN hours_told TO power_on_hours;
ALTER TABLE drives RENAME COLUMN loads_told TO loads;
-- tape_alerts is the JSON null if the drive does not say which flags are active. An empty
-- list meant that, too. The next answer of the drive says which of them is true.
UPDATE drives SET tape_alerts = 'null' WHERE tape_alerts = '[]';

-- How well a drive has read, for each time that a job had a tape mounted in it. Nothing is
-- known from before the first row.
CREATE TABLE drive_reads (
    id        INTEGER PRIMARY KEY,
    drive     TEXT    NOT NULL REFERENCES drives (serial) ON DELETE CASCADE,
    job       INTEGER NOT NULL, -- which can be deleted by now
    at        INTEGER NOT NULL, -- Unix seconds, when the job gave the drive back
    corrected INTEGER,          -- read errors that the drive corrected; NULL if it does not count
    failed    INTEGER NOT NULL  -- files that were not read, or came back wrong
) STRICT;
CREATE INDEX drive_reads_by_time ON drive_reads (drive, at, corrected, failed);

-- Which drive has written files to which volume. A volume can have several. It can also be
-- one that is not in the library, such as the test data of a drive test.
CREATE TABLE drive_writes (
    drive       TEXT NOT NULL REFERENCES drives (serial) ON DELETE CASCADE,
    volume_uuid TEXT NOT NULL,
    PRIMARY KEY (drive, volume_uuid)
) STRICT, WITHOUT ROWID;

-- The jobs know which drive has written the tapes that exist already.
INSERT INTO drive_writes (drive, volume_uuid)
SELECT DISTINCT jobs.drive, tapes.volume_uuid
FROM jobs, json_each(jobs.tapes) AS written
JOIN tapes ON tapes.prefix || printf('%0*d', tapes.digits, tapes.number) = written.value
WHERE jobs.kind = 'write' AND tapes.written_at IS NOT NULL AND jobs.drive IN (SELECT serial FROM drives);
