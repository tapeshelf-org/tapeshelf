-- Entries of one collection with the same group are versions of one thing, such as the files of
-- one game for several regions. '' for none. edition says which version it is.
ALTER TABLE summary_entries ADD COLUMN group_key TEXT NOT NULL DEFAULT '';
ALTER TABLE summary_entries ADD COLUMN edition TEXT NOT NULL DEFAULT '';

-- How many things the entries describe, also the kept ones: all versions of one count as one.
ALTER TABLE summaries ADD COLUMN things INTEGER NOT NULL DEFAULT 0;
UPDATE summaries SET things = entries + kept;

-- The same view, with the new columns.
DROP VIEW current_summaries;
CREATE VIEW current_summaries AS
SELECT e.* FROM summaries s CROSS JOIN summary_entries e ON e.collection_id = s.collection_id AND e.run = s.run;
