-- What the package scan remembers from one scan to the next.

-- What came of a scan, as a JSON object of the package scan. NULL while it runs,
-- and for ever if the process stopped.
ALTER TABLE scans ADD COLUMN result TEXT;

-- The files that nobody has read yet. Almost empty, except after the first scan.
CREATE INDEX files_unread ON files (dir_id) WHERE content_id IS NULL AND nas = 0;

-- What was mounted where when the files of the catalog were last seen. If something
-- else is there, the share is probably gone, and its files are not deleted.
CREATE TABLE scanned_mounts (
    path     TEXT PRIMARY KEY, -- below TAPESHELF_STORAGE_DIR, '' for itself
    identity TEXT NOT NULL
) STRICT, WITHOUT ROWID;

-- What lies in the folders near the top of TAPESHELF_STORAGE_DIR, whether they
-- belong to a collection or not. There is nothing about a single file, so that a
-- folder that nobody archives costs one row and not one for each file.
CREATE TABLE folder_stats (
    parent  TEXT    NOT NULL, -- the path of the folder above
    name    TEXT    NOT NULL, -- '' with the parent '' is TAPESHELF_STORAGE_DIR itself
    scan_id INTEGER NOT NULL REFERENCES scans (id),
    files   INTEGER NOT NULL, -- with everything below
    bytes   INTEGER NOT NULL,
    details TEXT    NOT NULL, -- ages, sizes and kinds of the files as JSON, see catalog.FolderStats
    PRIMARY KEY (parent, name)
) STRICT, WITHOUT ROWID;
