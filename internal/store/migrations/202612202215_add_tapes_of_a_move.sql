-- A collection can be copied from its old tapes onto tapes of a newer generation. docs/product.md,
-- "Moving a collection to new tapes", has the rules.

-- The job that makes the tape for that, as long as the tape has not taken the place of the old ones.
-- Until then nothing on it counts, also what was read back.
ALTER TABLE tapes ADD COLUMN moved_by INTEGER;
CREATE INDEX tapes_moved ON tapes (id) WHERE moved_by IS NOT NULL;
-- Next to the tape that counts, there can be the one that is going to take its place.
DROP INDEX tapes_by_copy;
CREATE UNIQUE INDEX tapes_by_copy ON tapes (volume_id, copy)
    WHERE condition = 'ok' AND replaces IS NULL AND volume_id IS NOT NULL AND moved_by IS NULL;
CREATE UNIQUE INDEX tapes_by_move ON tapes (volume_id, copy) WHERE condition = 'ok' AND moved_by IS NOT NULL;
-- A tape can take the place of several volumes: from this one to its own. NULL for all others.
ALTER TABLE tapes ADD COLUMN first_volume INTEGER;
