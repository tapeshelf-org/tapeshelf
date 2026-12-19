-- The tapes that tapeshelf has written, and the volumes on them. Only the package
-- library uses these two tables, and its package comment explains them.

-- Vol. 1, 2, 3 of a collection, from the moment when a job is going to write them.
-- Whether a volume is open follows from its tapes.
CREATE TABLE volumes (
    id            INTEGER PRIMARY KEY,
    collection_id INTEGER NOT NULL REFERENCES collections (id) ON DELETE CASCADE,
    number        INTEGER NOT NULL CHECK (number > 0),
    UNIQUE (collection_id, number)
) STRICT;

-- One row for each tape number: first reserved for a job, then begun, and a tape
-- once it was formatted. From begun_at on, the row stays for ever, whatever happens.
CREATE TABLE tapes (
    id        INTEGER PRIMARY KEY,
    -- T0007 is the prefix T, the number 7 and 4 digits. The settings say nothing about
    -- a tape that has a number. T007 and T0007 would have the same barcode, so the
    -- digits do not make a number different.
    prefix    TEXT    NOT NULL CHECK (length(prefix) BETWEEN 1 AND 2),
    number    INTEGER NOT NULL CHECK (number > 0),
    digits    INTEGER NOT NULL,
    -- NULL when the tape was never formatted and its job has given up.
    volume_id INTEGER REFERENCES volumes (id),
    copy      INTEGER NOT NULL CHECK (copy BETWEEN 1 AND 3),
    -- The job that is going to format the tape. NULL afterwards.
    job_id    INTEGER,
    -- The tape whose place this one takes as soon as it is complete, as in a rebuild.
    -- Until then, both are the same copy of the same volume.
    replaces  INTEGER REFERENCES tapes (id),

    -- Set right before the tape is formatted.
    begun_at   INTEGER, -- Unix seconds
    cartridge  TEXT    NOT NULL DEFAULT '', -- serial number in the chip; '' if it cannot be read
    generation INTEGER NOT NULL DEFAULT 0,
    barcode    TEXT    UNIQUE CHECK (length(barcode) = 8),

    -- Set after it was formatted. The UUID tells this tape from all others, also from
    -- a later one on the same cartridge.
    volume_uuid    TEXT UNIQUE,
    formatted_at   INTEGER,
    used_bytes     INTEGER NOT NULL DEFAULT 0,
    capacity_bytes INTEGER NOT NULL DEFAULT 0,
    written_at     INTEGER, -- the last time
    checked_at     INTEGER, -- when the whole tape was read back the last time
    full_at        INTEGER, -- since then nothing is added any more
    -- Open, full and check due are not here, because they follow from full_at and
    -- from the dates. So a tape that is found again is what it was.
    condition      TEXT    NOT NULL DEFAULT 'ok'
        CHECK (condition IN ('ok', 'lost', 'damaged', 'destroyed', 'replaced', 'retired')),
    replaced_by    INTEGER REFERENCES tapes (id),

    place         TEXT    NOT NULL DEFAULT '', -- id of a place; '' if it is not known
    note          TEXT    NOT NULL DEFAULT '',
    label_printed INTEGER NOT NULL DEFAULT 0,
    version       INTEGER NOT NULL DEFAULT 1, -- of what the user can change: place and note

    UNIQUE (prefix, number),
    CHECK ((begun_at IS NULL) = (barcode IS NULL)),
    CHECK ((formatted_at IS NULL) = (volume_uuid IS NULL)),
    -- Reserved, begun and formatted come in this order.
    CHECK (begun_at IS NOT NULL OR job_id IS NOT NULL AND volume_uuid IS NULL),
    CHECK (volume_uuid IS NULL OR volume_id IS NOT NULL AND job_id IS NULL),
    CHECK (volume_uuid IS NOT NULL OR condition = 'ok' AND full_at IS NULL AND written_at IS NULL)
) STRICT;

-- A job formats one tape after the other.
CREATE UNIQUE INDEX tapes_by_job ON tapes (job_id) WHERE job_id IS NOT NULL;
-- Each copy of a volume is on one tape, and one at most is made to take its place.
CREATE UNIQUE INDEX tapes_by_copy ON tapes (volume_id, copy)
    WHERE condition = 'ok' AND replaces IS NULL AND volume_id IS NOT NULL;
CREATE UNIQUE INDEX tapes_by_replaces ON tapes (replaces) WHERE condition = 'ok' AND replaces IS NOT NULL;
-- A cartridge can have been several tapes, but only the last one can still exist.
CREATE UNIQUE INDEX tapes_by_cartridge ON tapes (cartridge)
    WHERE cartridge <> '' AND volume_uuid IS NOT NULL AND condition IN ('ok', 'lost', 'damaged');

CREATE TRIGGER tapes_stay BEFORE DELETE ON tapes WHEN OLD.begun_at IS NOT NULL BEGIN
    SELECT RAISE(ABORT, 'a tape number that was used is never used again');
END;

CREATE TRIGGER tapes_keep_number BEFORE UPDATE ON tapes
WHEN NEW.id <> OLD.id OR NEW.prefix <> OLD.prefix OR NEW.number <> OLD.number OR NEW.digits <> OLD.digits
    OR OLD.begun_at IS NOT NULL AND (NEW.begun_at IS NOT OLD.begun_at OR NEW.barcode IS NOT OLD.barcode OR NEW.cartridge <> OLD.cartridge)
    OR OLD.volume_uuid IS NOT NULL AND (NEW.volume_uuid IS NOT OLD.volume_uuid OR NEW.volume_id IS NOT OLD.volume_id) BEGIN
    SELECT RAISE(ABORT, 'a tape keeps its number, its cartridge and its volume');
END;

-- tape_files.tape_id refers to tapes since now. A foreign key would need the table
-- built again, and these say more. dir_tapes is filled only from tape_files.
CREATE TRIGGER tape_files_need_an_open_tape BEFORE INSERT ON tape_files BEGIN
    SELECT RAISE(ABORT, 'the tape does not exist, is full or does not count')
    WHERE NOT EXISTS (SELECT 1 FROM tapes
        WHERE id = NEW.tape_id AND volume_uuid IS NOT NULL AND condition = 'ok' AND full_at IS NULL);
    SELECT RAISE(ABORT, 'a tape never holds two collections')
    WHERE (SELECT collection_id FROM volumes WHERE id = (SELECT volume_id FROM tapes WHERE id = NEW.tape_id))
        IS NOT coalesce((SELECT collection_id FROM contents WHERE id = NEW.content_id),
            (SELECT collection_id FROM items WHERE id = (SELECT item_id FROM packs WHERE id = NEW.pack_id)));
END;

CREATE TRIGGER tape_files_keep_their_tape BEFORE UPDATE OF tape_id ON tape_files WHEN NEW.tape_id <> OLD.tape_id BEGIN
    SELECT RAISE(ABORT, 'what is on a tape stays there');
END;
