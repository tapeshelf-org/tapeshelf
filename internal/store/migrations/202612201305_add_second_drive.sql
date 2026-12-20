-- Two drives can work at the same time. docs/product.md, "Two drives", has the rules.

-- JSON list of the tapes that the job can go on with: for a job that reads, any of them will do,
-- and one that writes needs the last one. NULL means those of the column tapes.
ALTER TABLE jobs ADD COLUMN next_tapes TEXT;
-- The role that the drive had when it got the job, because a new role counts for the next job only.
ALTER TABLE jobs ADD COLUMN drive_role TEXT NOT NULL DEFAULT '';

-- 1 once the user does not want to be asked about a drive that gets no jobs.
ALTER TABLE drives ADD COLUMN dismissed INTEGER NOT NULL DEFAULT 0;
