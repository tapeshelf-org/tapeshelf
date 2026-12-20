-- How steadily each source has fed the tape in a job that writes one. pipeline.Flow explains the
-- numbers. They add up while the job runs, also over a restart.
CREATE TABLE job_flows (
    job        INTEGER NOT NULL REFERENCES jobs (id) ON DELETE CASCADE,
    source     TEXT    NOT NULL, -- path of a mount, such as /storage/movies, or the staging folder
    at         INTEGER NOT NULL, -- Unix seconds of the last change
    generation INTEGER NOT NULL, -- of the last tape, and its capacity in bytes
    capacity   INTEGER NOT NULL,
    disk       TEXT    NOT NULL, -- what the staging folder was on

    bytes      INTEGER NOT NULL, -- on the tape
    staged     INTEGER NOT NULL, -- of them through the staging folder
    refused    INTEGER NOT NULL, -- of them not, although the source is slow
    obstacle   TEXT    NOT NULL, -- why, or ''
    largest    INTEGER NOT NULL, -- file
    took       INTEGER NOT NULL, -- milliseconds, like all times below
    stops      INTEGER NOT NULL, -- for lack of data
    idle       INTEGER NOT NULL,
    refills    INTEGER NOT NULL, -- of the staging folder
    cramped    INTEGER NOT NULL, -- of them because its disk was full
    filling    INTEGER NOT NULL,
    read       INTEGER NOT NULL, -- bytes from the source, and how long that took
    read_time  INTEGER NOT NULL,
    spooled    INTEGER NOT NULL, -- bytes from the staging folder, and how long that took
    spool_time INTEGER NOT NULL,
    PRIMARY KEY (job, source)
) STRICT, WITHOUT ROWID;
CREATE INDEX job_flows_by_time ON job_flows (at);

-- What the user has said about a buffer for a source, so that nobody asks again and again.
CREATE TABLE buffer_answers (
    source TEXT    NOT NULL PRIMARY KEY,
    answer TEXT    NOT NULL CHECK (answer IN ('not_now', 'never')),
    at     INTEGER NOT NULL -- Unix seconds
) STRICT, WITHOUT ROWID;
