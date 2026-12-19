-- The previews of photos and videos, in a database of their own: previews.db. They are
-- larger than the whole catalog and can be made again, so they are in none of its copies.
-- Deleting this file is fine: tapeshelf makes the previews again.
--
-- Nothing refers from the catalog to this database. The other way round, a content is
-- known by its hash, so a row that the catalog does not know any more does no harm.

-- As in the catalog; internal/store/migrate.go writes it.
CREATE TABLE schema_migrations (
    name       TEXT    NOT NULL PRIMARY KEY,
    checksum   TEXT    NOT NULL,
    applied_at INTEGER NOT NULL
) STRICT, WITHOUT ROWID;

-- What came of each content in each collection of the kind Photos. The pictures are in
-- another table, so that going through this one is quick.
CREATE TABLE previews (
    sha256        BLOB    NOT NULL CHECK (length(sha256) = 32),
    collection_id INTEGER NOT NULL, -- in the catalog
    -- What was asked for the last time. Another size or version is a reason to try again.
    px            INTEGER NOT NULL,
    version       INTEGER NOT NULL, -- preview.Version
    made_at       INTEGER NOT NULL, -- Unix seconds
    failure       TEXT,             -- why it did not work, or NULL
    -- NULL if there is no picture here: it never worked, or only a tape has it. After a
    -- failure this can still be the picture from before.
    image_id      INTEGER,
    bytes         INTEGER NOT NULL DEFAULT 0, -- of the picture
    PRIMARY KEY (sha256, collection_id)
) STRICT, WITHOUT ROWID;

CREATE TABLE images (
    id   INTEGER PRIMARY KEY,
    jpeg BLOB NOT NULL
) STRICT;

-- A picture that no row has any more goes.
CREATE TRIGGER previews_replaced AFTER UPDATE OF image_id ON previews
WHEN OLD.image_id IS NOT NULL AND OLD.image_id IS NOT NEW.image_id BEGIN
    DELETE FROM images WHERE id = OLD.image_id;
END;

CREATE TRIGGER previews_removed AFTER DELETE ON previews WHEN OLD.image_id IS NOT NULL BEGIN
    DELETE FROM images WHERE id = OLD.image_id;
END;
