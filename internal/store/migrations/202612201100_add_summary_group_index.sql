-- The versions of one thing, for the panel of an entry. Most entries have no group.
CREATE INDEX summary_entries_by_group ON summary_entries (collection_id, run, group_key) WHERE group_key <> '';
