-- How fast a step of a job was, for the history. The type job.Step says what the
-- number contains.
ALTER TABLE job_steps ADD COLUMN rate INTEGER NOT NULL DEFAULT 0; -- bytes per second; 0 if nothing was measured
