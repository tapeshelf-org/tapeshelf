-- A replaced tape that was marked as damaged when another one took its place. If somebody keeps it, it is damaged
-- again, and not a tape that counts. It is 0 for every tape that is not replaced.
ALTER TABLE tapes ADD COLUMN was_damaged INTEGER NOT NULL DEFAULT 0;

-- What older entries say is less. A move and a recovery of the catalog made a damaged tape suspect, but one that
-- counted and had failed its check was suspect too. A rebuild, which leaves no note for the tape, kept nothing that
-- tells a damaged tape from a lost one. All of these are damaged now, and a check without an error ends that. Only a
-- tape that a move or a recovery replaced and that is not suspect was certainly not marked.
UPDATE tapes SET was_damaged = 1
WHERE condition = 'replaced' AND (suspect_at IS NOT NULL OR id NOT IN (SELECT tape_id FROM tape_marks));
