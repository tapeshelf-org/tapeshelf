-- What a job puts on a tape and has not recorded yet. A row is there before the sync that its files
-- wait for, and goes in the transaction that records them. So after an interruption, the job knows
-- what the files on the tape are that the catalog does not know.
CREATE TABLE announced_files (
    id    INTEGER PRIMARY KEY,
    job   INTEGER NOT NULL REFERENCES jobs (id) ON DELETE CASCADE,
    tape  INTEGER NOT NULL, -- the id in tapes
    files TEXT NOT NULL -- JSON, as many files as one transaction records
) STRICT;

CREATE INDEX announced_files_by_job ON announced_files (job, id);
