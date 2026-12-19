-- The colour of the collection on its labels, as a name of the palette in
-- internal/label/colour.go. The package collection chooses and checks it, so a
-- new colour needs no migration. Every collection that it stores has one.
ALTER TABLE collections ADD COLUMN color TEXT NOT NULL DEFAULT '';

-- Collections from before get the colours in turn, the oldest first, as if they
-- were created now. From here on only the user changes them.
UPDATE collections SET color =
    CASE (SELECT count(*) FROM collections AS older WHERE older.id < collections.id) % 8
        WHEN 0 THEN 'magenta' WHEN 1 THEN 'blue' WHEN 2 THEN 'orange' WHEN 3 THEN 'violet'
        WHEN 4 THEN 'green' WHEN 5 THEN 'teal' WHEN 6 THEN 'red' ELSE 'gray'
    END;
