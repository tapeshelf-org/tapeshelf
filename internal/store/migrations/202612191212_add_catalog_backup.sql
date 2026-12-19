-- What is known about the backups of the catalog on the NAS, in one row. The
-- package catalog/backup explains it.
CREATE TABLE catalog_backup (
    id        INTEGER PRIMARY KEY CHECK (id = 1),
    -- In the names of the backups. An instance deletes only those with its own, and
    -- one that was recovered from a copy of this catalog goes on with them.
    owner     TEXT    NOT NULL,
    dir       TEXT    NOT NULL DEFAULT '', -- the folder with the newest backup
    last_at   INTEGER,                     -- Unix seconds; of the state that the newest backup has
    failed_at INTEGER,                     -- of the last try, if it failed
    problem   TEXT    NOT NULL DEFAULT ''  -- why, for the user
) STRICT;

INSERT INTO catalog_backup (id, owner) VALUES (1, lower(hex(randomblob(4))));
