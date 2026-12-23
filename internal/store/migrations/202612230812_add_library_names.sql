-- The other names that this library has had, besides catalog_backup.owner. A library that came back
-- from the lists of files alone has a new name, and the tapes from before have the old one in their
-- copies of the catalog. The package recovery uses this table to recognise them.
CREATE TABLE library_names (
    name TEXT PRIMARY KEY
) STRICT, WITHOUT ROWID;
