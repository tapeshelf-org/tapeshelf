-- What waits for an answer of the user, and what came of it. The package problem explains
-- it. A problem is never deleted, so that an old page cannot answer another one.
CREATE TABLE problems (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    kind        TEXT    NOT NULL,
    -- The job that waits or has stopped because of it. NULL for one without a job, such as
    -- a drive that asks for cleaning. While the problem is open, jobs.problem leads back.
    job         INTEGER REFERENCES jobs (id) ON DELETE CASCADE,
    tape        TEXT    NOT NULL, -- number of the tape that it is about, or ''
    drive       TEXT    NOT NULL, -- serial number, or ''
    facts       TEXT    NOT NULL, -- JSON object; each kind has its own
    -- Unix seconds.
    opened_at   INTEGER NOT NULL,
    resolved_at INTEGER, -- NULL while it is open
    -- The answer of the user. '' if the problem went away without one, or is open.
    action      TEXT    NOT NULL DEFAULT ''
) STRICT;

CREATE INDEX problems_open ON problems (opened_at, id) WHERE resolved_at IS NULL;
CREATE INDEX problems_by_job ON problems (job) WHERE job IS NOT NULL;

-- When tapeshelf began to erase the cartridge on which this tape was. With it, the
-- cartridge counts as a blank tape again, so this happens once.
ALTER TABLE tapes ADD COLUMN erased_at INTEGER; -- Unix seconds
