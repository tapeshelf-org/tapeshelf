-- The catalog: every file that was ever seen or archived, and where it is on
-- tape. "Catalog" in AGENTS.md explains the model. A table with one row per
-- file costs five million times its width, so each column and each index has a
-- reason here.
--
-- Names are TEXT but hold the bytes of the file system, which need not be
-- valid UTF-8. They are compared and sorted byte by byte.

CREATE TABLE collections (
    id            INTEGER PRIMARY KEY,
    slug          TEXT    NOT NULL UNIQUE, -- the id in URLs, such as 'retro-games'; never changes
    name          TEXT    NOT NULL,
    kind          TEXT    NOT NULL CHECK (kind IN ('archive', 'snapshot', 'photos')),
    state         TEXT    NOT NULL DEFAULT 'active' CHECK (state IN ('active', 'later', 'stopped')),
    label_name    TEXT    NOT NULL,
    copies        INTEGER NOT NULL DEFAULT 1 CHECK (copies BETWEEN 1 AND 3),
    version       INTEGER NOT NULL DEFAULT 1, -- of what the user can change
    created_at    INTEGER NOT NULL,           -- Unix seconds
    -- Totals, kept by triggers. They do not change the version.
    items         INTEGER NOT NULL DEFAULT 0,
    on_tape_bytes INTEGER NOT NULL DEFAULT 0  -- every archived content once, however many copies it has
) STRICT;

-- The folders that belong to a collection. Files stay in the catalog when their
-- folder leaves the collection, so nothing refers to a folder.
CREATE TABLE folders (
    id                 INTEGER PRIMARY KEY,
    collection_id      INTEGER NOT NULL REFERENCES collections (id) ON DELETE CASCADE,
    path               TEXT    NOT NULL UNIQUE, -- below TAPESHELF_STORAGE_DIR, such as 'games/retro'
    include_subfolders INTEGER NOT NULL DEFAULT 1,
    -- The last scan that went through the whole folder. Every file that is
    -- present was seen by it.
    scan_id            INTEGER REFERENCES scans (id)
) STRICT;

CREATE INDEX folders_by_collection ON folders (collection_id);

CREATE TABLE scans (
    id          INTEGER PRIMARY KEY,
    started_at  INTEGER NOT NULL, -- Unix seconds
    finished_at INTEGER           -- NULL while it runs, and for ever if the process stopped
) STRICT;

-- The directories of each collection as a tree. Its root has no parent and an
-- empty name, and stands for TAPESHELF_STORAGE_DIR. A directory is never renamed
-- or moved here: a new path is a new row, because tapes know the old one.
CREATE TABLE dirs (
    id            INTEGER PRIMARY KEY,
    parent_id     INTEGER REFERENCES dirs (id),
    collection_id INTEGER NOT NULL REFERENCES collections (id),
    name          TEXT    NOT NULL,
    -- Totals of everything below, kept by triggers and total_changes.
    files         INTEGER NOT NULL DEFAULT 0, -- on the NAS
    bytes         INTEGER NOT NULL DEFAULT 0,
    waiting_files INTEGER NOT NULL DEFAULT 0, -- of these, not archived yet
    waiting_bytes INTEGER NOT NULL DEFAULT 0,
    gone_files    INTEGER NOT NULL DEFAULT 0  -- deleted or moved away
) STRICT;

CREATE UNIQUE INDEX dirs_by_name ON dirs (parent_id, name);
CREATE UNIQUE INDEX dirs_roots ON dirs (collection_id) WHERE parent_id IS NULL;

-- What is never split across tapes: a directory with everything below it, or a
-- single file.
CREATE TABLE items (
    id            INTEGER PRIMARY KEY,
    collection_id INTEGER NOT NULL REFERENCES collections (id),
    dir_id        INTEGER NOT NULL REFERENCES dirs (id),
    name          TEXT    NOT NULL, -- of the file in dir_id, or '' when the item is dir_id itself
    -- Totals of the files with this item_id, kept by triggers.
    files         INTEGER NOT NULL DEFAULT 0,
    bytes         INTEGER NOT NULL DEFAULT 0,
    waiting_files INTEGER NOT NULL DEFAULT 0,
    waiting_bytes INTEGER NOT NULL DEFAULT 0,
    gone_files    INTEGER NOT NULL DEFAULT 0,
    UNIQUE (dir_id, name)
) STRICT;

CREATE INDEX items_waiting ON items (collection_id) WHERE waiting_files > 0;

-- Every different content in a collection, once. Tapes hold contents, and files
-- and versions refer to them. So a moved file, a duplicate and a file that comes
-- back are on tape at once, and nothing is copied for them.
CREATE TABLE contents (
    id            INTEGER PRIMARY KEY,
    collection_id INTEGER NOT NULL REFERENCES collections (id),
    sha256        BLOB    NOT NULL CHECK (length(sha256) = 32),
    size          INTEGER NOT NULL,
    -- 1 while readable tapes hold all of it. Kept by triggers.
    archived      INTEGER NOT NULL DEFAULT 0
) STRICT;

CREATE UNIQUE INDEX contents_by_sha256 ON contents (sha256, collection_id);

-- Every path that was ever seen, with its current version. A row never changes
-- its directory or name and is never deleted.
CREATE TABLE files (
    id         INTEGER PRIMARY KEY,
    dir_id     INTEGER NOT NULL REFERENCES dirs (id),
    name       TEXT    NOT NULL,
    item_id    INTEGER, -- in items; NULL until it is assigned. Triggers check it, because a foreign key would need an index.
    nas        INTEGER NOT NULL DEFAULT 0, -- 0 present, 1 deleted, 2 moved
    n          INTEGER NOT NULL DEFAULT 1, -- number of the current version
    size       INTEGER NOT NULL,
    mtime      INTEGER NOT NULL,           -- Unix nanoseconds, because a change in the same second counts
    content_id INTEGER REFERENCES contents (id), -- NULL until the file was read
    moved_to   INTEGER REFERENCES files (id),    -- only when nas is 2
    scan_id    INTEGER NOT NULL REFERENCES scans (id) -- that found it new, changed, deleted, moved or back
) STRICT;

CREATE UNIQUE INDEX files_by_name ON files (dir_id, name);
CREATE INDEX files_by_content ON files (content_id) WHERE content_id IS NOT NULL;
CREATE INDEX files_by_moved_to ON files (moved_to) WHERE moved_to IS NOT NULL;

-- The versions before the current one, if a tape has them.
CREATE TABLE past_versions (
    file_id    INTEGER NOT NULL REFERENCES files (id),
    n          INTEGER NOT NULL,
    size       INTEGER NOT NULL,
    mtime      INTEGER NOT NULL,
    content_id INTEGER NOT NULL REFERENCES contents (id),
    PRIMARY KEY (file_id, n)
) STRICT, WITHOUT ROWID;

CREATE INDEX past_versions_by_content ON past_versions (content_id);

-- Tar files with small files of one item. A pack does not change once it is on a
-- tape, and a copy of the tape has the same packs.
CREATE TABLE packs (
    id      INTEGER PRIMARY KEY,
    item_id INTEGER NOT NULL REFERENCES items (id)
) STRICT;

CREATE INDEX packs_by_item ON packs (item_id);

CREATE TABLE pack_members (
    pack_id    INTEGER NOT NULL REFERENCES packs (id) ON DELETE CASCADE,
    offset     INTEGER NOT NULL, -- of the first byte of the content in the tar file
    content_id INTEGER NOT NULL REFERENCES contents (id),
    file_id    INTEGER NOT NULL, -- in files: under whose path it was written
    PRIMARY KEY (pack_id, offset)
) STRICT, WITHOUT ROWID;

CREATE INDEX pack_members_by_content ON pack_members (content_id);

-- What lies on the tapes: a pack, a content, or a part of a content that is
-- larger than a tape.
CREATE TABLE tape_files (
    id          INTEGER PRIMARY KEY,
    tape_id     INTEGER NOT NULL, -- in the table tapes, which comes with the tape registry
    partition   TEXT    NOT NULL, -- 'a' or 'b'; '' for an empty file, which has no place
    start_block INTEGER NOT NULL,
    size        INTEGER NOT NULL, -- of what is on this tape
    pack_id     INTEGER REFERENCES packs (id),
    content_id  INTEGER REFERENCES contents (id),
    file_id     INTEGER,                        -- in files: under whose path the content was written
    part_offset INTEGER NOT NULL DEFAULT 0,     -- where this part begins in the content
    job_id      INTEGER,
    written_at  INTEGER NOT NULL, -- Unix seconds
    verified_at INTEGER,          -- when it was read back first
    -- 1 while this counts as a copy: it was read back, and the tape is neither
    -- lost nor replaced.
    readable    INTEGER NOT NULL DEFAULT 0,
    CHECK ((pack_id IS NULL) = (content_id IS NOT NULL) AND (content_id IS NULL) = (file_id IS NULL))
) STRICT;

CREATE INDEX tape_files_by_position ON tape_files (tape_id, partition, start_block);
CREATE INDEX tape_files_by_pack ON tape_files (pack_id) WHERE pack_id IS NOT NULL;
CREATE INDEX tape_files_by_content ON tape_files (content_id) WHERE content_id IS NOT NULL;

-- How much of each directory, with everything below it, is on which tape. Kept
-- by triggers.
CREATE TABLE dir_tapes (
    dir_id  INTEGER NOT NULL REFERENCES dirs (id),
    tape_id INTEGER NOT NULL,
    files   INTEGER NOT NULL,
    bytes   INTEGER NOT NULL,
    PRIMARY KEY (dir_id, tape_id)
) STRICT, WITHOUT ROWID;

-- What has still to be added to the totals of a directory, of all directories
-- above it and of an item. Triggers collect it here, and store.WriteTx adds it
-- once before it commits, so this is empty for readers. Adding it for each file
-- would take most of the time of a scan.
CREATE TABLE total_changes (
    item_id       INTEGER NOT NULL, -- 0 for none
    dir_id        INTEGER NOT NULL,
    files         INTEGER NOT NULL,
    bytes         INTEGER NOT NULL,
    waiting_files INTEGER NOT NULL,
    waiting_bytes INTEGER NOT NULL,
    gone_files    INTEGER NOT NULL,
    PRIMARY KEY (item_id, dir_id)
) STRICT, WITHOUT ROWID;

-- From here on, triggers. They make it impossible to change a row without the
-- totals that contain it.

CREATE TRIGGER files_added AFTER INSERT ON files BEGIN
    SELECT RAISE(ABORT, 'files.item_id refers to a missing item')
    WHERE NEW.item_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM items WHERE id = NEW.item_id);

    INSERT INTO total_changes
    SELECT coalesce(NEW.item_id, 0), NEW.dir_id, present, present * NEW.size, waiting, waiting * NEW.size, 1 - present
    FROM (SELECT NEW.nas = 0 AS present,
                 NEW.nas = 0 AND NOT coalesce((SELECT archived FROM contents WHERE id = NEW.content_id), 0) AS waiting)
    WHERE true
    ON CONFLICT (item_id, dir_id) DO UPDATE SET
        files = files + excluded.files, bytes = bytes + excluded.bytes,
        waiting_files = waiting_files + excluded.waiting_files, waiting_bytes = waiting_bytes + excluded.waiting_bytes,
        gone_files = gone_files + excluded.gone_files;
END;

CREATE TRIGGER files_changed AFTER UPDATE OF nas, size, content_id, item_id ON files BEGIN
    SELECT RAISE(ABORT, 'files.item_id refers to a missing item')
    WHERE NEW.item_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM items WHERE id = NEW.item_id);

    INSERT INTO total_changes
    SELECT item_id, NEW.dir_id, sign * present, sign * present * size, sign * waiting, sign * waiting * size, sign * (1 - present)
    FROM (SELECT -1 AS sign, coalesce(OLD.item_id, 0) AS item_id, OLD.size AS size, OLD.nas = 0 AS present,
                 OLD.nas = 0 AND NOT coalesce((SELECT archived FROM contents WHERE id = OLD.content_id), 0) AS waiting
          UNION ALL
          SELECT 1, coalesce(NEW.item_id, 0), NEW.size, NEW.nas = 0,
                 NEW.nas = 0 AND NOT coalesce((SELECT archived FROM contents WHERE id = NEW.content_id), 0))
    WHERE true
    ON CONFLICT (item_id, dir_id) DO UPDATE SET
        files = files + excluded.files, bytes = bytes + excluded.bytes,
        waiting_files = waiting_files + excluded.waiting_files, waiting_bytes = waiting_bytes + excluded.waiting_bytes,
        gone_files = gone_files + excluded.gone_files;
END;

CREATE TRIGGER files_removed AFTER DELETE ON files BEGIN
    INSERT INTO total_changes
    SELECT coalesce(OLD.item_id, 0), OLD.dir_id, -present, -present * OLD.size, -waiting, -waiting * OLD.size, present - 1
    FROM (SELECT OLD.nas = 0 AS present,
                 OLD.nas = 0 AND NOT coalesce((SELECT archived FROM contents WHERE id = OLD.content_id), 0) AS waiting)
    WHERE true
    ON CONFLICT (item_id, dir_id) DO UPDATE SET
        files = files + excluded.files, bytes = bytes + excluded.bytes,
        waiting_files = waiting_files + excluded.waiting_files, waiting_bytes = waiting_bytes + excluded.waiting_bytes,
        gone_files = gone_files + excluded.gone_files;
END;

-- pack_members.file_id and tape_files.file_id refer to files. A foreign key would
-- need an index on each to find out whether a file may go. Their content always
-- belongs to a version of the file, and there are indexes for that.
CREATE TRIGGER files_on_tape_stay BEFORE DELETE ON files
WHEN EXISTS (SELECT 1 FROM past_versions WHERE file_id = OLD.id)
    OR EXISTS (SELECT 1 FROM tape_files WHERE content_id = OLD.content_id AND file_id = OLD.id)
    OR EXISTS (SELECT 1 FROM pack_members WHERE content_id = OLD.content_id AND file_id = OLD.id) BEGIN
    SELECT RAISE(ABORT, 'a tape has the file');
END;

-- A tape may hold the file under this path.
CREATE TRIGGER files_keep_path BEFORE UPDATE OF dir_id, name ON files
WHEN NEW.dir_id <> OLD.dir_id OR NEW.name <> OLD.name BEGIN
    SELECT RAISE(ABORT, 'a file keeps its path; a new path is a new row');
END;

CREATE TRIGGER dirs_keep_path BEFORE UPDATE OF parent_id, collection_id, name ON dirs
WHEN NEW.parent_id IS NOT OLD.parent_id OR NEW.collection_id <> OLD.collection_id OR NEW.name <> OLD.name BEGIN
    SELECT RAISE(ABORT, 'a directory keeps its path; a new path is a new row');
END;

CREATE TRIGGER items_added AFTER INSERT ON items BEGIN
    UPDATE collections SET items = items + 1 WHERE id = NEW.collection_id;
END;

CREATE TRIGGER items_removed BEFORE DELETE ON items BEGIN
    SELECT RAISE(ABORT, 'the item still has files')
    WHERE OLD.files + OLD.gone_files
        + coalesce((SELECT sum(files + gone_files) FROM total_changes WHERE item_id = OLD.id), 0) <> 0;
    UPDATE collections SET items = items - 1 WHERE id = OLD.collection_id;
END;

CREATE TRIGGER contents_archived AFTER UPDATE OF archived ON contents
WHEN NEW.archived <> OLD.archived BEGIN
    UPDATE collections SET on_tape_bytes = on_tape_bytes + (NEW.archived - OLD.archived) * NEW.size
    WHERE id = NEW.collection_id;

    INSERT INTO total_changes
    SELECT coalesce(item_id, 0), dir_id, 0, 0, OLD.archived - NEW.archived, (OLD.archived - NEW.archived) * size, 0
    FROM files WHERE content_id = NEW.id AND nas = 0
    ON CONFLICT (item_id, dir_id) DO UPDATE SET
        waiting_files = waiting_files + excluded.waiting_files, waiting_bytes = waiting_bytes + excluded.waiting_bytes;
END;

-- Writing a pack again would give its members other offsets.
CREATE TRIGGER pack_members_fixed BEFORE INSERT ON pack_members
WHEN EXISTS (SELECT 1 FROM tape_files WHERE pack_id = NEW.pack_id) BEGIN
    SELECT RAISE(ABORT, 'a pack on a tape cannot change');
END;

-- Only a change of readable touches contents.archived, so there is one trigger
-- for it and not three.
CREATE TRIGGER tape_files_start_unreadable BEFORE INSERT ON tape_files WHEN NEW.readable <> 0 BEGIN
    SELECT RAISE(ABORT, 'insert into tape_files with readable = 0 and set it afterwards');
END;

CREATE TRIGGER tape_files_end_unreadable BEFORE DELETE ON tape_files WHEN OLD.readable <> 0 BEGIN
    SELECT RAISE(ABORT, 'set tape_files.readable to 0 before deleting the row');
END;

-- A content is archived when a readable pack has it, or when readable parts cover
-- it: one begins at 0, and behind each that ends early another one continues.
CREATE TRIGGER tape_files_readable AFTER UPDATE OF readable ON tape_files
WHEN NEW.readable <> OLD.readable BEGIN
    UPDATE contents SET archived =
        EXISTS (SELECT 1 FROM pack_members m JOIN tape_files t ON t.pack_id = m.pack_id
                WHERE m.content_id = contents.id AND t.readable = 1)
        OR EXISTS (SELECT 1 FROM tape_files t
                   WHERE t.content_id = contents.id AND t.readable = 1 AND t.part_offset = 0)
        AND NOT EXISTS (SELECT 1 FROM tape_files t
                        WHERE t.content_id = contents.id AND t.readable = 1 AND t.part_offset + t.size < contents.size
                        AND NOT EXISTS (SELECT 1 FROM tape_files u
                                        WHERE u.content_id = contents.id AND u.readable = 1
                                        AND u.part_offset <= t.part_offset + t.size
                                        AND u.part_offset + u.size > t.part_offset + t.size))
    WHERE id = NEW.content_id OR id IN (SELECT content_id FROM pack_members WHERE pack_id = NEW.pack_id);
END;

CREATE TRIGGER tape_files_added AFTER INSERT ON tape_files BEGIN
    INSERT INTO dir_tapes (dir_id, tape_id, files, bytes)
    SELECT id, NEW.tape_id, sum(files), sum(bytes) FROM (
        WITH RECURSIVE up (id, files, bytes) AS (
            SELECT dir_id, files, bytes FROM (
                SELECT f.dir_id, count(*) AS files, sum(c.size) AS bytes
                FROM pack_members m JOIN files f ON f.id = m.file_id JOIN contents c ON c.id = m.content_id
                WHERE m.pack_id = NEW.pack_id GROUP BY f.dir_id
                UNION ALL
                SELECT dir_id, 1, NEW.size FROM files WHERE id = NEW.file_id)
            UNION ALL
            SELECT d.parent_id, up.files, up.bytes FROM up JOIN dirs d ON d.id = up.id WHERE d.parent_id IS NOT NULL)
        SELECT id, files, bytes FROM up)
    WHERE true GROUP BY id
    ON CONFLICT (dir_id, tape_id) DO UPDATE SET files = files + excluded.files, bytes = bytes + excluded.bytes;
END;

CREATE TRIGGER tape_files_removed AFTER DELETE ON tape_files BEGIN
    INSERT INTO dir_tapes (dir_id, tape_id, files, bytes)
    SELECT id, OLD.tape_id, -sum(files), -sum(bytes) FROM (
        WITH RECURSIVE up (id, files, bytes) AS (
            SELECT dir_id, files, bytes FROM (
                SELECT f.dir_id, count(*) AS files, sum(c.size) AS bytes
                FROM pack_members m JOIN files f ON f.id = m.file_id JOIN contents c ON c.id = m.content_id
                WHERE m.pack_id = OLD.pack_id GROUP BY f.dir_id
                UNION ALL
                SELECT dir_id, 1, OLD.size FROM files WHERE id = OLD.file_id)
            UNION ALL
            SELECT d.parent_id, up.files, up.bytes FROM up JOIN dirs d ON d.id = up.id WHERE d.parent_id IS NOT NULL)
        SELECT id, files, bytes FROM up)
    WHERE true GROUP BY id
    ON CONFLICT (dir_id, tape_id) DO UPDATE SET files = files + excluded.files, bytes = bytes + excluded.bytes;
    DELETE FROM dir_tapes WHERE tape_id = OLD.tape_id AND files = 0
        AND dir_id IN (WITH RECURSIVE up (id) AS (
            SELECT f.dir_id FROM pack_members m JOIN files f ON f.id = m.file_id WHERE m.pack_id = OLD.pack_id
            UNION SELECT dir_id FROM files WHERE id = OLD.file_id
            UNION SELECT d.parent_id FROM up JOIN dirs d ON d.id = up.id WHERE d.parent_id IS NOT NULL)
        SELECT id FROM up);
END;
