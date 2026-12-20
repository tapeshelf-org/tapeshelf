-- Which previews are on which tape, so that a picture is deleted here only if it can be
-- loaded back, and how much room the pictures take.

-- The tapes that have previews. The catalog can be replaced by an older backup, and then the
-- number of a row there can be that of another tape. So a tape is known by its volume.
CREATE TABLE tapes (
    id            INTEGER PRIMARY KEY,
    uuid          TEXT    NOT NULL UNIQUE, -- of the LTFS volume
    collection_id INTEGER NOT NULL         -- in the catalog; a tape never gets another one
) STRICT;

-- The previews in the zip files on these tapes. All of a zip file are here, or none.
CREATE TABLE on_tapes (
    sha256 BLOB    NOT NULL CHECK (length(sha256) = 32),
    tape   INTEGER NOT NULL REFERENCES tapes (id),
    zip    INTEGER NOT NULL, -- the number of the file
    -- 1 if the zip file was right when it was read the last time. Otherwise nobody may rely
    -- on it, but it is worth another try.
    good   INTEGER NOT NULL CHECK (good IN (0, 1)),
    PRIMARY KEY (sha256, tape)
) STRICT, WITHOUT ROWID;

-- When the picture was loaded from a tape, or NULL if it was made here. It stays for a while
-- then, whatever the collection keeps.
ALTER TABLE previews ADD COLUMN loaded_at INTEGER;

-- The sum of previews.bytes, because there can be hundreds of thousands.
CREATE TABLE usage (
    collection_id INTEGER PRIMARY KEY,
    bytes         INTEGER NOT NULL
) STRICT;
INSERT INTO usage SELECT collection_id, sum(bytes) FROM previews GROUP BY collection_id;

CREATE TRIGGER previews_added_up AFTER INSERT ON previews BEGIN
    INSERT INTO usage VALUES (NEW.collection_id, NEW.bytes)
    ON CONFLICT (collection_id) DO UPDATE SET bytes = bytes + excluded.bytes;
END;

CREATE TRIGGER previews_changed_up AFTER UPDATE OF bytes ON previews WHEN NEW.bytes <> OLD.bytes BEGIN
    UPDATE usage SET bytes = bytes + NEW.bytes - OLD.bytes WHERE collection_id = NEW.collection_id;
END;

CREATE TRIGGER previews_taken_off AFTER DELETE ON previews WHEN OLD.bytes <> 0 BEGIN
    UPDATE usage SET bytes = bytes - OLD.bytes WHERE collection_id = OLD.collection_id;
END;

-- The pictures that somebody has deleted and that still take room. To delete a picture takes
-- much longer than to take it off its row, so that comes when nobody needs the disk.
CREATE TABLE dropped (image_id INTEGER PRIMARY KEY) STRICT;

DROP TRIGGER previews_replaced;
CREATE TRIGGER previews_replaced AFTER UPDATE OF image_id ON previews
WHEN OLD.image_id IS NOT NULL AND NEW.image_id IS NOT NULL AND OLD.image_id <> NEW.image_id BEGIN
    DELETE FROM images WHERE id = OLD.image_id;
END;

CREATE TRIGGER previews_dropped AFTER UPDATE OF image_id ON previews
WHEN OLD.image_id IS NOT NULL AND NEW.image_id IS NULL BEGIN
    INSERT INTO dropped VALUES (OLD.image_id);
END;
