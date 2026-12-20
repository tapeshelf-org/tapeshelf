-- A job can use two drives at once. docs/product.md, "Two drives at work", has the rules.

-- JSON of job.Pair: what the job would do with two drives. NULL for a job that uses one.
ALTER TABLE jobs ADD COLUMN pair TEXT;
-- The drive that only reads for the job, next to the one in the column drive. It is '' without one,
-- and the job never has it without the other one.
ALTER TABLE jobs ADD COLUMN second_drive TEXT NOT NULL DEFAULT '' CHECK (second_drive = '' OR holds_drive = 1 AND second_drive <> drive);
CREATE UNIQUE INDEX jobs_by_second_drive ON jobs (second_drive) WHERE second_drive <> '';
