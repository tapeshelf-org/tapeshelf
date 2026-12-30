-- The tokens that were revoked here. Without them, a computer that still sends such a token would look
-- like one that nobody has seen before, and somebody could accept it; see the package token.
CREATE TABLE revoked_tokens (
    hash       BLOB    NOT NULL PRIMARY KEY, -- as in tokens
    name       TEXT    NOT NULL,             -- the one that it had; a newer token may have the same
    revoked_at INTEGER NOT NULL              -- Unix seconds
) STRICT, WITHOUT ROWID;
