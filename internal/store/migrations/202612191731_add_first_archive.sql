-- The order in which the user wants the collections to go on tape for the first time.
-- Without a row, the order is the one that tapeshelf suggests. The package catalog keeps
-- this table, and the package collection has the rules.
CREATE TABLE first_order (
    turn          INTEGER PRIMARY KEY, -- 1 is the first one; a gap means nothing
    collection_id INTEGER NOT NULL UNIQUE REFERENCES collections (id) ON DELETE CASCADE
) STRICT;

-- It has all active collections or none, whoever changes them: one that is new or is taken
-- back from later comes after all others, and one that is kept for later loses its turn.
CREATE TRIGGER first_order_gets_new AFTER INSERT ON collections
WHEN NEW.state = 'active' AND EXISTS (SELECT 1 FROM first_order) BEGIN
    INSERT INTO first_order (collection_id) VALUES (NEW.id); -- turn is the next number
END;
CREATE TRIGGER first_order_gets_active AFTER UPDATE OF state ON collections
WHEN NEW.state = 'active' AND OLD.state <> 'active' AND EXISTS (SELECT 1 FROM first_order) BEGIN
    INSERT INTO first_order (collection_id) VALUES (NEW.id);
END;
CREATE TRIGGER first_order_is_for_active AFTER UPDATE OF state ON collections WHEN NEW.state <> 'active' BEGIN
    DELETE FROM first_order WHERE collection_id = NEW.id;
END;

-- How many blank tapes are on the shelf. There is no row until somebody has counted them.
-- The package library uses this table.
CREATE TABLE blank_tapes (
    id    INTEGER PRIMARY KEY CHECK (id = 1),
    count INTEGER NOT NULL CHECK (count >= 0)
) STRICT;

-- What the setup has to remember, in one row. The package setup uses this table.
CREATE TABLE setup_state (
    id               INTEGER PRIMARY KEY CHECK (id = 1),
    checklist_hidden INTEGER NOT NULL DEFAULT 0,
    -- the channel of the last test message that got through, or ''
    tested_channel   TEXT    NOT NULL DEFAULT ''
) STRICT;
INSERT INTO setup_state (id) VALUES (1);
