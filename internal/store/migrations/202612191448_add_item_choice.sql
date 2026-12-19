-- What goes on tape is chosen item by item. "Choosing what goes on tape" in
-- docs/product.md has the rules, and "Catalog" in AGENTS.md how this is kept.
--
-- Until now, everything on the NAS that no readable tape has was "waiting". From now on
-- that is "unsaved", and it waits only if its item is not kept for later.

-- total_changes gets another shape. The triggers that fill it are at the end.
DROP TRIGGER files_added;
DROP TRIGGER files_changed;
DROP TRIGGER files_removed;
DROP TRIGGER contents_archived;
DROP TRIGGER items_removed;
DROP TABLE total_changes;
DROP INDEX items_waiting;

-- What has still to be added to the totals of a directory, of all directories
-- above it and of an item. Triggers collect it here, and store.WriteTx adds it
-- once before it commits, so this is empty for readers. Adding it for each file
-- would take most of the time of a scan.
CREATE TABLE total_changes (
    item_id       INTEGER NOT NULL, -- 0 for none
    dir_id        INTEGER NOT NULL,
    files         INTEGER NOT NULL,
    bytes         INTEGER NOT NULL,
    unsaved_files INTEGER NOT NULL, -- on the NAS and on no readable tape
    unsaved_bytes INTEGER NOT NULL,
    later_files   INTEGER NOT NULL, -- of these, the ones of an item that is kept for later
    later_bytes   INTEGER NOT NULL,
    gone_files    INTEGER NOT NULL,
    changed       INTEGER NOT NULL DEFAULT 0, -- the newest time of modification
    -- Only with item_id 0: how many items have got another state.
    items         INTEGER NOT NULL DEFAULT 0,
    waiting_items INTEGER NOT NULL DEFAULT 0,
    later_items   INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (item_id, dir_id)
) STRICT, WITHOUT ROWID;

ALTER TABLE items RENAME COLUMN waiting_files TO unsaved_files;
ALTER TABLE items RENAME COLUMN waiting_bytes TO unsaved_bytes;

-- 1 while the item is kept for later. Only store.Choose changes it, because the totals of
-- the directories depend on it.
ALTER TABLE items ADD COLUMN later INTEGER NOT NULL DEFAULT 0;

-- The scan that made the item, as long as its choice can still be that of the items from
-- which the same scan finds files moved into it.
ALTER TABLE items ADD COLUMN made_by INTEGER;

-- The directory that shows the item in a list: the one above dir_id if the item is dir_id.
ALTER TABLE items ADD COLUMN folder_id INTEGER NOT NULL DEFAULT 0;

-- The newest time of modification that a file of the item ever had, in nanoseconds.
ALTER TABLE items ADD COLUMN changed INTEGER NOT NULL DEFAULT 0;

-- This is the only definition of what waits: 0 waits for a tape, 1 is kept for later, 2
-- has nothing that no tape has, and 3 has no file on the NAS. A file without an item waits.
ALTER TABLE items ADD COLUMN state INTEGER NOT NULL GENERATED ALWAYS AS (iif(files = 0, 3, iif(unsaved_files = 0, 2, later))) VIRTUAL;
ALTER TABLE items ADD COLUMN waiting_files INTEGER NOT NULL GENERATED ALWAYS AS (iif(state = 0, unsaved_files, 0)) VIRTUAL;
ALTER TABLE items ADD COLUMN waiting_bytes INTEGER NOT NULL GENERATED ALWAYS AS (iif(state = 0, unsaved_bytes, 0)) VIRTUAL;
ALTER TABLE items ADD COLUMN later_files INTEGER NOT NULL GENERATED ALWAYS AS (iif(state = 1, unsaved_files, 0)) VIRTUAL;
ALTER TABLE items ADD COLUMN later_bytes INTEGER NOT NULL GENERATED ALWAYS AS (iif(state = 1, unsaved_bytes, 0)) VIRTUAL;

-- waiting_files and waiting_bytes of a directory keep their names, and do not contain what
-- is kept for later. So later_files is the rest of what is unsaved.
ALTER TABLE dirs ADD COLUMN later_files INTEGER NOT NULL DEFAULT 0;
ALTER TABLE dirs ADD COLUMN later_bytes INTEGER NOT NULL DEFAULT 0;
-- The items with files on the NAS that are the directory or below it, and how many of them
-- are in the states 0 and 1.
ALTER TABLE dirs ADD COLUMN items INTEGER NOT NULL DEFAULT 0;
ALTER TABLE dirs ADD COLUMN waiting_items INTEGER NOT NULL DEFAULT 0;
ALTER TABLE dirs ADD COLUMN later_items INTEGER NOT NULL DEFAULT 0;

UPDATE items SET folder_id = iif(name = '', coalesce((SELECT d.parent_id FROM dirs d WHERE d.id = items.dir_id), dir_id), dir_id);

-- These two update every row that they name. sqlc does not know UPDATE FROM.
INSERT INTO items (id, collection_id, dir_id, name, changed)
SELECT i.id, i.collection_id, i.dir_id, i.name, max(f.mtime)
FROM files f JOIN items i ON i.id = f.item_id
WHERE true GROUP BY i.id
ON CONFLICT (id) DO UPDATE SET changed = max(excluded.changed, 0);

INSERT INTO dirs (id, parent_id, collection_id, name, items, waiting_items)
SELECT d.id, d.parent_id, d.collection_id, d.name, sums.items, sums.waiting FROM (
    WITH RECURSIVE up (id, items, waiting) AS (
        SELECT dir_id, count(*), sum(state = 0) FROM items WHERE files > 0 GROUP BY dir_id
        UNION ALL
        SELECT d.parent_id, up.items, up.waiting FROM up JOIN dirs d ON d.id = up.id WHERE d.parent_id IS NOT NULL)
    SELECT id, sum(items) AS items, sum(waiting) AS waiting FROM up GROUP BY id) sums
JOIN dirs d ON d.id = sums.id
WHERE true
ON CONFLICT (id) DO UPDATE SET items = excluded.items, waiting_items = excluded.waiting_items;

CREATE INDEX items_waiting ON items (collection_id) WHERE state = 0;
-- Without the state: moving the entries would be most of the time that a choice for a
-- million items takes, and nobody else can write meanwhile.
CREATE INDEX items_in_folder ON items (folder_id, changed);

CREATE TRIGGER files_added AFTER INSERT ON files BEGIN
    SELECT RAISE(ABORT, 'files.item_id refers to a missing item')
    WHERE NEW.item_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM items WHERE id = NEW.item_id);

    INSERT INTO total_changes (item_id, dir_id, files, bytes, unsaved_files, unsaved_bytes, later_files, later_bytes, gone_files, changed)
    SELECT coalesce(NEW.item_id, 0), NEW.dir_id, present, present * NEW.size, unsaved, unsaved * NEW.size,
        unsaved * later, unsaved * later * NEW.size, 1 - present, NEW.mtime
    FROM (SELECT NEW.nas = 0 AS present,
                 NEW.nas = 0 AND NOT coalesce((SELECT archived FROM contents WHERE id = NEW.content_id), 0) AS unsaved,
                 coalesce((SELECT later FROM items WHERE id = NEW.item_id), 0) AS later)
    WHERE true
    ON CONFLICT (item_id, dir_id) DO UPDATE SET
        files = files + excluded.files, bytes = bytes + excluded.bytes,
        unsaved_files = unsaved_files + excluded.unsaved_files, unsaved_bytes = unsaved_bytes + excluded.unsaved_bytes,
        later_files = later_files + excluded.later_files, later_bytes = later_bytes + excluded.later_bytes,
        gone_files = gone_files + excluded.gone_files, changed = max(changed, excluded.changed);
END;

CREATE TRIGGER files_changed AFTER UPDATE OF nas, size, content_id, item_id ON files BEGIN
    SELECT RAISE(ABORT, 'files.item_id refers to a missing item')
    WHERE NEW.item_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM items WHERE id = NEW.item_id);

    INSERT INTO total_changes (item_id, dir_id, files, bytes, unsaved_files, unsaved_bytes, later_files, later_bytes, gone_files, changed)
    SELECT item_id, NEW.dir_id, sign * present, sign * present * size, sign * unsaved, sign * unsaved * size,
        sign * unsaved * later, sign * unsaved * later * size, sign * (1 - present), changed
    FROM (SELECT -1 AS sign, coalesce(OLD.item_id, 0) AS item_id, OLD.size AS size, OLD.nas = 0 AS present,
                 OLD.nas = 0 AND NOT coalesce((SELECT archived FROM contents WHERE id = OLD.content_id), 0) AS unsaved,
                 coalesce((SELECT later FROM items WHERE id = OLD.item_id), 0) AS later, 0 AS changed
          UNION ALL
          SELECT 1, coalesce(NEW.item_id, 0), NEW.size, NEW.nas = 0,
                 NEW.nas = 0 AND NOT coalesce((SELECT archived FROM contents WHERE id = NEW.content_id), 0),
                 coalesce((SELECT later FROM items WHERE id = NEW.item_id), 0), NEW.mtime)
    WHERE true
    ON CONFLICT (item_id, dir_id) DO UPDATE SET
        files = files + excluded.files, bytes = bytes + excluded.bytes,
        unsaved_files = unsaved_files + excluded.unsaved_files, unsaved_bytes = unsaved_bytes + excluded.unsaved_bytes,
        later_files = later_files + excluded.later_files, later_bytes = later_bytes + excluded.later_bytes,
        gone_files = gone_files + excluded.gone_files, changed = max(changed, excluded.changed);
END;

CREATE TRIGGER files_removed AFTER DELETE ON files BEGIN
    INSERT INTO total_changes (item_id, dir_id, files, bytes, unsaved_files, unsaved_bytes, later_files, later_bytes, gone_files)
    SELECT coalesce(OLD.item_id, 0), OLD.dir_id, -present, -present * OLD.size, -unsaved, -unsaved * OLD.size,
        -unsaved * later, -unsaved * later * OLD.size, present - 1
    FROM (SELECT OLD.nas = 0 AS present,
                 OLD.nas = 0 AND NOT coalesce((SELECT archived FROM contents WHERE id = OLD.content_id), 0) AS unsaved,
                 coalesce((SELECT later FROM items WHERE id = OLD.item_id), 0) AS later)
    WHERE true
    ON CONFLICT (item_id, dir_id) DO UPDATE SET
        files = files + excluded.files, bytes = bytes + excluded.bytes,
        unsaved_files = unsaved_files + excluded.unsaved_files, unsaved_bytes = unsaved_bytes + excluded.unsaved_bytes,
        later_files = later_files + excluded.later_files, later_bytes = later_bytes + excluded.later_bytes,
        gone_files = gone_files + excluded.gone_files;
END;

CREATE TRIGGER contents_archived AFTER UPDATE OF archived ON contents
WHEN NEW.archived <> OLD.archived BEGIN
    UPDATE collections SET on_tape_bytes = on_tape_bytes + (NEW.archived - OLD.archived) * NEW.size
    WHERE id = NEW.collection_id;

    INSERT INTO total_changes (item_id, dir_id, files, bytes, unsaved_files, unsaved_bytes, later_files, later_bytes, gone_files)
    SELECT item, dir_id, 0, 0, sign, sign * size, sign * later, sign * later * size, 0
    FROM (SELECT coalesce(f.item_id, 0) AS item, f.dir_id, f.size, OLD.archived - NEW.archived AS sign,
                 coalesce((SELECT i.later FROM items i WHERE i.id = f.item_id), 0) AS later
          FROM files f WHERE f.content_id = NEW.id AND f.nas = 0)
    WHERE true
    ON CONFLICT (item_id, dir_id) DO UPDATE SET
        unsaved_files = unsaved_files + excluded.unsaved_files, unsaved_bytes = unsaved_bytes + excluded.unsaved_bytes,
        later_files = later_files + excluded.later_files, later_bytes = later_bytes + excluded.later_bytes;
END;

-- For the number of items in each state below a directory. It does not run when the choice
-- changes: store.Choose can do that for many items at once.
CREATE TRIGGER items_state AFTER UPDATE OF files, unsaved_files ON items WHEN NEW.state <> OLD.state BEGIN
    INSERT INTO total_changes (item_id, dir_id, files, bytes, unsaved_files, unsaved_bytes, later_files, later_bytes, gone_files,
        items, waiting_items, later_items)
    VALUES (0, NEW.dir_id, 0, 0, 0, 0, 0, 0, 0,
        (NEW.state <> 3) - (OLD.state <> 3), (NEW.state = 0) - (OLD.state = 0), (NEW.state = 1) - (OLD.state = 1))
    ON CONFLICT (item_id, dir_id) DO UPDATE SET
        items = items + excluded.items, waiting_items = waiting_items + excluded.waiting_items, later_items = later_items + excluded.later_items;
END;

CREATE TRIGGER items_removed BEFORE DELETE ON items BEGIN
    SELECT RAISE(ABORT, 'the item still has files')
    WHERE OLD.files + OLD.gone_files
        + coalesce((SELECT sum(files + gone_files) FROM total_changes WHERE item_id = OLD.id), 0) <> 0;
    UPDATE collections SET items = items - 1 WHERE id = OLD.collection_id AND OLD.files > 0;
    INSERT INTO total_changes (item_id, dir_id, files, bytes, unsaved_files, unsaved_bytes, later_files, later_bytes, gone_files,
        items, waiting_items, later_items)
    SELECT 0, OLD.dir_id, 0, 0, 0, 0, 0, 0, 0, -1, -(OLD.state = 0), -(OLD.state = 1)
    WHERE OLD.state <> 3
    ON CONFLICT (item_id, dir_id) DO UPDATE SET
        items = items + excluded.items, waiting_items = waiting_items + excluded.waiting_items, later_items = later_items + excluded.later_items;
END;
