-- What tapeshelf does by itself with the tape in a drive, at most one row for each drive:
--
--   kept     somebody wants this tape to stay in
--   leaving  the drive is about to eject it, so that somebody who begins after a crash knows
--            who has ejected the tape
--   out      tapeshelf has ejected it, and nothing was inserted since
--   stuck    the drive did not give it out
--
-- The package tape/ejecting owns this table.
CREATE TABLE ejections (
    drive     TEXT    NOT NULL PRIMARY KEY, -- serial number
    state     TEXT    NOT NULL CHECK (state IN ('kept', 'leaving', 'out', 'stuck')),
    stay      TEXT    NOT NULL, -- of the tape in the drive
    cartridge TEXT    NOT NULL, -- serial number of the tape, or ''
    tape      TEXT    NOT NULL, -- its number, or '' if it is not in the library
    name      TEXT    NOT NULL, -- what the user may know a tape without a number by, or ''
    blank     INTEGER NOT NULL CHECK (blank IN (0, 1)),
    at        INTEGER NOT NULL  -- Unix seconds
) STRICT, WITHOUT ROWID;
