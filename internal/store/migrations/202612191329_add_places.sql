-- Where the tapes are: the places that the user has named, and the trips between
-- them. Only the package library uses these tables, and the comments in its
-- places.go and trips.go explain the rules.

-- Names only, no addresses.
CREATE TABLE places (
    id          INTEGER PRIMARY KEY,
    slug        TEXT    NOT NULL UNIQUE, -- the id in URLs, such as 'family-house'; never changes
    name        TEXT    NOT NULL,
    distance_km INTEGER,                 -- NULL if the user has not said it
    has_drive   INTEGER NOT NULL DEFAULT 0 CHECK (has_drive IN (0, 1)),
    version     INTEGER NOT NULL DEFAULT 1
) STRICT;

-- The drives are all in one place, and new tapes begin there.
CREATE UNIQUE INDEX places_with_drive ON places (has_drive) WHERE has_drive = 1;

INSERT INTO places (slug, name, has_drive) VALUES ('home', 'Home', 1);

-- Until now, PATCH /tapes/{id} accepted the id of any place. 'family-house' becomes
-- "Family house".
INSERT INTO places (slug, name)
SELECT DISTINCT place, upper(substr(place, 1, 1)) || replace(substr(place, 2), '-', ' ')
FROM tapes WHERE place NOT IN ('', 'home') ORDER BY place;

-- A tape whose place nobody has said is where it was written.
UPDATE tapes SET place = 'home' WHERE place = '' AND volume_uuid IS NOT NULL;

-- When somebody has confirmed the place of the tape. NULL if nobody has since it was
-- formatted.
ALTER TABLE tapes ADD COLUMN placed_at INTEGER; -- Unix seconds

CREATE TRIGGER places_with_tapes_stay BEFORE DELETE ON places
WHEN OLD.has_drive = 1 OR EXISTS (SELECT 1 FROM tapes WHERE place = OLD.slug) BEGIN
    SELECT RAISE(ABORT, 'a tape or the drive is there');
END;

-- Where copy 2 and 3 of the volumes of a collection belong. A copy without a row has
-- no such place.
CREATE TABLE copy_places (
    collection_id INTEGER NOT NULL REFERENCES collections (id) ON DELETE CASCADE,
    copy          INTEGER NOT NULL CHECK (copy IN (2, 3)),
    place         TEXT    NOT NULL REFERENCES places (slug),
    PRIMARY KEY (collection_id, copy)
) STRICT, WITHOUT ROWID;

-- The trips that somebody has planned or packed. A proposal has no row. The history
-- keeps the id of a place that was deleted since.
CREATE TABLE trips (
    id         INTEGER PRIMARY KEY,
    from_place TEXT    NOT NULL,
    to_place   TEXT    NOT NULL, -- '' while nobody has chosen it
    day        TEXT    NOT NULL, -- such as '2026-12-24'; '' if there is none
    packed_at  INTEGER,          -- Unix seconds; NULL while it is planned
    version    INTEGER NOT NULL DEFAULT 1
) STRICT;

-- There is one next trip.
CREATE UNIQUE INDEX trips_planned ON trips ((packed_at IS NULL)) WHERE packed_at IS NULL;

-- Whether a trip is over follows from its tapes.
CREATE TABLE trip_tapes (
    trip_id    INTEGER NOT NULL REFERENCES trips (id) ON DELETE CASCADE,
    -- It can be a number that a job has reserved and gives back.
    tape_id    INTEGER NOT NULL REFERENCES tapes (id) ON DELETE CASCADE,
    arrived_at INTEGER, -- Unix seconds; NULL until somebody has confirmed it
    PRIMARY KEY (trip_id, tape_id)
) STRICT, WITHOUT ROWID;

-- The tapes that have something that was not read back yet. Almost every file was, so
-- this index is nearly empty.
CREATE INDEX tape_files_unverified ON tape_files (tape_id) WHERE verified_at IS NULL;
