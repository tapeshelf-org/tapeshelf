-- The items that a job writes. Until it begins with the first one, the list is what it would
-- write as far as anybody knows, and only lists of files read it. It is gone when the job ends.
CREATE TABLE job_items (
    job  INTEGER NOT NULL REFERENCES jobs (id) ON DELETE CASCADE,
    n    INTEGER NOT NULL, -- from 1, the order on the tape
    -- In items. It is no foreign key, because a scan may delete an item that has no files
    -- any more. Its number can be used again, so look at the collection of the item.
    item INTEGER NOT NULL,
    PRIMARY KEY (job, n)
) STRICT, WITHOUT ROWID;

CREATE INDEX job_items_by_item ON job_items (item);

-- 1 from the moment when the job has begun with its items. A later choice of the user or
-- another scan does not change the list any more.
ALTER TABLE jobs ADD COLUMN items_fixed INTEGER NOT NULL DEFAULT 0;
