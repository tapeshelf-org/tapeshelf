-- The answers to requests with an Idempotency-Key header, for 24 hours. The
-- package idempotency explains them.
CREATE TABLE idempotency_keys (
    caller       TEXT    NOT NULL, -- whose key it is
    key          TEXT    NOT NULL,
    fingerprint  BLOB    NOT NULL, -- SHA-256 of the request
    created_at   INTEGER NOT NULL, -- Unix seconds
    -- NULL until the answer is stored, and for ever if it cannot be.
    status       INTEGER,
    content_type TEXT    NOT NULL DEFAULT '',
    body         BLOB,
    PRIMARY KEY (caller, key)
) STRICT;

CREATE INDEX idempotency_keys_by_age ON idempotency_keys (created_at);
