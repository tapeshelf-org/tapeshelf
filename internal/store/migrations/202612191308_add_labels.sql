-- What the user prints labels on, and which labels were printed. The package
-- label/printing uses the first table, and library the second one.

-- The label sheets that the user has. A kind without a row has the default layout,
-- with the version 1.
CREATE TABLE label_layouts (
    kind      TEXT    PRIMARY KEY, -- cartridge or case
    -- As in label.Layout, in millimetres.
    width     REAL    NOT NULL,
    height    REAL    NOT NULL,
    columns   INTEGER NOT NULL,
    rows      INTEGER NOT NULL,
    top       REAL    NOT NULL,
    "left"    REAL    NOT NULL,
    gap_x     REAL    NOT NULL,
    gap_y     REAL    NOT NULL,
    shift_x   REAL    NOT NULL,
    shift_y   REAL    NOT NULL,
    barcode   INTEGER NOT NULL,
    next_free INTEGER NOT NULL, -- the first label of the sheet that is not used yet
    version   INTEGER NOT NULL
) STRICT;

-- A label belongs to a number and not to a tape, because it can be printed before
-- there is the tape.
CREATE TABLE printed_labels (
    number TEXT NOT NULL, -- as it is on the label: T007 and T0007 are two
    kind   TEXT NOT NULL, -- cartridge or case
    PRIMARY KEY (number, kind)
) STRICT, WITHOUT ROWID;

-- printed_labels has it now. Nothing has ever set it.
ALTER TABLE tapes DROP COLUMN label_printed;
