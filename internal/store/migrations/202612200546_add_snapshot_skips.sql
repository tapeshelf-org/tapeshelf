-- The last turn of a collection of snapshots that has passed without one, because the user has
-- removed or cancelled the job, or because it has failed. The next one is counted from here, so
-- that it neither comes back at once nor stays away for good. A turn that the user has removed
-- before its time can be in the future.
CREATE TABLE snapshot_skips (
    collection_id INTEGER PRIMARY KEY REFERENCES collections (id) ON DELETE CASCADE,
    skipped_at    INTEGER NOT NULL -- Unix seconds
) STRICT;
