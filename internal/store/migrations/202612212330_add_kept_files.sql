-- How many files of a directory, with everything below it, are gone from the NAS while a tape that
-- counts has a version of them: those that a move to new tapes keeps. They are a part of gone_files.
-- A file that was moved before anything was written under its path (File.NeverHere in
-- internal/catalog) is not among them, because it counts for no tape.
--
-- The migration plan asks for it for every collection. Counting the files each time took five seconds
-- for 2.6 million gone files (make test-scale); the query CountGoneOnTapes still does that, for tests.
ALTER TABLE dirs ADD COLUMN kept_files INTEGER NOT NULL DEFAULT 0;

-- Only in rows with item_id 0, because nobody asks it about an item.
ALTER TABLE total_changes ADD COLUMN kept_files INTEGER NOT NULL DEFAULT 0;

-- The files that dirs.kept_files counts. A change can make a file count or not from several tables,
-- so the triggers below ask again for each file that a change touches and compare the answer with
-- this table. Only gone files have rows, and of them only those that a tape keeps.
CREATE TABLE kept_files (
    file_id INTEGER PRIMARY KEY -- in files
) STRICT;

-- A row that is inserted here asks again whether the file counts. Present files never do, so they
-- are looked at only if they counted before.
CREATE VIEW count_kept_files AS SELECT 0 AS file_id WHERE false;

-- A row that is inserted here says whether a file counts now (kept is 1) or not; dir_id is its
-- directory. The file may be deleted already.
CREATE VIEW set_kept_files AS SELECT 0 AS file_id, 0 AS dir_id, 0 AS kept WHERE false;

-- The same rule as CountGoneOnTapes.
CREATE TRIGGER count_kept_file INSTEAD OF INSERT ON count_kept_files BEGIN
    INSERT INTO set_kept_files (file_id, dir_id, kept)
    SELECT f.id, f.dir_id, f.nas <> 0 AND (
        EXISTS (SELECT 1 FROM past_versions v CROSS JOIN contents c ON c.id = v.content_id WHERE v.file_id = f.id AND c.archived = 1)
        OR EXISTS (SELECT 1 FROM contents c WHERE c.id = f.content_id AND c.archived = 1) AND (f.nas <> 2
            OR EXISTS (SELECT 1 FROM past_versions v WHERE v.file_id = f.id)
            OR EXISTS (SELECT 1 FROM tape_files t WHERE t.content_id = f.content_id AND t.file_id = f.id)
            OR EXISTS (SELECT 1 FROM pack_members m WHERE m.content_id = f.content_id AND m.file_id = f.id)))
    FROM files f WHERE f.id = NEW.file_id AND (f.nas <> 0 OR EXISTS (SELECT 1 FROM kept_files k WHERE k.file_id = f.id));
END;

CREATE TRIGGER set_kept_file INSTEAD OF INSERT ON set_kept_files
WHEN NEW.kept <> EXISTS (SELECT 1 FROM kept_files k WHERE k.file_id = NEW.file_id) BEGIN
    INSERT INTO total_changes (item_id, dir_id, files, bytes, unsaved_files, unsaved_bytes, later_files, later_bytes, gone_files, kept_files)
    VALUES (0, NEW.dir_id, 0, 0, 0, 0, 0, 0, 0, iif(NEW.kept, 1, -1))
    ON CONFLICT (item_id, dir_id) DO UPDATE SET kept_files = kept_files + excluded.kept_files;
    DELETE FROM kept_files WHERE file_id = NEW.file_id AND NOT NEW.kept;
    INSERT INTO kept_files (file_id) SELECT NEW.file_id WHERE NEW.kept ON CONFLICT DO NOTHING;
END;

-- Whatever the rule looks at: the status and the content of a file, whether its contents are
-- archived, its earlier versions, and what tapes have under its path.
CREATE TRIGGER files_added_kept AFTER INSERT ON files WHEN NEW.nas <> 0 BEGIN
    INSERT INTO count_kept_files VALUES (NEW.id);
END;

CREATE TRIGGER files_changed_kept AFTER UPDATE OF nas, content_id ON files
WHEN (NEW.nas <> OLD.nas OR NEW.content_id IS NOT OLD.content_id) AND (NEW.nas <> 0 OR OLD.nas <> 0) BEGIN
    INSERT INTO count_kept_files VALUES (NEW.id);
END;

CREATE TRIGGER files_removed_kept AFTER DELETE ON files WHEN OLD.nas <> 0 BEGIN
    INSERT INTO set_kept_files VALUES (OLD.id, OLD.dir_id, 0);
END;

CREATE TRIGGER contents_archived_kept AFTER UPDATE OF archived ON contents WHEN NEW.archived <> OLD.archived BEGIN
    INSERT INTO count_kept_files SELECT f.id FROM files f WHERE f.content_id = NEW.id AND f.nas > 0;
    INSERT INTO count_kept_files SELECT v.file_id FROM past_versions v WHERE v.content_id = NEW.id;
END;

CREATE TRIGGER past_versions_added_kept AFTER INSERT ON past_versions BEGIN
    INSERT INTO count_kept_files VALUES (NEW.file_id);
END;

CREATE TRIGGER past_versions_changed_kept AFTER UPDATE OF file_id, content_id ON past_versions BEGIN
    INSERT INTO count_kept_files VALUES (OLD.file_id);
    INSERT INTO count_kept_files SELECT NEW.file_id WHERE NEW.file_id <> OLD.file_id;
END;

CREATE TRIGGER past_versions_removed_kept AFTER DELETE ON past_versions BEGIN
    INSERT INTO count_kept_files VALUES (OLD.file_id);
END;

CREATE TRIGGER tape_files_added_kept AFTER INSERT ON tape_files WHEN NEW.file_id IS NOT NULL BEGIN
    INSERT INTO count_kept_files VALUES (NEW.file_id);
END;

CREATE TRIGGER tape_files_changed_kept AFTER UPDATE OF file_id, content_id ON tape_files BEGIN
    INSERT INTO count_kept_files SELECT OLD.file_id WHERE OLD.file_id IS NOT NULL;
    INSERT INTO count_kept_files SELECT NEW.file_id WHERE NEW.file_id IS NOT OLD.file_id AND NEW.file_id IS NOT NULL;
END;

CREATE TRIGGER tape_files_removed_kept AFTER DELETE ON tape_files WHEN OLD.file_id IS NOT NULL BEGIN
    INSERT INTO count_kept_files VALUES (OLD.file_id);
END;

CREATE TRIGGER pack_members_added_kept AFTER INSERT ON pack_members BEGIN
    INSERT INTO count_kept_files VALUES (NEW.file_id);
END;

CREATE TRIGGER pack_members_changed_kept AFTER UPDATE OF file_id, content_id ON pack_members BEGIN
    INSERT INTO count_kept_files VALUES (OLD.file_id);
    INSERT INTO count_kept_files SELECT NEW.file_id WHERE NEW.file_id <> OLD.file_id;
END;

CREATE TRIGGER pack_members_removed_kept AFTER DELETE ON pack_members BEGIN
    INSERT INTO count_kept_files VALUES (OLD.file_id);
END;

-- The files of an older catalog. store.Open adds them to the directories.
INSERT INTO kept_files (file_id)
SELECT f.id FROM files f
WHERE f.nas <> 0 AND (
    EXISTS (SELECT 1 FROM past_versions v CROSS JOIN contents c ON c.id = v.content_id WHERE v.file_id = f.id AND c.archived = 1)
    OR EXISTS (SELECT 1 FROM contents c WHERE c.id = f.content_id AND c.archived = 1) AND (f.nas <> 2
        OR EXISTS (SELECT 1 FROM past_versions v WHERE v.file_id = f.id)
        OR EXISTS (SELECT 1 FROM tape_files t WHERE t.content_id = f.content_id AND t.file_id = f.id)
        OR EXISTS (SELECT 1 FROM pack_members m WHERE m.content_id = f.content_id AND m.file_id = f.id)));

INSERT INTO total_changes (item_id, dir_id, files, bytes, unsaved_files, unsaved_bytes, later_files, later_bytes, gone_files, kept_files)
SELECT 0, f.dir_id, 0, 0, 0, 0, 0, 0, 0, count(*) FROM kept_files k CROSS JOIN files f ON f.id = k.file_id
GROUP BY f.dir_id
ON CONFLICT (item_id, dir_id) DO UPDATE SET kept_files = kept_files + excluded.kept_files;
