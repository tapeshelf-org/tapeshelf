-- A buffer is filled with parts of a large file, so the size of the largest one says nothing.
ALTER TABLE job_flows DROP COLUMN largest;
