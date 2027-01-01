-- Since when it is known that a tape has no end of data, as after a power cut while it was written. Nothing
-- may write to such a tape, and it never counts again. NULL means that nobody knows of that, also for every
-- tape from before this migration. It is never taken back: when the cartridge is erased, it becomes another
-- tape, with a row of its own.
ALTER TABLE tapes ADD COLUMN no_end_at INTEGER;
