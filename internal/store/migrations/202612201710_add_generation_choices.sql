-- What somebody has chosen for the move to a newer generation of tapes. "Drive changes and
-- migration" in docs/product.md has the rules.

-- 1 means that the tape gets nothing new any more, although a drive could still add to it. It stays
-- open until the next volume of its collection, or of its chain, has begun. So the choice can be taken back
-- until then.
ALTER TABLE tapes ADD COLUMN leaving INTEGER NOT NULL DEFAULT 0;

-- The generation of tapes on which the next volume begins with whatever waits, or 0 if enough has
-- to wait for it. It is 0 again when the volume has begun.
ALTER TABLE collections ADD COLUMN start_on INTEGER NOT NULL DEFAULT 0;

-- The generation of the last plan that was applied, and when. The choices themselves are in the two
-- columns above and in the roles of the drives.
CREATE TABLE generation_plan (
    id         INTEGER PRIMARY KEY CHECK (id = 1),
    generation INTEGER NOT NULL,
    applied_at INTEGER NOT NULL -- Unix seconds
) STRICT;
