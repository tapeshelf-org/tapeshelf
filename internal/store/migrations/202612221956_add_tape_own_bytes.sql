-- How many bytes the files have with which a tape describes itself, in /_tapeshelf/: the manifest,
-- the copy of the catalog, the previews. NULL for a tape that was written before there was this
-- column, until a job or a check has the tape in a drive.
ALTER TABLE tapes ADD COLUMN own_bytes INTEGER;
