-- Everything that the application does for longer than a moment. The package job
-- explains the states and who changes them.
CREATE TABLE jobs (
    -- Never reused, because a client may still know the id of a removed job.
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    kind        TEXT    NOT NULL,
    title       TEXT    NOT NULL,
    collection  TEXT    NOT NULL, -- slug, or ''
    tapes       TEXT    NOT NULL, -- JSON list of tape numbers
    params      TEXT    NOT NULL, -- JSON, as in the request
    checkpoint  TEXT,             -- JSON of the kind: how far the job is
    added_by    TEXT    NOT NULL, -- '' when tapeshelf added it
    automatic   INTEGER NOT NULL,

    state       TEXT    NOT NULL,
    wait        TEXT,             -- JSON, only in the state waiting
    rank        INTEGER NOT NULL, -- order of the queue, lowest first
    access      TEXT    NOT NULL, -- what it does with its tapes: read, new or append
    only_drive  TEXT    NOT NULL, -- serial number, or '' for any drive
    drive       TEXT    NOT NULL DEFAULT '', -- where it runs or ran last
    -- 1 while no other job may use the drive, also when this one waits.
    holds_drive INTEGER NOT NULL DEFAULT 0,
    -- 1 from the start of a step until it has returned. Still set later, the kind
    -- must first find out what the step did.
    interrupted INTEGER NOT NULL DEFAULT 0,
    cancelling  INTEGER NOT NULL DEFAULT 0, -- 1 once the user asked a running job to end
    cleanup     INTEGER NOT NULL DEFAULT 0, -- 1 after the end until the kind has cleaned up
    problem     INTEGER,

    done_bytes  INTEGER NOT NULL DEFAULT 0,
    done_files  INTEGER NOT NULL DEFAULT 0,
    total_bytes INTEGER NOT NULL DEFAULT 0,
    total_files INTEGER NOT NULL DEFAULT 0,

    -- Unix seconds.
    created_at   INTEGER NOT NULL,
    scheduled_at INTEGER,
    started_at   INTEGER,
    finished_at  INTEGER -- NULL exactly while the job is not done, cancelled or failed
) STRICT;

-- One drive never has two jobs, whatever the code does.
CREATE UNIQUE INDEX jobs_by_held_drive ON jobs (drive) WHERE holds_drive = 1;
CREATE INDEX jobs_unfinished ON jobs (rank) WHERE finished_at IS NULL;
CREATE INDEX jobs_finished ON jobs (finished_at, id) WHERE finished_at IS NOT NULL;
CREATE INDEX jobs_to_clean_up ON jobs (id) WHERE cleanup = 1;

-- The current step of a job is the first one that is not done.
CREATE TABLE job_steps (
    job         INTEGER NOT NULL REFERENCES jobs (id) ON DELETE CASCADE,
    n           INTEGER NOT NULL, -- from 1
    name        TEXT    NOT NULL,
    state       TEXT    NOT NULL,
    detail      TEXT    NOT NULL DEFAULT '',
    started_at  INTEGER,
    finished_at INTEGER,
    PRIMARY KEY (job, n)
) STRICT, WITHOUT ROWID;

-- The newest lines of each job, for the user.
CREATE TABLE job_log (
    job  INTEGER NOT NULL REFERENCES jobs (id) ON DELETE CASCADE,
    n    INTEGER NOT NULL,
    at   INTEGER NOT NULL, -- Unix seconds
    text TEXT    NOT NULL,
    PRIMARY KEY (job, n)
) STRICT, WITHOUT ROWID;
