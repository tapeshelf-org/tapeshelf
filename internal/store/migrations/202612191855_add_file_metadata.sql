-- What the user can keep about files besides what the catalog always has; see the package
-- filemeta. Most files of a household share a few owners and types, so each one is here
-- once, and a file has its number.

-- Who a file belongs to, and its permissions. A row is never deleted: there are only as
-- many as a NAS has users and modes.
CREATE TABLE owners (
    id   INTEGER PRIMARY KEY,
    uid  INTEGER NOT NULL,
    gid  INTEGER NOT NULL,
    mode INTEGER NOT NULL, -- the twelve bits of chmod
    UNIQUE (uid, gid, mode)
) STRICT;

-- MIME types, from the first bytes of the contents.
CREATE TABLE content_types (
    id   INTEGER PRIMARY KEY,
    name TEXT    NOT NULL UNIQUE
) STRICT;

-- All extended attributes of a file together. They can be secret, so a row goes with the
-- last file that has it.
CREATE TABLE attribute_sets (
    id         INTEGER PRIMARY KEY,
    hash       INTEGER NOT NULL, -- finds a row without a second copy of it in an index
    attributes BLOB    NOT NULL  -- see filemeta.Attributes.Encode
) STRICT;

CREATE INDEX attribute_sets_by_hash ON attribute_sets (hash);

-- The type depends on nothing but the bytes. NULL means that nobody has looked.
ALTER TABLE contents ADD COLUMN type_id INTEGER REFERENCES content_types (id);

-- As the file was seen last. NULL means that nobody has looked, or that it has none.
ALTER TABLE files ADD COLUMN owner_id INTEGER REFERENCES owners (id);
ALTER TABLE files ADD COLUMN attributes_id INTEGER REFERENCES attribute_sets (id);

-- As the file was when this was its current version.
ALTER TABLE past_versions ADD COLUMN owner_id INTEGER REFERENCES owners (id);
ALTER TABLE past_versions ADD COLUMN attributes_id INTEGER REFERENCES attribute_sets (id);

-- They have only the files with attributes.
CREATE INDEX files_by_attributes ON files (attributes_id) WHERE attributes_id IS NOT NULL;
CREATE INDEX past_versions_by_attributes ON past_versions (attributes_id) WHERE attributes_id IS NOT NULL;

CREATE TRIGGER files_attributes_changed AFTER UPDATE OF attributes_id ON files
WHEN OLD.attributes_id IS NOT NULL AND NEW.attributes_id IS NOT OLD.attributes_id BEGIN
    DELETE FROM attribute_sets WHERE id = OLD.attributes_id
        AND NOT EXISTS (SELECT 1 FROM files WHERE attributes_id = OLD.attributes_id)
        AND NOT EXISTS (SELECT 1 FROM past_versions WHERE attributes_id = OLD.attributes_id);
END;

CREATE TRIGGER files_attributes_removed AFTER DELETE ON files WHEN OLD.attributes_id IS NOT NULL BEGIN
    DELETE FROM attribute_sets WHERE id = OLD.attributes_id
        AND NOT EXISTS (SELECT 1 FROM files WHERE attributes_id = OLD.attributes_id)
        AND NOT EXISTS (SELECT 1 FROM past_versions WHERE attributes_id = OLD.attributes_id);
END;

CREATE TRIGGER past_versions_attributes_changed AFTER UPDATE OF attributes_id ON past_versions
WHEN OLD.attributes_id IS NOT NULL AND NEW.attributes_id IS NOT OLD.attributes_id BEGIN
    DELETE FROM attribute_sets WHERE id = OLD.attributes_id
        AND NOT EXISTS (SELECT 1 FROM files WHERE attributes_id = OLD.attributes_id)
        AND NOT EXISTS (SELECT 1 FROM past_versions WHERE attributes_id = OLD.attributes_id);
END;

CREATE TRIGGER past_versions_attributes_removed AFTER DELETE ON past_versions WHEN OLD.attributes_id IS NOT NULL BEGIN
    DELETE FROM attribute_sets WHERE id = OLD.attributes_id
        AND NOT EXISTS (SELECT 1 FROM files WHERE attributes_id = OLD.attributes_id)
        AND NOT EXISTS (SELECT 1 FROM past_versions WHERE attributes_id = OLD.attributes_id);
END;
