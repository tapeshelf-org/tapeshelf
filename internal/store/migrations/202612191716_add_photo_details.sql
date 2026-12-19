-- What photos and videos say about themselves. Only contents of collections of the kind
-- Photos have a row, so it costs nothing for other files. The package preview writes it.
CREATE TABLE photo_details (
    content_id  INTEGER PRIMARY KEY REFERENCES contents (id) ON DELETE CASCADE,
    version     INTEGER NOT NULL, -- preview.Version when the file was read
    -- What a clock on the wall showed where the photo was taken, as if it was UTC, in Unix
    -- seconds. So the month does not depend on the time zone of anybody who looks at it.
    taken       INTEGER NOT NULL,
    taken_from  INTEGER NOT NULL CHECK (taken_from BETWEEN 0 AND 2), -- catalog.TakenFrom
    utc_offset  INTEGER,          -- minutes east of UTC; NULL if the file does not say it
    camera      TEXT    NOT NULL DEFAULT '',
    duration_ms INTEGER,          -- only of videos
    -- NULL unless the collection allows positions and the file has one.
    latitude    REAL,
    longitude   REAL,
    with_gps    INTEGER NOT NULL, -- 1 if somebody has looked for a position
    CHECK ((latitude IS NULL) = (longitude IS NULL)),
    CHECK (latitude IS NULL OR with_gps = 1)
) STRICT;
