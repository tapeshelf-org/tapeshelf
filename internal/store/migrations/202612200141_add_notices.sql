-- What the user is told about, such as one tape that a job needs or one problem. A row
-- stays while that is so, and for a month after it, so nobody is told twice. The package
-- notify/notices owns these tables and says what happens when.
CREATE TABLE notices (
    id            INTEGER PRIMARY KEY,
    event         TEXT    NOT NULL, -- of a rule in the settings, such as 'problem'
    key           TEXT    NOT NULL, -- which one it is, such as 'problem/12'
    job           INTEGER NOT NULL DEFAULT 0, -- that it is about, or 0
    found_at      INTEGER NOT NULL, -- Unix seconds, as all times here
    over_at       INTEGER,          -- NULL while it is so
    -- When the message became due, or the last repetition of it. NULL while it waits, such as
    -- for the end of the quiet hours.
    begun_at      INTEGER,
    loud          INTEGER NOT NULL DEFAULT 0, -- 1 if the message may come in the quiet hours
    snoozed_until INTEGER,          -- when the user wants to be reminded
    -- The last message, and when a channel took it first.
    title         TEXT    NOT NULL DEFAULT '',
    text          TEXT    NOT NULL DEFAULT '',
    link          TEXT    NOT NULL DEFAULT '',
    sent_at       INTEGER
) STRICT;

CREATE UNIQUE INDEX notices_open ON notices (event, key) WHERE over_at IS NULL;

-- What became of the message, or of its last repetition, in each channel of the rule.
CREATE TABLE notice_sends (
    notice  INTEGER NOT NULL REFERENCES notices (id) ON DELETE CASCADE,
    channel TEXT    NOT NULL,
    -- 'sending' is stored before the message leaves. If the process ends before it stores what
    -- came of that, the row stays so, and nobody tries again.
    state   TEXT    NOT NULL CHECK (state IN ('waiting', 'sending', 'sent', 'failed', 'not_configured')),
    tries   INTEGER NOT NULL DEFAULT 0, -- that have failed
    at      INTEGER NOT NULL,           -- of the next try if it waits, and else of the last change
    PRIMARY KEY (notice, channel)
) STRICT, WITHOUT ROWID;

-- What was over before this time is no news. There is no row before the end of the setup.
CREATE TABLE notices_since (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    at INTEGER NOT NULL
) STRICT;
