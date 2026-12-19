-- Every drive that was ever connected. The package drives explains it. What is
-- true only now, such as the loaded tape, is not here: the drive says it.
CREATE TABLE drives (
    serial         TEXT    NOT NULL PRIMARY KEY,
    vendor         TEXT    NOT NULL,
    model          TEXT    NOT NULL,
    firmware       TEXT    NOT NULL,
    device         TEXT    NOT NULL, -- where it was attached last, for display only
    generation     INTEGER NOT NULL, -- 5 for LTO-5; 0 when it is not known
    -- 1 for a drive of TAPESHELF_DEV=1. It does not exist for an instance
    -- without that variable.
    simulated      INTEGER NOT NULL,
    role           TEXT,             -- NULL until the user has accepted the drive
    version        INTEGER NOT NULL DEFAULT 1, -- of what the user can change: the role
    -- What the drive said last about its health.
    power_on_hours INTEGER NOT NULL DEFAULT 0,
    loads          INTEGER NOT NULL DEFAULT 0,
    tape_alerts    TEXT    NOT NULL DEFAULT '[]', -- JSON list of flag numbers
    added_at       INTEGER NOT NULL  -- Unix seconds
) STRICT, WITHOUT ROWID;
