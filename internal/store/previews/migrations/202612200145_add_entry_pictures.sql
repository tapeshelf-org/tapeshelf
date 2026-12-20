-- The pictures of the entries that exporters describe; see "Summaries" in AGENTS.md. They
-- have tables of their own: the same bytes can be a photo in a collection and a picture of
-- an entry, and whoever deletes the one knows nothing of the other.

-- What came of each picture of an exporter in each collection. The pictures themselves are
-- in another table, so that going through this one is quick.
CREATE TABLE entry_pictures (
    collection_id INTEGER NOT NULL, -- in the catalog
    sha256        BLOB    NOT NULL CHECK (length(sha256) = 32), -- of what the exporter has sent
    version       INTEGER NOT NULL, -- preview.Version when it was tried the last time
    run           INTEGER NOT NULL, -- of the exporter, from whose answer it was tried the last time
    tries         INTEGER NOT NULL, -- how often this version has failed, or 0
    name          TEXT    NOT NULL DEFAULT '', -- in the bundle, only after a failure
    failure       TEXT,             -- why it did not work, or NULL
    -- NULL if there is none. After a failure this can still be the one of an older version.
    image_id      INTEGER,
    bytes         INTEGER NOT NULL DEFAULT 0, -- of the picture
    PRIMARY KEY (collection_id, sha256)
) STRICT, WITHOUT ROWID;

-- The contents without a picture, for the state of a summary.
CREATE INDEX entry_pictures_failed ON entry_pictures (collection_id) WHERE failure IS NOT NULL AND image_id IS NULL;

CREATE TABLE entry_images (
    id   INTEGER PRIMARY KEY,
    jpeg BLOB NOT NULL
) STRICT;

-- A picture that no row has any more goes.
CREATE TRIGGER entry_pictures_replaced AFTER UPDATE OF image_id ON entry_pictures
WHEN OLD.image_id IS NOT NULL AND OLD.image_id IS NOT NEW.image_id BEGIN
    DELETE FROM entry_images WHERE id = OLD.image_id;
END;

CREATE TRIGGER entry_pictures_removed AFTER DELETE ON entry_pictures WHEN OLD.image_id IS NOT NULL BEGIN
    DELETE FROM entry_images WHERE id = OLD.image_id;
END;
