-- Since when the owner has agreed that jobs add to a tape although it has files that exist nowhere else. NULL means
-- that nobody has, also for every tape from before this migration, so the next job that would add to such a tape
-- asks. It is never taken back. A cartridge that is erased becomes another tape, with a row of its own.
ALTER TABLE tapes ADD COLUMN adding_agreed_at INTEGER;
