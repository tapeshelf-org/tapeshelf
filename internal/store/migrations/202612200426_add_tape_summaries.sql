-- The tapes that have a summary of the files on them in /_tapeshelf/summary/. One that was full
-- before its collection had an exporter has none, and nothing can be added to it.
CREATE TABLE tape_summaries (
    tape_id      INTEGER PRIMARY KEY REFERENCES tapes (id) ON DELETE CASCADE,
    generated_at INTEGER NOT NULL, -- when the exporter made what the tape has; Unix seconds
    entries      INTEGER NOT NULL  -- how many files and folders the tape has one for
) STRICT;
