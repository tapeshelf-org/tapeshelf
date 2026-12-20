-- The paper insert that goes around the case of a tape, as a second form besides the
-- sticker. Both have a layout and a row for each label that was printed, with the kinds
-- case and insert.

-- Only for an insert: the width of its spine, and whether the text on it reads from the
-- bottom to the top.
ALTER TABLE label_layouts ADD COLUMN spine REAL NOT NULL DEFAULT 0;
ALTER TABLE label_layouts ADD COLUMN spine_up INTEGER NOT NULL DEFAULT 0;

-- 1 if the tape was full when the label was printed, so that what is on it will not change
-- any more. An insert lists the contents, so one from before is out of date then.
ALTER TABLE printed_labels ADD COLUMN complete INTEGER NOT NULL DEFAULT 0;

-- Which of the two forms the user wants. Without a row, it is the sticker.
CREATE TABLE case_form (
    id   INTEGER PRIMARY KEY CHECK (id = 1),
    kind TEXT    NOT NULL CHECK (kind IN ('case', 'insert'))
) STRICT;
