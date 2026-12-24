-- The name that something has on its tape. Until now only the tape itself knew it, so whoever described
-- a tape had to have it in the drive. But the last tape of a chain of snapshots says where the
-- files are that only the tapes before it have, and these are not in the drive then.
--
-- NULL means that nobody has noted it, as for everything from before this migration and for copies of
-- tapes. '' means that the name is the path of file_id, which is so for nearly every file that is not in a
-- pack. A chain with a tape of which a name is not known does not go on on another tape.
ALTER TABLE tape_files ADD COLUMN name TEXT;

CREATE INDEX tape_files_without_name ON tape_files (tape_id) WHERE name IS NULL;
