-- What the files of a collection are, as its exporter says. "Summaries" in AGENTS.md
-- explains who writes these tables, and docs/exporters.md where the texts come from.
--
-- Read the entries of a collection from the view current_summaries, and never from the
-- table: see summary_entries.run.

-- One row for each collection whose exporter was asked, also if it has never answered.
CREATE TABLE summaries (
    collection_id    INTEGER PRIMARY KEY REFERENCES collections (id) ON DELETE CASCADE,
    -- The run whose entries count, and the name of the folder with its pictures and its view,
    -- /data/summaries/<slug>/<run>. 0 while there was no good run.
    run              INTEGER NOT NULL DEFAULT 0,

    -- The last good run.
    at               INTEGER NOT NULL DEFAULT 0,  -- Unix seconds, when the answer was complete
    reason           TEXT    NOT NULL DEFAULT '', -- write or update, as in the request
    took_ms          INTEGER NOT NULL DEFAULT 0,
    address          TEXT    NOT NULL DEFAULT '', -- of the exporter, which can be another one by now
    exporter         TEXT    NOT NULL DEFAULT '', -- the name and the version from the header
    exporter_version TEXT    NOT NULL DEFAULT '',
    generated_at     INTEGER NOT NULL DEFAULT 0,  -- Unix seconds; "at" if the exporter does not say it
    entry_one        TEXT    NOT NULL DEFAULT '', -- what an entry is called, such as 'game'
    entry_many       TEXT    NOT NULL DEFAULT '',
    fields           TEXT    NOT NULL DEFAULT '[]' CHECK (json_valid(fields)), -- how a view shows them, as in the header
    entries          INTEGER NOT NULL DEFAULT 0,  -- stored, without those that were kept from earlier
    kept             INTEGER NOT NULL DEFAULT 0,
    pictures         INTEGER NOT NULL DEFAULT 0,  -- of entries, how many have a picture
    without_path     INTEGER NOT NULL DEFAULT 0,  -- whose path the collection does not have
    left_out         INTEGER NOT NULL DEFAULT 0,  -- that break a rule of the contract
    items_without    INTEGER NOT NULL DEFAULT 0,  -- items of the collection on the NAS without an entry
    text_bytes       INTEGER NOT NULL DEFAULT 0,  -- of all entries, for the room that a copy of the catalog takes on a tape
    problems         TEXT    NOT NULL DEFAULT '[]' CHECK (json_valid(problems)), -- the first 100: line, file, reason
    problem_count    INTEGER NOT NULL DEFAULT 0,

    -- The last run, if it has failed. 0 if it was good.
    failed_at        INTEGER NOT NULL DEFAULT 0,  -- Unix seconds
    failed_reason    TEXT    NOT NULL DEFAULT '', -- write or update
    failed_took_ms   INTEGER NOT NULL DEFAULT 0,
    failure          TEXT    NOT NULL DEFAULT ''  -- why, as a sentence for the user
) STRICT;

-- One file or folder of a collection, and what it is. The texts are in columns, so that a
-- migration can make an index for a search from them.
CREATE TABLE summary_entries (
    id             INTEGER PRIMARY KEY,
    collection_id  INTEGER NOT NULL REFERENCES collections (id) ON DELETE CASCADE,
    -- The run that brought or kept the entry. Those of a new run are written in many short
    -- transactions beside the old ones, and count when summaries.run changes. So other writers
    -- do not wait, and nobody ever sees a part of a run. Rows of another run are rubbish,
    -- which is deleted afterwards and when the server starts.
    run            INTEGER NOT NULL,
    path           TEXT    NOT NULL, -- as files and dirs have it, also if the exporter wrote it in another Unicode form
    -- What the path stands for; one of them is NULL. The entry goes with the row.
    file_id        INTEGER REFERENCES files (id) ON DELETE CASCADE,
    dir_id         INTEGER REFERENCES dirs (id) ON DELETE CASCADE,
    -- 1 if an earlier run brought the entry and the last one does not have it. It stays because
    -- its path is gone from the NAS, and a tape has content of it.
    kept           INTEGER NOT NULL DEFAULT 0,
    title          TEXT    NOT NULL,
    subtitle       TEXT    NOT NULL DEFAULT '',
    year           INTEGER NOT NULL DEFAULT 0, -- 0 for none
    description    TEXT    NOT NULL DEFAULT '',
    picture        TEXT    NOT NULL DEFAULT '', -- its name in the bundle, '' for none
    -- The SHA-256 of the picture as the exporter sent it, and in hexadecimal digits the name
    -- of its file in the folder of the run. NULL if there is none, or none that can be used.
    picture_sha256 BLOB    CHECK (length(picture_sha256) = 32),
    tags           TEXT    NOT NULL DEFAULT '[]' CHECK (json_valid(tags)),   -- a list of texts
    fields         TEXT    NOT NULL DEFAULT '{}' CHECK (json_valid(fields)), -- a text, a number or a list of texts for each name
    links          TEXT    NOT NULL DEFAULT '{}' CHECK (json_valid(links)),  -- an address for each label
    CHECK ((file_id IS NULL) <> (dir_id IS NULL))
) STRICT;

-- The entries of a collection by path, and one of them.
CREATE UNIQUE INDEX summary_entries_by_path ON summary_entries (collection_id, run, path);
-- For the foreign keys, and to find the entries of what a tape has.
CREATE INDEX summary_entries_by_file ON summary_entries (file_id) WHERE file_id IS NOT NULL;
CREATE INDEX summary_entries_by_dir ON summary_entries (dir_id) WHERE dir_id IS NOT NULL;

-- The entries that count.
CREATE VIEW current_summaries AS
SELECT e.* FROM summaries s CROSS JOIN summary_entries e ON e.collection_id = s.collection_id AND e.run = s.run;

-- 1 if a step is done, but not as it should be, and the job went on. The detail says what
-- was wrong.
ALTER TABLE job_steps ADD COLUMN warning INTEGER NOT NULL DEFAULT 0;
