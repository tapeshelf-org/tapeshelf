-- A check can add the files of a damaged tape too, if the catalog may lack some of them; see
-- internal/library/unlisted.go. They do not count: readable stays 0, as for everything else on such a tape.
DROP TRIGGER tape_files_need_an_open_tape;
CREATE TRIGGER tape_files_need_an_open_tape BEFORE INSERT ON tape_files BEGIN
    SELECT RAISE(ABORT, 'the tape does not exist, is full or does not count')
    WHERE NOT EXISTS (SELECT 1 FROM tapes
        WHERE id = NEW.tape_id AND volume_uuid IS NOT NULL AND full_at IS NULL
            AND (condition = 'ok' OR condition = 'damaged' AND volume_uuid IN (SELECT volume_uuid FROM recovery_tapes)));
    SELECT RAISE(ABORT, 'a tape never holds two collections')
    WHERE (SELECT collection_id FROM volumes WHERE id = (SELECT volume_id FROM tapes WHERE id = NEW.tape_id))
        IS NOT coalesce((SELECT collection_id FROM contents WHERE id = NEW.content_id),
            (SELECT collection_id FROM items WHERE id = (SELECT item_id FROM packs WHERE id = NEW.pack_id)));
END;
