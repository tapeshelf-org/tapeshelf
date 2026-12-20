-- The last message that each channel was given, also a test, and what became of it. The page
-- Notifications shows it. A message that was still on its way when the process ended is not
-- here, because nobody knows about it. The package notify/notices owns this table.
CREATE TABLE channel_messages (
    channel TEXT    NOT NULL PRIMARY KEY,
    at      INTEGER NOT NULL, -- Unix seconds
    title   TEXT    NOT NULL,
    status  TEXT    NOT NULL CHECK (status IN ('sent', 'partly_sent', 'failed')),
    detail  TEXT    NOT NULL  -- what answered, without any secret
) STRICT, WITHOUT ROWID;
