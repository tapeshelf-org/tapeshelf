-- What the package collection needs to keep the items current. "Items" in AGENTS.md
-- explains it.

-- How often something has changed on which the items depend, such as a marker, since
-- the files were put into their items the last time. It is 1 for the collections of an
-- older catalog, whose files have no items yet.
ALTER TABLE collections ADD COLUMN items_behind INTEGER NOT NULL DEFAULT 1;

-- The rows of tape_files with something of the item, kept by triggers. An item that has
-- any keeps its files.
ALTER TABLE items ADD COLUMN written INTEGER NOT NULL DEFAULT 0;

-- It updates every item that it names. sqlc does not know UPDATE FROM.
INSERT INTO items (id, collection_id, dir_id, name, written)
SELECT i.id, i.collection_id, i.dir_id, i.name, count(*) FROM (
    SELECT p.item_id FROM tape_files t JOIN packs p ON p.id = t.pack_id
    UNION ALL
    SELECT f.item_id FROM tape_files t JOIN files f ON f.id = t.file_id) entries
JOIN items i ON i.id = entries.item_id
WHERE true GROUP BY i.id
ON CONFLICT (id) DO UPDATE SET written = excluded.written;

CREATE TRIGGER items_written AFTER INSERT ON tape_files BEGIN
    UPDATE items SET written = written + 1
    WHERE id = coalesce((SELECT item_id FROM packs WHERE id = NEW.pack_id), (SELECT item_id FROM files WHERE id = NEW.file_id));
END;

CREATE TRIGGER items_not_written AFTER DELETE ON tape_files BEGIN
    UPDATE items SET written = max(written - 1, 0)
    WHERE id = coalesce((SELECT item_id FROM packs WHERE id = OLD.pack_id), (SELECT item_id FROM files WHERE id = OLD.file_id));
END;

-- The name is catalog.Marker. An older version of a marker is none, and neither is one
-- that is gone.
CREATE TRIGGER marker_added AFTER INSERT ON files WHEN NEW.name = '.tapeshelf-item' AND NEW.nas = 0 BEGIN
    UPDATE collections SET items_behind = items_behind + 1 WHERE id = (SELECT collection_id FROM dirs WHERE id = NEW.dir_id);
END;

CREATE TRIGGER marker_changed AFTER UPDATE OF nas ON files
WHEN NEW.name = '.tapeshelf-item' AND (NEW.nas = 0) <> (OLD.nas = 0) BEGIN
    UPDATE collections SET items_behind = items_behind + 1 WHERE id = (SELECT collection_id FROM dirs WHERE id = NEW.dir_id);
END;

CREATE TRIGGER marker_removed AFTER DELETE ON files WHEN OLD.name = '.tapeshelf-item' AND OLD.nas = 0 BEGIN
    UPDATE collections SET items_behind = items_behind + 1 WHERE id = (SELECT collection_id FROM dirs WHERE id = OLD.dir_id);
END;

-- collections.items counts the items with files on the NAS, as the folders do. An item
-- that was renamed or deleted leaves a row behind, because files keep their rows.
DROP TRIGGER items_added;
DROP TRIGGER items_removed;

CREATE TRIGGER items_changed AFTER UPDATE OF files ON items WHEN (NEW.files > 0) <> (OLD.files > 0) BEGIN
    UPDATE collections SET items = items + (NEW.files > 0) - (OLD.files > 0) WHERE id = NEW.collection_id;
END;

CREATE TRIGGER items_removed BEFORE DELETE ON items BEGIN
    SELECT RAISE(ABORT, 'the item still has files')
    WHERE OLD.files + OLD.gone_files
        + coalesce((SELECT sum(files + gone_files) FROM total_changes WHERE item_id = OLD.id), 0) <> 0;
    UPDATE collections SET items = items - 1 WHERE id = OLD.collection_id AND OLD.files > 0;
END;

UPDATE collections SET items = (SELECT count(*) FROM items i WHERE i.collection_id = collections.id AND i.files > 0);
