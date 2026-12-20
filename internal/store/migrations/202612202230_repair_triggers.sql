-- The triggers that note in photo_changes which photos may look different, without OR IGNORE.
--
-- A trigger takes over how the statement that started it treats a conflict, and an upsert
-- (ON CONFLICT DO UPDATE) aborts. So OR IGNORE did nothing below SetPhotoDetails: a new date of a
-- photo failed with "UNIQUE constraint failed: photo_changes.file_id" if a file has the photo now
-- and had it before, with another version in between. ON CONFLICT belongs to its own statement,
-- and nothing overrides it. TestTriggersKeepTheirConflicts keeps OR out of all triggers.

DROP TRIGGER files_added_photo;
DROP TRIGGER files_changed_photo;
DROP TRIGGER files_removed_photo;
DROP TRIGGER contents_archived_photo;
DROP TRIGGER photo_details_added;
DROP TRIGGER photo_details_changed;
DROP TRIGGER collections_kind_photos;

-- A file without a change of its own can look different too: one that is gone is shown
-- only as long as no other file has the content that a tape has of it.
CREATE TRIGGER files_added_photo AFTER INSERT ON files
WHEN (SELECT k.kind FROM dirs d JOIN collections k ON k.id = d.collection_id WHERE d.id = NEW.dir_id) = 'photos' BEGIN
    INSERT INTO photo_changes VALUES (NEW.id) ON CONFLICT DO NOTHING;
    INSERT INTO photo_changes SELECT id FROM files WHERE content_id = NEW.content_id AND +nas <> 0 ON CONFLICT DO NOTHING;
    INSERT INTO photo_changes SELECT file_id FROM past_versions WHERE content_id = NEW.content_id ON CONFLICT DO NOTHING;
END;

CREATE TRIGGER files_changed_photo AFTER UPDATE OF nas, n, size, mtime, content_id ON files
WHEN (SELECT k.kind FROM dirs d JOIN collections k ON k.id = d.collection_id WHERE d.id = NEW.dir_id) = 'photos' BEGIN
    INSERT INTO photo_changes VALUES (NEW.id) ON CONFLICT DO NOTHING;
    INSERT INTO photo_changes SELECT id FROM files WHERE content_id IN (OLD.content_id, NEW.content_id) AND +nas <> 0 ON CONFLICT DO NOTHING;
    INSERT INTO photo_changes SELECT file_id FROM past_versions WHERE content_id IN (OLD.content_id, NEW.content_id) ON CONFLICT DO NOTHING;
END;

CREATE TRIGGER files_removed_photo AFTER DELETE ON files
WHEN (SELECT k.kind FROM dirs d JOIN collections k ON k.id = d.collection_id WHERE d.id = OLD.dir_id) = 'photos' BEGIN
    INSERT INTO photo_changes SELECT id FROM files WHERE content_id = OLD.content_id AND +nas <> 0 ON CONFLICT DO NOTHING;
    INSERT INTO photo_changes SELECT file_id FROM past_versions WHERE content_id = OLD.content_id ON CONFLICT DO NOTHING;
END;

-- This runs whenever one copy more or less counts, also if the content was archived
-- before, because an UPDATE names the column then.
CREATE TRIGGER contents_archived_photo AFTER UPDATE OF archived ON contents
WHEN (SELECT kind FROM collections WHERE id = NEW.collection_id) = 'photos' BEGIN
    INSERT INTO photo_changes SELECT id FROM files WHERE content_id = NEW.id ON CONFLICT DO NOTHING;
    INSERT INTO photo_changes SELECT file_id FROM past_versions WHERE content_id = NEW.id ON CONFLICT DO NOTHING;
END;

CREATE TRIGGER photo_details_added AFTER INSERT ON photo_details BEGIN
    INSERT INTO photo_changes SELECT id FROM files WHERE content_id = NEW.content_id ON CONFLICT DO NOTHING;
    INSERT INTO photo_changes SELECT file_id FROM past_versions WHERE content_id = NEW.content_id ON CONFLICT DO NOTHING;
END;

CREATE TRIGGER photo_details_changed AFTER UPDATE OF taken ON photo_details WHEN NEW.taken <> OLD.taken BEGIN
    INSERT INTO photo_changes SELECT id FROM files WHERE content_id = NEW.content_id ON CONFLICT DO NOTHING;
    INSERT INTO photo_changes SELECT file_id FROM past_versions WHERE content_id = NEW.content_id ON CONFLICT DO NOTHING;
END;

CREATE TRIGGER collections_kind_photos AFTER UPDATE OF kind ON collections WHEN NEW.kind <> OLD.kind BEGIN
    DELETE FROM photos WHERE collection_id = OLD.id;
    INSERT INTO photo_changes
    WITH RECURSIVE below (id) AS (
        SELECT d.id FROM dirs d WHERE d.collection_id = NEW.id AND d.parent_id IS NULL
        UNION ALL
        SELECT d.id FROM below JOIN dirs d ON d.parent_id = below.id)
    SELECT f.id FROM below CROSS JOIN files f ON f.dir_id = below.id WHERE NEW.kind = 'photos'
    ON CONFLICT DO NOTHING;
END;

-- Not a matter of conflicts, but found by the same random steps: the file under whose path an empty
-- content is written was counted again after the change, but not before it, if shared_tapes got the
-- content only by this change. Its folder then got the earlier versions of the file twice. Nothing
-- in dir_moved_tapes depends on empty contents, so they are left out now. Apart from that, the trigger
-- is the one of 202612202200_add_moved_tapes.sql.
DROP TRIGGER count_moved_at_place;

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
        SELECT h.file_id FROM here h CROSS JOIN contents c ON c.id = h.content_id
        WHERE c.size > 0 AND EXISTS (SELECT 1 FROM shared_tapes s WHERE s.content_id = h.content_id)
        UNION
        SELECT f.id FROM alone CROSS JOIN files f ON f.content_id = alone.content_id
        UNION
        SELECT v.file_id FROM alone CROSS JOIN past_versions v ON v.content_id = alone.content_id);
END;
