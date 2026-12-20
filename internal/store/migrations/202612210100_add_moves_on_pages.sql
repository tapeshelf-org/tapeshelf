-- What the page about the move of a collection to new tapes needs. docs/product.md, "Moving a
-- collection to new tapes", has the rules.

-- When a tape that a move has made took the place of the old ones. NULL for every other tape, and for
-- one that a recovery of the catalog has put there, because nobody knows when that was.
ALTER TABLE tapes ADD COLUMN in_place_at INTEGER;

-- The newest job of a kind for a collection, in a history that grows for years.
CREATE INDEX jobs_by_collection ON jobs (collection, kind, id);
