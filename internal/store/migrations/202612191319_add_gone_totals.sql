-- How many files each scan found deleted (nas 1) or moved away (nas 2), for "What
-- changed". A file counts for the scan in files.scan_id and only as long as it is
-- gone. So it leaves its row when it comes back. There is one row for each scan that
-- found something, and none for a file. Triggers keep them.
CREATE TABLE gone_totals (
    collection_id INTEGER NOT NULL REFERENCES collections (id) ON DELETE CASCADE,
    scan_id       INTEGER NOT NULL, -- in scans, which are never deleted
    nas           INTEGER NOT NULL CHECK (nas IN (1, 2)), -- as in files
    files         INTEGER NOT NULL,
    bytes         INTEGER NOT NULL,
    -- Of these, the ones whose last version a readable tape has.
    saved_files   INTEGER NOT NULL,
    saved_bytes   INTEGER NOT NULL,
    PRIMARY KEY (collection_id, scan_id, nas)
) STRICT, WITHOUT ROWID;

INSERT INTO gone_totals
SELECT d.collection_id, f.scan_id, f.nas, count(*), sum(f.size), sum(coalesce(c.archived, 0)), sum(coalesce(c.archived, 0) * f.size)
FROM files f JOIN dirs d ON d.id = f.dir_id LEFT JOIN contents c ON c.id = f.content_id
WHERE f.nas IN (1, 2) GROUP BY 1, 2, 3;

-- The files behind the totals. It has only the files that are gone.
CREATE INDEX files_gone ON files (scan_id, nas) WHERE nas IN (1, 2);

-- All of these cost nothing for a file that is present: the condition is false.
CREATE TRIGGER files_added_gone AFTER INSERT ON files WHEN NEW.nas IN (1, 2) BEGIN
    INSERT INTO gone_totals
    SELECT (SELECT collection_id FROM dirs WHERE id = NEW.dir_id), NEW.scan_id, NEW.nas, 1, NEW.size, saved, saved * NEW.size
    FROM (SELECT coalesce((SELECT archived FROM contents WHERE id = NEW.content_id), 0) AS saved)
    WHERE true
    ON CONFLICT (collection_id, scan_id, nas) DO UPDATE SET
        files = files + excluded.files, bytes = bytes + excluded.bytes,
        saved_files = saved_files + excluded.saved_files, saved_bytes = saved_bytes + excluded.saved_bytes;
END;

CREATE TRIGGER files_changed_gone AFTER UPDATE OF nas, scan_id, size, content_id ON files
WHEN OLD.nas IN (1, 2) OR NEW.nas IN (1, 2) BEGIN
    INSERT INTO gone_totals
    SELECT (SELECT collection_id FROM dirs WHERE id = NEW.dir_id), scan_id, nas, sign, sign * size, sign * saved, sign * saved * size
    FROM (SELECT -1 AS sign, OLD.scan_id AS scan_id, OLD.nas AS nas, OLD.size AS size,
                 coalesce((SELECT archived FROM contents WHERE id = OLD.content_id), 0) AS saved
          UNION ALL
          SELECT 1, NEW.scan_id, NEW.nas, NEW.size, coalesce((SELECT archived FROM contents WHERE id = NEW.content_id), 0))
    WHERE nas IN (1, 2)
    ON CONFLICT (collection_id, scan_id, nas) DO UPDATE SET
        files = files + excluded.files, bytes = bytes + excluded.bytes,
        saved_files = saved_files + excluded.saved_files, saved_bytes = saved_bytes + excluded.saved_bytes;
END;

CREATE TRIGGER files_removed_gone AFTER DELETE ON files WHEN OLD.nas IN (1, 2) BEGIN
    UPDATE gone_totals SET files = files - 1, bytes = bytes - OLD.size,
        saved_files = saved_files - coalesce((SELECT archived FROM contents WHERE id = OLD.content_id), 0),
        saved_bytes = saved_bytes - coalesce((SELECT archived FROM contents WHERE id = OLD.content_id), 0) * OLD.size
    WHERE collection_id = (SELECT collection_id FROM dirs WHERE id = OLD.dir_id) AND scan_id = OLD.scan_id AND nas = OLD.nas;
END;

-- The + makes sure that SQLite never takes the index files_gone, which has every file
-- that is gone, instead of the one by content.
CREATE TRIGGER contents_archived_gone AFTER UPDATE OF archived ON contents WHEN NEW.archived <> OLD.archived BEGIN
    INSERT INTO gone_totals
    SELECT NEW.collection_id, scan_id, nas, 0, 0, (NEW.archived - OLD.archived) * count(*), (NEW.archived - OLD.archived) * sum(size)
    FROM files WHERE content_id = NEW.id AND +nas IN (1, 2) GROUP BY scan_id, nas
    ON CONFLICT (collection_id, scan_id, nas) DO UPDATE SET
        saved_files = saved_files + excluded.saved_files, saved_bytes = saved_bytes + excluded.saved_bytes;
END;
