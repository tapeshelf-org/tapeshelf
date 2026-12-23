-- Which tapes with snapshots are one chain, and which of them a snapshot needs.
--
-- A chain is a full copy and the snapshots after it that build on it, on one tape or on several
-- that were written one after the other. Each copy of a collection has chains of its own. This is
-- more than add_snapshots says, where the snapshots on one volume are a chain, and the first one
-- on a volume is always a full copy. snapshots.volume_id is still the one volume that has a
-- snapshot, which is the last tape that was written for it, and the view snapshot_tapes still has
-- the tapes that have a snapshot. Neither says what else the snapshot needs.

-- The first tape of its chain, which is the tape itself for a first one. It is set when the tape
-- is formatted and never changes. NULL for a tape that is not for snapshots.
ALTER TABLE tapes ADD COLUMN chain INTEGER REFERENCES tapes (id);

-- Until now every tape was a chain of its own, also one on which no snapshot was completed.
UPDATE tapes SET chain = id
WHERE volume_uuid IS NOT NULL AND volume_id IN (SELECT v.id FROM volumes v JOIN collections c ON c.id = v.collection_id WHERE c.kind = 'snapshot');

-- From which tapes the files of a snapshot are read that is on tape_id. All of them are in the same
-- chain. Each file counts once, for one tape, and counting them again from the files takes seconds.
-- There is always a row for tape_id itself, also if no file is read from it, so a snapshot without
-- rows is an error and not one that needs no tape. A file that copy 2 or 3 lacks is in no row.
CREATE TABLE snapshot_needs (
    snapshot_id INTEGER NOT NULL REFERENCES snapshots (id) ON DELETE CASCADE,
    tape_id     INTEGER NOT NULL REFERENCES tapes (id) ON DELETE CASCADE, -- that has the snapshot
    needs       INTEGER NOT NULL REFERENCES tapes (id) ON DELETE CASCADE, -- the tape with these files
    files       INTEGER NOT NULL,
    bytes       INTEGER NOT NULL, -- that these files have in the snapshot
    PRIMARY KEY (snapshot_id, tape_id, needs)
) STRICT, WITHOUT ROWID;

-- Each snapshot that is there already needs only its own tape. Only one that lacks files has to
-- be counted. Nothing is readable on a tape that does not count any more, so there it matters what was
-- read back once.
INSERT INTO snapshot_needs (snapshot_id, tape_id, needs, files, bytes)
SELECT t.snapshot_id, t.tape_id, t.tape_id, s.files - t.lacks,
    coalesce((SELECT sum(f.bytes) FROM dirs d CROSS JOIN snapshot_folders f ON f.dir_id = d.id
        WHERE d.collection_id = s.collection_id AND d.parent_id IS NULL AND f.snapshot_id <= s.id), 0)
    - iif(t.lacks = 0, 0, coalesce((SELECT sum(x.size) FROM snapshot_files x WHERE x.snapshot_id = s.id AND x.state = 0
        AND NOT EXISTS (SELECT 1 FROM tape_files o WHERE o.content_id = x.content_id AND o.tape_id = t.tape_id
            AND iif(p.condition = 'ok', o.readable = 1, o.verified_at IS NOT NULL))
        AND NOT EXISTS (SELECT 1 FROM pack_members m CROSS JOIN tape_files o ON o.pack_id = m.pack_id
            WHERE m.content_id = x.content_id AND o.tape_id = t.tape_id AND iif(p.condition = 'ok', o.readable = 1, o.verified_at IS NOT NULL))), 0))
FROM snapshot_tapes t JOIN snapshots s ON s.id = t.snapshot_id JOIN tapes p ON p.id = t.tape_id;
