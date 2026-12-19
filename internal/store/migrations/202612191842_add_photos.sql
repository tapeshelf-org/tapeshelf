-- What the page Photos shows, so that it can count and list hundreds of thousands of
-- photos by month at once. "Photos by month" in AGENTS.md explains it.
--
-- Everything here follows from other tables. Triggers note in photo_changes which files
-- may look different, and store.WriteTx brings their rows in photos up to date before it
-- commits. It is done there because the kind of a file and its local time need code.

-- One row for each photo or video that the page shows, only for collections of the kind
-- Photos: the files on the NAS, and of those that are gone the ones that only a tape has.
CREATE TABLE photos (
    file_id       INTEGER PRIMARY KEY REFERENCES files (id) ON DELETE CASCADE,
    collection_id INTEGER NOT NULL,
    month         INTEGER NOT NULL, -- of taken, such as 201912
    -- That of the first copy that counts, 0 while no tape has it all.
    tape_id       INTEGER NOT NULL,
    -- What a clock on the wall showed, as if it was UTC, in Unix seconds: photo_details.taken,
    -- or the time of the file while nobody has read it.
    taken         INTEGER NOT NULL,
    size          INTEGER NOT NULL,
    content_id    INTEGER,          -- the version that is shown; NULL until the file was read
    gone          INTEGER NOT NULL  -- 1 if it is not at its path on the NAS any more
) STRICT;

-- The order of the page, from its end.
CREATE INDEX photos_by_month ON photos (collection_id, month, tape_id, taken);

-- The photos of one month whose first copy is on the same tape. Triggers keep it.
CREATE TABLE photo_months (
    collection_id INTEGER NOT NULL,
    month         INTEGER NOT NULL,
    tape_id       INTEGER NOT NULL,
    files         INTEGER NOT NULL,
    bytes         INTEGER NOT NULL,
    gone_files    INTEGER NOT NULL,
    -- Another one after each change, also if the month was empty in between. So whoever
    -- has read a part of it knows whether the rest still fits.
    version       INTEGER NOT NULL,
    PRIMARY KEY (collection_id, month, tape_id)
) STRICT, WITHOUT ROWID;

-- The last version that a month has got.
CREATE TABLE photo_version (n INTEGER NOT NULL) STRICT;
INSERT INTO photo_version VALUES (0);

-- The files that have to be looked at again. Always empty outside a write transaction.
CREATE TABLE photo_changes (file_id INTEGER PRIMARY KEY) STRICT;

CREATE TRIGGER photos_added AFTER INSERT ON photos BEGIN
    UPDATE photo_version SET n = n + 1;
    INSERT INTO photo_months
    SELECT NEW.collection_id, NEW.month, NEW.tape_id, 1, NEW.size, NEW.gone, n FROM photo_version WHERE true
    ON CONFLICT (collection_id, month, tape_id) DO UPDATE SET
        files = files + 1, bytes = bytes + excluded.bytes, gone_files = gone_files + excluded.gone_files, version = excluded.version;
END;

CREATE TRIGGER photos_removed AFTER DELETE ON photos BEGIN
    UPDATE photo_version SET n = n + 1;
    UPDATE photo_months SET files = files - 1, bytes = bytes - OLD.size, gone_files = gone_files - OLD.gone,
        version = (SELECT n FROM photo_version)
    WHERE collection_id = OLD.collection_id AND month = OLD.month AND tape_id = OLD.tape_id;
    DELETE FROM photo_months WHERE collection_id = OLD.collection_id AND month = OLD.month AND tape_id = OLD.tape_id AND files = 0;
END;

CREATE TRIGGER photos_fixed BEFORE UPDATE ON photos BEGIN
    SELECT RAISE(ABORT, 'delete the row and insert another one, so that the months are counted');
END;

-- A file without a change of its own can look different too: one that is gone is shown
-- only as long as no other file has the content that a tape has of it.
CREATE TRIGGER files_added_photo AFTER INSERT ON files
WHEN (SELECT k.kind FROM dirs d JOIN collections k ON k.id = d.collection_id WHERE d.id = NEW.dir_id) = 'photos' BEGIN
    INSERT OR IGNORE INTO photo_changes VALUES (NEW.id);
    INSERT OR IGNORE INTO photo_changes SELECT id FROM files WHERE content_id = NEW.content_id AND +nas <> 0;
    INSERT OR IGNORE INTO photo_changes SELECT file_id FROM past_versions WHERE content_id = NEW.content_id;
END;

CREATE TRIGGER files_changed_photo AFTER UPDATE OF nas, n, size, mtime, content_id ON files
WHEN (SELECT k.kind FROM dirs d JOIN collections k ON k.id = d.collection_id WHERE d.id = NEW.dir_id) = 'photos' BEGIN
    INSERT OR IGNORE INTO photo_changes VALUES (NEW.id);
    INSERT OR IGNORE INTO photo_changes SELECT id FROM files WHERE content_id IN (OLD.content_id, NEW.content_id) AND +nas <> 0;
    INSERT OR IGNORE INTO photo_changes SELECT file_id FROM past_versions WHERE content_id IN (OLD.content_id, NEW.content_id);
END;

CREATE TRIGGER files_removed_photo AFTER DELETE ON files
WHEN (SELECT k.kind FROM dirs d JOIN collections k ON k.id = d.collection_id WHERE d.id = OLD.dir_id) = 'photos' BEGIN
    INSERT OR IGNORE INTO photo_changes SELECT id FROM files WHERE content_id = OLD.content_id AND +nas <> 0;
    INSERT OR IGNORE INTO photo_changes SELECT file_id FROM past_versions WHERE content_id = OLD.content_id;
END;

-- This runs whenever one copy more or less counts, also if the content was archived
-- before, because an UPDATE names the column then.
CREATE TRIGGER contents_archived_photo AFTER UPDATE OF archived ON contents
WHEN (SELECT kind FROM collections WHERE id = NEW.collection_id) = 'photos' BEGIN
    INSERT OR IGNORE INTO photo_changes SELECT id FROM files WHERE content_id = NEW.id;
    INSERT OR IGNORE INTO photo_changes SELECT file_id FROM past_versions WHERE content_id = NEW.id;
END;

CREATE TRIGGER photo_details_added AFTER INSERT ON photo_details BEGIN
    INSERT OR IGNORE INTO photo_changes SELECT id FROM files WHERE content_id = NEW.content_id;
    INSERT OR IGNORE INTO photo_changes SELECT file_id FROM past_versions WHERE content_id = NEW.content_id;
END;

CREATE TRIGGER photo_details_changed AFTER UPDATE OF taken ON photo_details WHEN NEW.taken <> OLD.taken BEGIN
    INSERT OR IGNORE INTO photo_changes SELECT id FROM files WHERE content_id = NEW.content_id;
    INSERT OR IGNORE INTO photo_changes SELECT file_id FROM past_versions WHERE content_id = NEW.content_id;
END;

CREATE TRIGGER collections_kind_photos AFTER UPDATE OF kind ON collections WHEN NEW.kind <> OLD.kind BEGIN
    DELETE FROM photos WHERE collection_id = OLD.id;
    INSERT OR IGNORE INTO photo_changes
    WITH RECURSIVE below (id) AS (
        SELECT d.id FROM dirs d WHERE d.collection_id = NEW.id AND d.parent_id IS NULL
        UNION ALL
        SELECT d.id FROM below JOIN dirs d ON d.parent_id = below.id)
    SELECT f.id FROM below CROSS JOIN files f ON f.dir_id = below.id WHERE NEW.kind = 'photos';
END;

-- store.Open does the rest.
INSERT INTO photo_changes
SELECT f.id FROM files f JOIN dirs d ON d.id = f.dir_id JOIN collections k ON k.id = d.collection_id WHERE k.kind = 'photos';
