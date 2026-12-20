-- How many pictures of the last good answer could not be used when it arrived: they were
-- missing, too large or of another type. problems says which ones.
ALTER TABLE summaries ADD COLUMN pictures_left_out INTEGER NOT NULL DEFAULT 0;
