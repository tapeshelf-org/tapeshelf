-- What the user sets for a collection of its kind, such as the item depth, as one
-- JSON object. Its form and its rules belong to the package collection, which adds
-- the default of a setting that is missing here. So a new setting needs no
-- migration, and there are no columns that only one kind uses. Nothing selects
-- collections by a setting.
ALTER TABLE collections ADD COLUMN settings TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(settings));

-- Folders that the user left out on purpose, below TAPESHELF_STORAGE_DIR as in
-- folders.path. "Who a folder belongs to" in AGENTS.md has the rule for folders
-- inside each other.
CREATE TABLE exclusions (
    path TEXT PRIMARY KEY
) STRICT, WITHOUT ROWID;
