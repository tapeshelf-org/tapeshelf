-- The index behind the search in the summaries. "Summaries" in AGENTS.md explains it.

-- One row for each text that an entry has for the search, with every piece of three letters in
-- it once, as the table search has them for the paths. A new run of an exporter writes all of
-- its entries anew, and an entry that says the same as before keeps its row here.
CREATE VIRTUAL TABLE summary_search USING fts5 (pieces, content = '', contentless_delete = 1, detail = none, tokenize = 'ascii');
-- Otherwise one of many deletions can write the whole index again, and everybody who wants to write
-- waits for it. DropSummaryRuns does it in short steps.
INSERT INTO summary_search (summary_search, rank) VALUES ('deletemerge', 0);

-- sqlc does not know the rowid of such a table. So queries write through this view.
CREATE VIEW summary_search_texts AS SELECT 0 AS id, '' AS pieces;

CREATE TRIGGER summary_search_texts_add INSTEAD OF INSERT ON summary_search_texts BEGIN
    INSERT INTO summary_search (rowid, pieces) VALUES (NEW.id, NEW.pieces);
END;

-- Tells FTS5 to put parts of the index together, and to drop what was deleted. A step writes about
-- as many pages as the number says. A negative number begins with all parts.
CREATE VIEW summary_search_merge AS SELECT 0 AS pages;

CREATE TRIGGER summary_search_merge_add INSTEAD OF INSERT ON summary_search_merge BEGIN
    INSERT INTO summary_search (summary_search, rank) VALUES ('merge', NEW.pages);
END;

-- The row in summary_search, or NULL if the entry is from before this migration and has none yet.
-- The server makes it in the background after it has started.
ALTER TABLE summary_entries ADD COLUMN search_id INTEGER;
-- The title as the entries are sorted by it, without a sign that people do not sort by. '' as
-- long as search_id is NULL.
ALTER TABLE summary_entries ADD COLUMN title_key TEXT NOT NULL DEFAULT '';

CREATE INDEX summary_entries_by_search ON summary_entries (search_id);
CREATE INDEX summary_entries_by_title ON summary_entries (collection_id, run, title_key) WHERE search_id IS NOT NULL;

-- The last entry with a text takes it with it, if it is still there.
CREATE TRIGGER summary_entries_deleted_search AFTER DELETE ON summary_entries
WHEN OLD.search_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM summary_entries e WHERE e.search_id = OLD.search_id) BEGIN
    DELETE FROM summary_search WHERE rowid = OLD.search_id;
END;

CREATE TRIGGER summary_entries_changed_search AFTER UPDATE OF search_id ON summary_entries
WHEN OLD.search_id IS NOT NULL AND OLD.search_id IS NOT NEW.search_id
    AND NOT EXISTS (SELECT 1 FROM summary_entries e WHERE e.search_id = OLD.search_id) BEGIN
    DELETE FROM summary_search WHERE rowid = OLD.search_id;
END;

-- The same view, with the new columns.
DROP VIEW current_summaries;
CREATE VIEW current_summaries AS
SELECT e.* FROM summaries s CROSS JOIN summary_entries e ON e.collection_id = s.collection_id AND e.run = s.run;
