-- What a tape has of a directory, with everything below it, that was written under another
-- path: files that were moved or renamed after they were written, and files with the same content
-- as one that was written. dir_tapes has what was written under the path itself. Both together are
-- what a restore of the directory can read, so nobody has to look at its files to know the tapes.
--
-- A file counts once for a content and a tape, however often the tape has it, and not if the tape
-- has it under the path of the file too, because then it is in dir_tapes. Two things do not count:
-- a file that was moved before anything was written under its path (File.NeverHere in
-- internal/catalog), and empty files, which no tape is needed for and which all have the same content.
CREATE TABLE dir_moved_tapes (
    dir_id  INTEGER NOT NULL REFERENCES dirs (id),
    tape_id INTEGER NOT NULL,
    files   INTEGER NOT NULL,
    bytes   INTEGER NOT NULL,
    PRIMARY KEY (dir_id, tape_id)
) STRICT, WITHOUT ROWID;

-- What has still to be added to the rows above, for a directory and all directories above it.
-- Like total_changes, it is empty for readers, because store.WriteTx adds it before it commits.
CREATE TABLE moved_tape_changes (
    dir_id  INTEGER NOT NULL,
    tape_id INTEGER NOT NULL,
    files   INTEGER NOT NULL,
    bytes   INTEGER NOT NULL,
    PRIMARY KEY (dir_id, tape_id)
) STRICT, WITHOUT ROWID;

-- Which tapes have a content, of those that were written under another path than that of a file that
-- has it now. Then all tapes of the content are here, with the number of its places on each, and
-- the size of all of them together. Most contents belong to one file and have no rows.
-- Without this, a thousand equal files on a tape would take a million steps.
CREATE TABLE shared_tapes (
    content_id INTEGER NOT NULL,
    tape_id    INTEGER NOT NULL,
    places     INTEGER NOT NULL,
    bytes      INTEGER NOT NULL,
    PRIMARY KEY (content_id, tape_id)
) STRICT, WITHOUT ROWID;

-- The same for the question whether a tape has a content under the path of one file.
DROP INDEX pack_members_by_content;
CREATE INDEX pack_members_by_content ON pack_members (content_id, file_id);
DROP INDEX tape_files_by_content;
CREATE INDEX tape_files_by_content ON tape_files (content_id, file_id) WHERE content_id IS NOT NULL;

-- A row that is inserted here fills in shared_tapes for a content, if a tape has it under another path
-- than that of the file. For other files nothing changes by that: each of them is the only one with
-- the content, and a tape has it under its path. An earlier version needs no trigger for this, because
-- it was the current one before.
CREATE VIEW share_tapes AS SELECT 0 AS content_id, 0 AS file_id WHERE false;

CREATE TRIGGER share_tapes_of_content INSTEAD OF INSERT ON share_tapes
WHEN NOT EXISTS (SELECT 1 FROM shared_tapes s WHERE s.content_id = NEW.content_id)
    AND (EXISTS (SELECT 1 FROM tape_files t WHERE t.content_id = NEW.content_id AND t.file_id <> NEW.file_id)
        OR EXISTS (SELECT 1 FROM pack_members m CROSS JOIN tape_files t ON t.pack_id = m.pack_id
            WHERE m.content_id = NEW.content_id AND m.file_id <> NEW.file_id)) BEGIN
    INSERT INTO shared_tapes (content_id, tape_id, places, bytes)
    SELECT NEW.content_id, tape_id, count(*), sum(bytes) FROM (
        SELECT t.tape_id, t.size AS bytes FROM tape_files t WHERE t.content_id = NEW.content_id
        UNION ALL
        SELECT t.tape_id, c.size FROM contents c CROSS JOIN pack_members m ON m.content_id = c.id CROSS JOIN tape_files t ON t.pack_id = m.pack_id
        WHERE c.id = NEW.content_id)
    GROUP BY tape_id;
END;

-- A row that is inserted here adds what a file is in dir_moved_tapes as things are now, or takes it
-- away if the sign is -1. So this is the only definition of it. Every trigger below does that
-- for the same files before and after a change.
CREATE VIEW count_moved AS SELECT 0 AS file_id, 0 AS sign WHERE false;

CREATE TRIGGER count_moved_file INSTEAD OF INSERT ON count_moved BEGIN
    INSERT INTO moved_tape_changes (dir_id, tape_id, files, bytes)
    SELECT x.dir_id, s.tape_id, NEW.sign, NEW.sign * min(x.size, s.bytes) FROM (
        SELECT f.dir_id, f.content_id, c.size FROM files f CROSS JOIN contents c ON c.id = f.content_id
        WHERE f.id = NEW.file_id AND c.size > 0
            AND NOT EXISTS (SELECT 1 FROM past_versions v WHERE v.file_id = f.id AND v.content_id = f.content_id)
            AND (f.nas <> 2 OR EXISTS (SELECT 1 FROM past_versions v WHERE v.file_id = f.id)
                OR EXISTS (SELECT 1 FROM tape_files t WHERE t.content_id = f.content_id AND t.file_id = f.id)
                OR EXISTS (SELECT 1 FROM pack_members m CROSS JOIN tape_files t ON t.pack_id = m.pack_id
                    WHERE m.content_id = f.content_id AND m.file_id = f.id))
        UNION ALL
        SELECT f.dir_id, v.content_id, c.size
        FROM past_versions v CROSS JOIN files f ON f.id = v.file_id CROSS JOIN contents c ON c.id = v.content_id
        WHERE v.file_id = NEW.file_id AND c.size > 0
            AND NOT EXISTS (SELECT 1 FROM past_versions o WHERE o.file_id = v.file_id AND o.n < v.n AND o.content_id = v.content_id)) x
    CROSS JOIN shared_tapes s ON s.content_id = x.content_id
    WHERE NOT EXISTS (SELECT 1 FROM tape_files t WHERE t.content_id = x.content_id AND t.file_id = NEW.file_id AND t.tape_id = s.tape_id)
        AND NOT EXISTS (SELECT 1 FROM pack_members m CROSS JOIN tape_files t ON t.pack_id = m.pack_id
            WHERE m.content_id = x.content_id AND m.file_id = NEW.file_id AND t.tape_id = s.tape_id)
    ON CONFLICT (dir_id, tape_id) DO UPDATE SET files = files + excluded.files, bytes = bytes + excluded.bytes;
END;

CREATE TRIGGER files_added_moved AFTER INSERT ON files WHEN NEW.content_id IS NOT NULL BEGIN
    INSERT INTO share_tapes VALUES (NEW.content_id, NEW.id);
    INSERT INTO count_moved (file_id, sign) VALUES (NEW.id, 1);
END;

CREATE TRIGGER files_change_moved BEFORE UPDATE OF nas, content_id ON files
WHEN NEW.content_id IS NOT OLD.content_id OR (NEW.nas = 2) <> (OLD.nas = 2) BEGIN
    INSERT INTO count_moved (file_id, sign) VALUES (OLD.id, -1);
END;

CREATE TRIGGER files_changed_moved AFTER UPDATE OF nas, content_id ON files
WHEN NEW.content_id IS NOT OLD.content_id OR (NEW.nas = 2) <> (OLD.nas = 2) BEGIN
    INSERT INTO share_tapes VALUES (NEW.content_id, NEW.id);
    INSERT INTO count_moved (file_id, sign) VALUES (NEW.id, 1);
END;

CREATE TRIGGER files_remove_moved BEFORE DELETE ON files WHEN OLD.content_id IS NOT NULL BEGIN
    INSERT INTO count_moved (file_id, sign) VALUES (OLD.id, -1);
END;

CREATE TRIGGER past_versions_add_moved BEFORE INSERT ON past_versions BEGIN
    INSERT INTO count_moved (file_id, sign) VALUES (NEW.file_id, -1);
END;

CREATE TRIGGER past_versions_added_moved AFTER INSERT ON past_versions BEGIN
    INSERT INTO count_moved (file_id, sign) VALUES (NEW.file_id, 1);
END;

CREATE TRIGGER past_versions_remove_moved BEFORE DELETE ON past_versions BEGIN
    INSERT INTO count_moved (file_id, sign) VALUES (OLD.file_id, -1);
END;

CREATE TRIGGER past_versions_removed_moved AFTER DELETE ON past_versions BEGIN
    INSERT INTO count_moved (file_id, sign) VALUES (OLD.file_id, 1);
END;

-- A row that is inserted here does the same for every file for which a place on a tape can change
-- something: the one under whose path it was written, and the others with the content. The others
-- are left out if the tape has all of the content in other places too, because then nothing changes
-- for them. known is 1 if shared_tapes has this place already, or still.
CREATE VIEW count_moved_at AS
    SELECT 0 AS tape_id, 0 AS size, 0 AS pack_id, 0 AS content_id, 0 AS file_id, 0 AS known, 0 AS sign WHERE false;

CREATE TRIGGER count_moved_at_place INSTEAD OF INSERT ON count_moved_at BEGIN
    INSERT INTO count_moved (file_id, sign)
    SELECT file_id, NEW.sign FROM (
        WITH here (content_id, size, file_id) AS (
            SELECT m.content_id, c.size, m.file_id FROM pack_members m CROSS JOIN contents c ON c.id = m.content_id WHERE m.pack_id = NEW.pack_id
            UNION ALL
            SELECT NEW.content_id, NEW.size, NEW.file_id WHERE NEW.content_id IS NOT NULL),
        alone (content_id) AS (
            SELECT h.content_id FROM here h CROSS JOIN contents c ON c.id = h.content_id
            GROUP BY h.content_id
            HAVING c.size > 0 AND c.size > coalesce((SELECT s.bytes FROM shared_tapes s WHERE s.content_id = h.content_id AND s.tape_id = NEW.tape_id), 0) - NEW.known * sum(h.size))
        SELECT h.file_id FROM here h WHERE EXISTS (SELECT 1 FROM shared_tapes s WHERE s.content_id = h.content_id)
        UNION
        SELECT f.id FROM alone CROSS JOIN files f ON f.content_id = alone.content_id
        UNION
        SELECT v.file_id FROM alone CROSS JOIN past_versions v ON v.content_id = alone.content_id);
END;

CREATE TRIGGER tape_files_add_moved BEFORE INSERT ON tape_files BEGIN
    INSERT INTO count_moved_at VALUES (NEW.tape_id, NEW.size, NEW.pack_id, NEW.content_id, NEW.file_id, 0, -1);
END;

CREATE TRIGGER tape_files_added_moved AFTER INSERT ON tape_files BEGIN
    INSERT INTO shared_tapes (content_id, tape_id, places, bytes)
    SELECT content_id, NEW.tape_id, count(*), sum(size) FROM (
        SELECT m.content_id, c.size FROM pack_members m CROSS JOIN contents c ON c.id = m.content_id WHERE m.pack_id = NEW.pack_id
        UNION ALL
        SELECT NEW.content_id, NEW.size WHERE NEW.content_id IS NOT NULL) h
    WHERE EXISTS (SELECT 1 FROM shared_tapes s WHERE s.content_id = h.content_id)
    GROUP BY content_id
    ON CONFLICT (content_id, tape_id) DO UPDATE SET places = places + excluded.places, bytes = bytes + excluded.bytes;
    INSERT INTO share_tapes
    SELECT content_id, (SELECT f.id FROM files f WHERE f.content_id = h.content_id AND f.id <> h.file_id
        UNION ALL SELECT v.file_id FROM past_versions v WHERE v.content_id = h.content_id AND v.file_id <> h.file_id LIMIT 1) AS other
    FROM (SELECT m.content_id, m.file_id FROM pack_members m WHERE m.pack_id = NEW.pack_id
        UNION ALL
        SELECT NEW.content_id, NEW.file_id WHERE NEW.content_id IS NOT NULL) h
    WHERE other IS NOT NULL;
    INSERT INTO count_moved_at VALUES (NEW.tape_id, NEW.size, NEW.pack_id, NEW.content_id, NEW.file_id, 1, 1);
END;

CREATE TRIGGER tape_files_remove_moved BEFORE DELETE ON tape_files BEGIN
    INSERT INTO count_moved_at VALUES (OLD.tape_id, OLD.size, OLD.pack_id, OLD.content_id, OLD.file_id, 1, -1);
END;

CREATE TRIGGER tape_files_removed_moved AFTER DELETE ON tape_files BEGIN
    INSERT INTO shared_tapes (content_id, tape_id, places, bytes)
    SELECT content_id, OLD.tape_id, -count(*), -sum(size) FROM (
        SELECT m.content_id, c.size FROM pack_members m CROSS JOIN contents c ON c.id = m.content_id WHERE m.pack_id = OLD.pack_id
        UNION ALL
        SELECT OLD.content_id, OLD.size WHERE OLD.content_id IS NOT NULL) h
    WHERE EXISTS (SELECT 1 FROM shared_tapes s WHERE s.content_id = h.content_id)
    GROUP BY content_id
    ON CONFLICT (content_id, tape_id) DO UPDATE SET places = places + excluded.places, bytes = bytes + excluded.bytes;
    DELETE FROM shared_tapes WHERE places = 0 AND tape_id = OLD.tape_id AND content_id IN (
        SELECT m.content_id FROM pack_members m WHERE m.pack_id = OLD.pack_id UNION ALL SELECT OLD.content_id);
    INSERT INTO count_moved_at VALUES (OLD.tape_id, OLD.size, OLD.pack_id, OLD.content_id, OLD.file_id, 0, 1);
END;

-- What an older catalog has. A content that only one file has was written under its path, so it is
-- enough to look at the others, and an index knows them.
CREATE TEMP TABLE sharing AS
WITH shared (content_id) AS (
    SELECT content_id FROM files WHERE content_id IS NOT NULL GROUP BY content_id HAVING count(*) > 1
    UNION
    SELECT content_id FROM past_versions)
SELECT s.content_id, f.id AS file_id FROM shared s CROSS JOIN files f ON f.content_id = s.content_id
UNION
SELECT v.content_id, v.file_id FROM past_versions v;

INSERT INTO share_tapes SELECT content_id, file_id FROM sharing;

INSERT INTO count_moved (file_id, sign) SELECT DISTINCT file_id, 1 FROM sharing;

DROP TABLE sharing;

INSERT INTO dir_moved_tapes (dir_id, tape_id, files, bytes)
SELECT id, tape_id, sum(files), sum(bytes) FROM (
    WITH RECURSIVE up (id, tape_id, files, bytes) AS (
        SELECT dir_id, tape_id, files, bytes FROM moved_tape_changes
        UNION ALL
        SELECT d.parent_id, up.tape_id, up.files, up.bytes FROM up JOIN dirs d ON d.id = up.id WHERE d.parent_id IS NOT NULL)
    SELECT id, tape_id, files, bytes FROM up)
WHERE true GROUP BY id, tape_id;

DELETE FROM moved_tape_changes;
