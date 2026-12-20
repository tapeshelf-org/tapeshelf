-- The place that somebody has chosen for this one copy, as the id of a place. '' means the one
-- that the collection has for such a copy.
ALTER TABLE tapes ADD COLUMN kept_at TEXT NOT NULL DEFAULT '';

-- The copies for which no job is added by itself, because the last one did not make them. A job
-- that is added by hand ends this, and so does a change of the collection. After a job that has
-- failed, a check of a tape of the volume that finds nothing wrong ends it too.
CREATE TABLE copy_holds (
    volume_id INTEGER NOT NULL REFERENCES volumes (id) ON DELETE CASCADE,
    copy      INTEGER NOT NULL CHECK (copy BETWEEN 1 AND 3),
    job       INTEGER NOT NULL, -- it can be gone
    reason    TEXT    NOT NULL CHECK (reason IN ('cancelled', 'failed')),
    PRIMARY KEY (volume_id, copy)
) STRICT;

CREATE TRIGGER copy_holds_end AFTER UPDATE OF state, settings, copies ON collections
WHEN NEW.state <> OLD.state OR NEW.settings <> OLD.settings OR NEW.copies <> OLD.copies BEGIN
    DELETE FROM copy_holds WHERE volume_id IN (SELECT id FROM volumes WHERE collection_id = NEW.id);
END;
