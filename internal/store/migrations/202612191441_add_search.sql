-- The index behind the search by a part of a path. "Search" in AGENTS.md explains it.

-- One row for 64 files whose numbers follow each other, with every piece of three
-- letters that comes up in their paths. It finds blocks in which a file can match, and
-- the files themselves decide. So it needs a few bytes for each file, and a row that is
-- too old does no harm. It keeps only the index and not the text.
CREATE VIRTUAL TABLE search USING fts5 (pieces, content = '', contentless_delete = 1, detail = none, tokenize = 'ascii');

-- sqlc does not know the rowid of such a table. So queries write through this view.
CREATE VIEW search_blocks AS SELECT 0 AS block, '' AS pieces;

CREATE TRIGGER search_blocks_set INSTEAD OF INSERT ON search_blocks BEGIN
    INSERT OR REPLACE INTO search (rowid, pieces) VALUES (NEW.block, NEW.pieces);
END;

-- The number of the first block that has to be put into the index. The files in it and
-- behind it are searched one by one. A catalog from before this migration begins at 1.
CREATE TABLE search_progress (
    next_block INTEGER NOT NULL
) STRICT;

INSERT INTO search_progress VALUES (1);

-- SQLite gives the number of a deleted file to another one if no file has a higher
-- number. Then the block of the new file has to be made again.
CREATE TRIGGER files_added_search AFTER INSERT ON files
WHEN NEW.id <= (SELECT next_block - 1 FROM search_progress) * 64 BEGIN
    UPDATE search_progress SET next_block = (NEW.id + 63) / 64;
END;
