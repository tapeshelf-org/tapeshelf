-- What has happened, in whole sentences, for scripts and notifications. '' for the questions
-- from before, whose facts say it.
ALTER TABLE problems ADD COLUMN message TEXT NOT NULL DEFAULT '';

-- Since when nobody should rely on this tape before it was checked as a whole, because the
-- drive could not write on it or it had something else than what was written. What was read
-- back still counts. NULL for a tape without doubt. A check that finds nothing wrong ends it.
ALTER TABLE tapes ADD COLUMN suspect_at INTEGER; -- Unix seconds

-- One more reason why no job begins by itself: the user has finished the last one without
-- the files that could not be reached.
DROP TRIGGER write_holds_end;
CREATE TABLE new_write_holds (
    collection_id INTEGER PRIMARY KEY REFERENCES collections (id) ON DELETE CASCADE,
    job           INTEGER NOT NULL, -- it can be gone
    reason        TEXT    NOT NULL CHECK (reason IN ('cancelled', 'failed', 'nothing_written', 'unreachable')),
    waiting_bytes INTEGER NOT NULL -- what waited in the collection at that time
) STRICT;
INSERT INTO new_write_holds SELECT collection_id, job, reason, waiting_bytes FROM write_holds;
DROP TABLE write_holds;
ALTER TABLE new_write_holds RENAME TO write_holds;

CREATE TRIGGER write_holds_end AFTER UPDATE OF state, settings ON collections
WHEN NEW.state <> OLD.state OR NEW.settings <> OLD.settings BEGIN
    DELETE FROM write_holds WHERE collection_id = NEW.id;
END;
