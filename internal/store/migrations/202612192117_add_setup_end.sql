-- When the setup has ended, in Unix seconds. It is NULL while the setup goes on, and then
-- every page leads there. The package setup uses this column.
ALTER TABLE setup_state ADD COLUMN ended_at INTEGER;

-- Nobody has recorded the end until now. Whoever has a collection or a tape has used
-- tapeshelf already, and must not begin again. A drive that was tested, or a folder that was
-- left out, is not enough: that happens before there is anything to write.
UPDATE setup_state SET ended_at = unixepoch()
WHERE EXISTS (SELECT 1 FROM collections) OR EXISTS (SELECT 1 FROM tapes);
