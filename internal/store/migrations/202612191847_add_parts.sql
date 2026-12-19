-- A file that is larger than a tape is on several tapes, in parts. These columns are only for
-- them, and NULL otherwise: the hash of a whole file is that of its content.
ALTER TABLE tape_files ADD COLUMN part_sha256 BLOB CHECK (length(part_sha256) = 32);
-- The state of a SHA-256 over the file from its beginning to the end of this part, as Go
-- stores it. With it, the next part goes on without reading what was read before, and the
-- last one shows whether all parts together have the hash of the content.
ALTER TABLE tape_files ADD COLUMN hash_state BLOB;

-- The part on one tape is written in pieces, each with a row. dir_tapes counts them as one
-- file. Nothing else is different in these two.
DROP TRIGGER tape_files_added;
CREATE TRIGGER tape_files_added AFTER INSERT ON tape_files BEGIN
    INSERT INTO dir_tapes (dir_id, tape_id, files, bytes)
    SELECT id, NEW.tape_id, sum(files), sum(bytes) FROM (
        WITH RECURSIVE up (id, files, bytes) AS (
            SELECT dir_id, files, bytes FROM (
                SELECT f.dir_id, count(*) AS files, sum(c.size) AS bytes
                FROM pack_members m JOIN files f ON f.id = m.file_id JOIN contents c ON c.id = m.content_id
                WHERE m.pack_id = NEW.pack_id GROUP BY f.dir_id
                UNION ALL
                SELECT dir_id, NEW.part_sha256 IS NULL OR NOT EXISTS (
                    SELECT 1 FROM tape_files t WHERE t.content_id = NEW.content_id AND t.tape_id = NEW.tape_id
                    AND t.file_id = NEW.file_id AND t.part_sha256 IS NOT NULL AND t.id <> NEW.id), NEW.size FROM files WHERE id = NEW.file_id)
            UNION ALL
            SELECT d.parent_id, up.files, up.bytes FROM up JOIN dirs d ON d.id = up.id WHERE d.parent_id IS NOT NULL)
        SELECT id, files, bytes FROM up)
    WHERE true GROUP BY id
    ON CONFLICT (dir_id, tape_id) DO UPDATE SET files = files + excluded.files, bytes = bytes + excluded.bytes;
END;

DROP TRIGGER tape_files_removed;
CREATE TRIGGER tape_files_removed AFTER DELETE ON tape_files BEGIN
    INSERT INTO dir_tapes (dir_id, tape_id, files, bytes)
    SELECT id, OLD.tape_id, -sum(files), -sum(bytes) FROM (
        WITH RECURSIVE up (id, files, bytes) AS (
            SELECT dir_id, files, bytes FROM (
                SELECT f.dir_id, count(*) AS files, sum(c.size) AS bytes
                FROM pack_members m JOIN files f ON f.id = m.file_id JOIN contents c ON c.id = m.content_id
                WHERE m.pack_id = OLD.pack_id GROUP BY f.dir_id
                UNION ALL
                SELECT dir_id, OLD.part_sha256 IS NULL OR NOT EXISTS (
                    SELECT 1 FROM tape_files t WHERE t.content_id = OLD.content_id AND t.tape_id = OLD.tape_id
                    AND t.file_id = OLD.file_id AND t.part_sha256 IS NOT NULL AND t.id <> OLD.id), OLD.size FROM files WHERE id = OLD.file_id)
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

-- Which of its tapes a job is at, from 1 on, and how many it takes as far as anybody knows.
-- Both are 0 for a job that does not count them.
ALTER TABLE jobs ADD COLUMN tape_index INTEGER NOT NULL DEFAULT 0;
ALTER TABLE jobs ADD COLUMN tape_count INTEGER NOT NULL DEFAULT 0;
