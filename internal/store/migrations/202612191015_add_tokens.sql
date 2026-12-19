-- The API tokens. The package token explains them. A revoked one is deleted.
CREATE TABLE tokens (
    id           TEXT    NOT NULL PRIMARY KEY, -- such as "tok_8fk2m7zp"; not a secret
    name         TEXT    NOT NULL UNIQUE,
    scope        TEXT    NOT NULL,             -- the largest one that it has
    hash         BLOB    NOT NULL UNIQUE,      -- SHA-256 of the secret
    created_at   INTEGER NOT NULL,             -- Unix seconds
    last_used_at INTEGER                       -- up to a minute old; NULL before the first use
) STRICT, WITHOUT ROWID;
