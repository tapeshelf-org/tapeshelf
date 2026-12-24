-- How many of the files that a snapshot needs from an earlier tape of its chain cannot be read there
-- any more, as the last check of that tape has found. files stays what it was, so nothing is lost if a
-- later check can read them after all. A file that a newer tape of the chain has too is not among them. It
-- stays 0 for the tape that has the snapshot: such a tape is suspect itself.
ALTER TABLE snapshot_needs ADD COLUMN unreadable INTEGER NOT NULL DEFAULT 0;
