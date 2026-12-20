-- How many files of a directory, with everything below it, are only somewhere else: they were moved
-- (nas is 2), and their content is still in the collection, on the NAS or on a tape that counts. They are
-- a part of gone_files. Without this number, a directory that was renamed before it was written
-- looks as if its files were lost.
--
-- It is the same question as catalog.File.TapeStatus of a moved file, which is "lost" for all others.
ALTER TABLE dirs ADD COLUMN moved_files INTEGER NOT NULL DEFAULT 0;

-- Only in rows with item_id 0, because nobody asks it about an item.
ALTER TABLE total_changes ADD COLUMN moved_files INTEGER NOT NULL DEFAULT 0;

-- The triggers below ask for each change whether another file with the content is on the NAS or was moved.
-- With the status in the index, the answer takes no longer if a hundred thousand files are equal.
DROP INDEX files_by_content;
CREATE INDEX files_by_content ON files (content_id, nas) WHERE content_id IS NOT NULL;

-- A row that is inserted here says that a file has got a content or a status (sign 1), or that it
-- does not have them any more (sign -1). If it is a moved file, it is counted, unless its content
-- is nowhere. If it is on the NAS and the only one with the content, this decides about all moved
-- files that had it.
CREATE VIEW count_moved_files AS SELECT 0 AS file_id, 0 AS dir_id, 0 AS content_id, 0 AS nas, 0 AS sign WHERE false;

CREATE TRIGGER count_moved_files_of INSTEAD OF INSERT ON count_moved_files
WHEN NEW.nas IN (0, 2) AND EXISTS (SELECT 1 FROM files f WHERE f.content_id = NEW.content_id AND f.nas = 2)
    OR NEW.nas = 2 AND NEW.content_id IS NOT NULL BEGIN
    INSERT INTO total_changes (item_id, dir_id, files, bytes, unsaved_files, unsaved_bytes, later_files, later_bytes, gone_files, moved_files)
    SELECT 0, dir_id, 0, 0, 0, 0, 0, 0, 0, NEW.sign FROM (
        WITH elsewhere (yes) AS (
            SELECT (SELECT c.archived FROM contents c WHERE c.id = NEW.content_id)
                OR EXISTS (SELECT 1 FROM files f WHERE f.content_id = NEW.content_id AND f.nas = 0 AND f.id <> NEW.file_id))
        SELECT NEW.dir_id AS dir_id FROM elsewhere WHERE NEW.nas = 2 AND yes
        UNION ALL
        SELECT f.dir_id FROM elsewhere CROSS JOIN files f
        WHERE NEW.nas = 0 AND NOT yes AND f.content_id = NEW.content_id AND f.nas = 2 AND f.id <> NEW.file_id)
    WHERE true
    ON CONFLICT (item_id, dir_id) DO UPDATE SET moved_files = moved_files + excluded.moved_files;
END;

CREATE TRIGGER files_added_moved_files AFTER INSERT ON files WHEN NEW.content_id IS NOT NULL BEGIN
    INSERT INTO count_moved_files VALUES (NEW.id, NEW.dir_id, NEW.content_id, NEW.nas, 1);
END;

CREATE TRIGGER files_changed_moved_files AFTER UPDATE OF nas, content_id ON files
WHEN NEW.content_id IS NOT OLD.content_id OR NEW.nas <> OLD.nas BEGIN
    INSERT INTO count_moved_files VALUES (OLD.id, OLD.dir_id, OLD.content_id, OLD.nas, -1);
    INSERT INTO count_moved_files VALUES (NEW.id, NEW.dir_id, NEW.content_id, NEW.nas, 1);
END;

CREATE TRIGGER files_removed_moved_files AFTER DELETE ON files WHEN OLD.content_id IS NOT NULL BEGIN
    INSERT INTO count_moved_files VALUES (OLD.id, OLD.dir_id, OLD.content_id, OLD.nas, -1);
END;

-- As long as a file on the NAS has the content, the tapes do not matter.
CREATE TRIGGER contents_archived_moved_files AFTER UPDATE OF archived ON contents
WHEN NEW.archived <> OLD.archived AND EXISTS (SELECT 1 FROM files f WHERE f.content_id = NEW.id AND f.nas = 2)
    AND NOT EXISTS (SELECT 1 FROM files f WHERE f.content_id = NEW.id AND f.nas = 0) BEGIN
    INSERT INTO total_changes (item_id, dir_id, files, bytes, unsaved_files, unsaved_bytes, later_files, later_bytes, gone_files, moved_files)
    SELECT 0, f.dir_id, 0, 0, 0, 0, 0, 0, 0, NEW.archived - OLD.archived FROM files f WHERE f.content_id = NEW.id AND f.nas = 2
    ON CONFLICT (item_id, dir_id) DO UPDATE SET moved_files = moved_files + excluded.moved_files;
END;

-- store.Open adds them to the directories.
INSERT INTO total_changes (item_id, dir_id, files, bytes, unsaved_files, unsaved_bytes, later_files, later_bytes, gone_files, moved_files)
SELECT 0, f.dir_id, 0, 0, 0, 0, 0, 0, 0, count(*) FROM files f JOIN contents c ON c.id = f.content_id
WHERE f.nas = 2 AND (c.archived OR EXISTS (SELECT 1 FROM files o WHERE o.content_id = f.content_id AND o.nas = 0))
GROUP BY f.dir_id;
