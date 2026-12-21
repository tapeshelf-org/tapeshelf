-- Names that no collection gets, wherever they are: a pattern such as "*.tmp" for files,
-- or "node_modules/" for folders. docs/product.md, "Names that are always left out", has
-- the rules, and internal/collection/patterns.go checks and matches them. The list keeps
-- the order in which the user has put it together, because a file counts for the first
-- pattern that matches it.
CREATE TABLE left_out_patterns (
    position INTEGER PRIMARY KEY,
    pattern  TEXT    NOT NULL UNIQUE
) STRICT;

-- The list of the owner's decision of 2026-12-21, also for a catalog from before it.
INSERT INTO left_out_patterns (position, pattern) VALUES
    (1, 'node_modules/'), (2, '.cache/'), (3, '.Trash*/'), (4, '*.tmp'), (5, 'Thumbs.db'), (6, '.DS_Store');
