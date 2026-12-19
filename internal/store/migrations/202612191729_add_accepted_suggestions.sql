-- The collections that came from a suggestion of tapeshelf. The row goes with the collection.
CREATE TABLE accepted_suggestions (
    collection_id INTEGER PRIMARY KEY REFERENCES collections (id) ON DELETE CASCADE,
    suggestion    TEXT    NOT NULL UNIQUE, -- its id, so that nobody accepts it twice
    details       TEXT    NOT NULL -- why it was made and with which folders, as JSON. Only the package collection looks into it
) STRICT;
