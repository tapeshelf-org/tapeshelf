-- JSON list of the tapes that the job uses in its present step, for a kind that does not count its
-- tapes. NULL means that nobody has said it, and then all of the column tapes count.
ALTER TABLE jobs ADD COLUMN present_tapes TEXT;
