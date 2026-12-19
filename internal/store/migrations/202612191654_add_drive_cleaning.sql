-- When a cleaning cartridge last did its work in the drive while tapeshelf was there.
-- NULL if that has not happened. No drive tells the date.
ALTER TABLE drives ADD COLUMN cleaned_at INTEGER; -- Unix seconds
