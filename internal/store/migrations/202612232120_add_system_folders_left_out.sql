-- The folders in which a NAS, Windows and macOS keep what is theirs: bins, snapshots, small
-- pictures and indexes. docs/product.md, "Names that are always left out", says what each
-- of them is. The migration add_left_out_patterns has given the first list to every
-- catalog, so an older one gets these too, but only if its list is still that first one. A
-- list that somebody has changed stays as it is.
INSERT INTO left_out_patterns (position, pattern)
SELECT column1, column2 FROM (VALUES
    (7, '@Recycle/'), (8, '@Recently-Snapshot/'), (9, '.@__thumb/'),
    (10, '#recycle/'), (11, '#snapshot/'), (12, '@eaDir/'), (13, '@tmp/'),
    (14, '.zfs/'), (15, '.recycle/'), (16, '.Recycle.Bin/'),
    (17, '$RECYCLE.BIN/'), (18, 'System Volume Information/'),
    (19, '.Spotlight-V100/'), (20, '.fseventsd/'), (21, '.TemporaryItems/'),
    (22, 'lost+found/'))
WHERE (SELECT count(*) FROM left_out_patterns) = 6
  AND (SELECT count(*) FROM left_out_patterns WHERE (position, pattern) IN (VALUES
    (1, 'node_modules/'), (2, '.cache/'), (3, '.Trash*/'), (4, '*.tmp'), (5, 'Thumbs.db'), (6, '.DS_Store'))) = 6;
