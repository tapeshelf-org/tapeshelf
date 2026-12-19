-- Why no job begins by itself for a collection, although enough waits: the last one was
-- cancelled, has failed or has written nothing, so the next one would most likely do the
-- same, and use up another tape. "When something starts by itself" in docs/product.md has
-- the rules for the user. The package catalog keeps this table, and the package collection
-- has the rules.
CREATE TABLE write_holds (
    collection_id INTEGER PRIMARY KEY REFERENCES collections (id) ON DELETE CASCADE,
    job           INTEGER NOT NULL, -- it can be gone
    reason        TEXT    NOT NULL CHECK (reason IN ('cancelled', 'failed', 'nothing_written')),
    waiting_bytes INTEGER NOT NULL -- what waited in the collection at that time
) STRICT;

-- Whoever changes how a collection is written, or takes it back from later, wants it to be
-- looked at again.
CREATE TRIGGER write_holds_end AFTER UPDATE OF state, settings ON collections
WHEN NEW.state <> OLD.state OR NEW.settings <> OLD.settings BEGIN
    DELETE FROM write_holds WHERE collection_id = NEW.id;
END;
