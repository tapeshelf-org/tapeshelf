-- For the rebuild of a volume; see internal/catalog/missing.go.

-- name: AddMissingEntry :exec
INSERT OR IGNORE INTO missing_files (tape_id, tape_file, offset, own)
SELECT t.tape_id, t.id, coalesce(m.offset, 0), 1 FROM tape_files t LEFT JOIN pack_members m ON m.pack_id = t.pack_id WHERE t.id = ?;

-- state is -1 for all of them. Without own, only what is missing for good is listed.
-- name: ListMissingFiles :many
SELECT u.offset, u.own, u.state, sqlc.embed(t), m.content_id AS member_content, m.file_id AS member_file,
    CAST(EXISTS (SELECT 1 FROM unreadable_files x WHERE x.tape_file = u.tape_file AND x.offset = u.offset) AS INTEGER) AS unreadable
FROM missing_files u JOIN tape_files t ON t.id = u.tape_file
LEFT JOIN pack_members m ON m.pack_id = t.pack_id AND m.offset = u.offset
WHERE u.tape_id = @tape AND u.tape_file >= @file AND (u.tape_file, u.offset) > (@file, @offset)
    AND (CAST(@state AS INTEGER) = -1 OR u.state = @state) AND u.own <= @own
ORDER BY u.tape_file, u.offset LIMIT @count;

-- name: SumMissingFiles :one
SELECT count(*) AS files, CAST(coalesce(sum(CASE WHEN t.pack_id IS NULL THEN t.size ELSE c.size END), 0) AS INTEGER) AS bytes
FROM missing_files u JOIN tape_files t ON t.id = u.tape_file
LEFT JOIN pack_members m ON m.pack_id = t.pack_id AND m.offset = u.offset LEFT JOIN contents c ON c.id = m.content_id
WHERE u.tape_id = @tape AND u.state = @state;

-- name: CountMissingInPack :one
SELECT count(*) AS files, CAST(coalesce(sum(CASE WHEN state = 0 THEN 1 ELSE 0 END), 0) AS INTEGER) AS wanted FROM missing_files WHERE tape_id = ? AND tape_file = ?;

-- name: SetMissingState :exec
UPDATE missing_files SET state = ? WHERE tape_id = ? AND tape_file = ? AND offset = ?;

-- name: ChangeMissingState :exec
UPDATE missing_files SET state = @state WHERE tape_id = @tape AND tape_file = @file AND state IN (sqlc.slice('before'));

-- name: DeleteOwnMissingFiles :exec
DELETE FROM missing_files WHERE tape_id = ? AND own = 1;

-- name: ResetMissingFiles :exec
UPDATE missing_files SET state = 0 WHERE tape_id = ? AND state <> 0;

-- name: DeleteFoundMissingFiles :exec
DELETE FROM missing_files WHERE tape_id = ? AND state = 2;

-- The new tape still lacks them.
-- name: MoveMissingFiles :exec
UPDATE missing_files SET tape_id = @by, own = 0, state = 0 WHERE tape_id = @tape;

-- name: CopyMissingFiles :exec
INSERT OR IGNORE INTO missing_files (tape_id, tape_file, offset)
SELECT CAST(@copy AS INTEGER), m.tape_file, m.offset FROM missing_files m WHERE m.tape_id = @tape AND m.own = 0;

-- What nobody has found for a tape that moves to a new one. The old tape still lacks what it did.
-- name: AddMissingToMoved :exec
INSERT OR IGNORE INTO missing_files (tape_id, tape_file, offset)
SELECT CAST(@by AS INTEGER), m.tape_file, m.offset FROM missing_files m WHERE m.tape_id = @tape AND m.state = 0;

-- Everything on a tape whose content another one does not have yet. The content of a part is told
-- apart by where the part begins and how long it is.
-- name: AddMissingUnlessOn :exec
INSERT OR IGNORE INTO missing_files (tape_id, tape_file, offset, own)
SELECT t.tape_id, t.id, coalesce(m.offset, 0), 1 FROM tape_files t
LEFT JOIN pack_members m ON m.pack_id = t.pack_id LEFT JOIN contents c ON c.id = m.content_id
WHERE t.tape_id = @tape
    AND NOT (coalesce(t.content_id, m.content_id), CASE WHEN t.pack_id IS NULL THEN t.part_offset ELSE 0 END, CASE WHEN t.pack_id IS NULL THEN t.size ELSE c.size END) IN (
        SELECT x.content_id, x.part_offset, x.size FROM tape_files x WHERE x.tape_id = @other AND x.content_id IS NOT NULL
        UNION SELECT n.content_id, 0, k.size FROM tape_files x CROSS JOIN pack_members n ON n.pack_id = x.pack_id CROSS JOIN contents k ON k.id = n.content_id
        WHERE x.tape_id = @other);

-- The contents that a tape has, or lacks itself, and that another one neither has read back nor is
-- known to lack. files is how many these are, also if there are more than count. nobody is a tape on whose
-- list a job has what it has found nowhere, which does not count either, or 0.
-- name: ListNotMoved :many
SELECT content, count(*) OVER () AS files FROM (
    SELECT t.content_id AS content, t.part_offset AS begins, t.size AS bytes FROM tape_files t WHERE t.tape_id = @tape AND t.content_id IS NOT NULL
    UNION SELECT m.content_id, 0, c.size FROM tape_files t CROSS JOIN pack_members m ON m.pack_id = t.pack_id CROSS JOIN contents c ON c.id = m.content_id
        WHERE t.tape_id = @tape
    UNION SELECT coalesce(t.content_id, m.content_id), CASE WHEN t.pack_id IS NULL THEN t.part_offset ELSE 0 END, CASE WHEN t.pack_id IS NULL THEN t.size ELSE c.size END
        FROM missing_files u JOIN tape_files t ON t.id = u.tape_file
        LEFT JOIN pack_members m ON m.pack_id = t.pack_id AND m.offset = u.offset LEFT JOIN contents c ON c.id = m.content_id WHERE u.tape_id = @tape
    EXCEPT SELECT x.content_id, x.part_offset, x.size FROM tape_files x WHERE x.tape_id = @other AND x.content_id IS NOT NULL AND x.verified_at IS NOT NULL
    EXCEPT SELECT n.content_id, 0, k.size FROM tape_files x CROSS JOIN pack_members n ON n.pack_id = x.pack_id CROSS JOIN contents k ON k.id = n.content_id
        WHERE x.tape_id = @other AND x.verified_at IS NOT NULL
    EXCEPT SELECT coalesce(t.content_id, m.content_id), CASE WHEN t.pack_id IS NULL THEN t.part_offset ELSE 0 END, CASE WHEN t.pack_id IS NULL THEN t.size ELSE c.size END
        FROM missing_files u JOIN tape_files t ON t.id = u.tape_file
        LEFT JOIN pack_members m ON m.pack_id = t.pack_id AND m.offset = u.offset LEFT JOIN contents c ON c.id = m.content_id WHERE u.tape_id = @other
    EXCEPT SELECT coalesce(t.content_id, m.content_id), CASE WHEN t.pack_id IS NULL THEN t.part_offset ELSE 0 END, CASE WHEN t.pack_id IS NULL THEN t.size ELSE c.size END
        FROM missing_files u JOIN tape_files t ON t.id = u.tape_file
        LEFT JOIN pack_members m ON m.pack_id = t.pack_id AND m.offset = u.offset LEFT JOIN contents c ON c.id = m.content_id WHERE u.tape_id = @nobody AND u.state = 0)
LIMIT @count;

-- A file that was written with a content, to any tape.
-- name: FindFileWithContent :one
SELECT t.file_id FROM tape_files t WHERE t.content_id = @content AND t.file_id IS NOT NULL
UNION ALL SELECT m.file_id FROM pack_members m WHERE m.content_id = @content LIMIT 1;

-- What an older tape has, or is known to lack, and a tape neither has nor is known to lack, goes on the
-- list of that one while a job moves it. A content that is on the list already is not listed again.
-- name: AddMissingOfOlder :exec
INSERT OR IGNORE INTO missing_files (tape_id, tape_file, offset, own)
SELECT CAST(@tape AS INTEGER), w.tape_file, w.place, 1 FROM (
    SELECT t.id AS tape_file, coalesce(m.offset, 0) AS place, coalesce(t.content_id, m.content_id) AS content,
        CASE WHEN t.pack_id IS NULL THEN t.part_offset ELSE 0 END AS begins, CASE WHEN t.pack_id IS NULL THEN t.size ELSE c.size END AS bytes
        FROM tape_files t LEFT JOIN pack_members m ON m.pack_id = t.pack_id LEFT JOIN contents c ON c.id = m.content_id WHERE t.tape_id = @older
    UNION ALL SELECT u.tape_file, u.offset, coalesce(t.content_id, m.content_id),
        CASE WHEN t.pack_id IS NULL THEN t.part_offset ELSE 0 END, CASE WHEN t.pack_id IS NULL THEN t.size ELSE c.size END
        FROM missing_files u JOIN tape_files t ON t.id = u.tape_file
        LEFT JOIN pack_members m ON m.pack_id = t.pack_id AND m.offset = u.offset LEFT JOIN contents c ON c.id = m.content_id WHERE u.tape_id = @older AND u.own = 0) w
WHERE (w.content, w.begins, w.bytes) NOT IN (
    SELECT x.content_id, x.part_offset, x.size FROM tape_files x WHERE x.tape_id = @tape AND x.content_id IS NOT NULL
    UNION SELECT n.content_id, 0, k.size FROM tape_files x CROSS JOIN pack_members n ON n.pack_id = x.pack_id CROSS JOIN contents k ON k.id = n.content_id
        WHERE x.tape_id = @tape
    UNION SELECT coalesce(t.content_id, m.content_id), CASE WHEN t.pack_id IS NULL THEN t.part_offset ELSE 0 END, CASE WHEN t.pack_id IS NULL THEN t.size ELSE c.size END
        FROM missing_files u JOIN tape_files t ON t.id = u.tape_file
        LEFT JOIN pack_members m ON m.pack_id = t.pack_id AND m.offset = u.offset LEFT JOIN contents c ON c.id = m.content_id WHERE u.tape_id = @tape);

-- How much AddMissingOfOlder would list for all of some older tapes, without what they lack
-- themselves. older is a JSON array of their numbers in the table.
-- name: SumOnOlder :one
SELECT count(*) AS files, CAST(coalesce(sum(bytes), 0) AS INTEGER) AS bytes FROM (
    SELECT t.content_id AS content, t.part_offset AS begins, t.size AS bytes FROM tape_files t WHERE t.tape_id IN (SELECT one.value FROM json_each(CAST(@older AS TEXT)) one) AND t.content_id IS NOT NULL
    UNION SELECT m.content_id, 0, c.size FROM tape_files t CROSS JOIN pack_members m ON m.pack_id = t.pack_id CROSS JOIN contents c ON c.id = m.content_id
        WHERE t.tape_id IN (SELECT one.value FROM json_each(CAST(@older AS TEXT)) one)
    EXCEPT SELECT x.content_id, x.part_offset, x.size FROM tape_files x WHERE x.tape_id = @tape AND x.content_id IS NOT NULL
    EXCEPT SELECT n.content_id, 0, k.size FROM tape_files x CROSS JOIN pack_members n ON n.pack_id = x.pack_id CROSS JOIN contents k ON k.id = n.content_id
        WHERE x.tape_id = @tape
    EXCEPT SELECT coalesce(t.content_id, m.content_id), CASE WHEN t.pack_id IS NULL THEN t.part_offset ELSE 0 END, CASE WHEN t.pack_id IS NULL THEN t.size ELSE c.size END
        FROM missing_files u JOIN tape_files t ON t.id = u.tape_file
        LEFT JOIN pack_members m ON m.pack_id = t.pack_id AND m.offset = u.offset LEFT JOIN contents c ON c.id = m.content_id WHERE u.tape_id = @tape);

-- What some tapes have and another one does not have, by the tapes that have all of it, as a list of their
-- numbers in the table; also those that do not count. others is a JSON array. Many packs are the same on
-- both sides, and then nobody looks into them. EXCEPT leaves few for the searches after it, which also find a
-- file that is in other parts on the other tape. listed says that this one is known to lack it for good.
-- name: SumOnlyBeside :many
WITH theirs AS (
    SELECT t.content_id AS content, t.part_offset AS begins, t.part_offset + t.size AS ends
        FROM json_each(CAST(@others AS TEXT)) one CROSS JOIN tape_files t ON t.tape_id = one.value WHERE t.content_id IS NOT NULL
    UNION SELECT m.content_id, 0, c.size
        FROM json_each(CAST(@others AS TEXT)) one CROSS JOIN tape_files t ON t.tape_id = one.value CROSS JOIN pack_members m ON m.pack_id = t.pack_id CROSS JOIN contents c ON c.id = m.content_id
        WHERE NOT EXISTS (SELECT 1 FROM tape_files x WHERE x.pack_id = t.pack_id AND x.tape_id = @tape)
    EXCEPT SELECT t.content_id, t.part_offset, t.part_offset + t.size FROM tape_files t WHERE t.tape_id = @tape AND t.content_id IS NOT NULL
    EXCEPT SELECT m.content_id, 0, c.size FROM tape_files t CROSS JOIN pack_members m ON m.pack_id = t.pack_id CROSS JOIN contents c ON c.id = m.content_id
        WHERE t.tape_id = @tape AND NOT EXISTS (SELECT 1 FROM json_each(CAST(@others AS TEXT)) one CROSS JOIN tape_files x ON x.pack_id = t.pack_id AND x.tape_id = one.value)
), only_there AS (
    SELECT w.ends - w.begins AS bytes, CAST((SELECT group_concat(h.tape_id) FROM (
            SELECT x.tape_id FROM tape_files x WHERE x.content_id = w.content AND x.part_offset <= w.begins AND x.part_offset + x.size >= w.ends
            UNION SELECT x.tape_id FROM pack_members n CROSS JOIN tape_files x ON x.pack_id = n.pack_id WHERE n.content_id = w.content) h) AS TEXT) AS tapes,
        (w.content, w.begins, w.ends) IN (
            SELECT coalesce(t.content_id, m.content_id), CASE WHEN t.pack_id IS NULL THEN t.part_offset ELSE 0 END, CASE WHEN t.pack_id IS NULL THEN t.part_offset + t.size ELSE c.size END
            FROM missing_files u JOIN tape_files t ON t.id = u.tape_file
            LEFT JOIN pack_members m ON m.pack_id = t.pack_id AND m.offset = u.offset LEFT JOIN contents c ON c.id = m.content_id WHERE u.tape_id = @tape AND u.own = 0) AS listed
    FROM theirs w
    WHERE NOT EXISTS (SELECT 1 FROM tape_files x WHERE x.content_id = w.content AND x.tape_id = @tape AND x.part_offset <= w.begins AND x.part_offset + x.size >= w.ends)
        AND NOT EXISTS (SELECT 1 FROM pack_members n CROSS JOIN tape_files x ON x.pack_id = n.pack_id WHERE n.content_id = w.content AND x.tape_id = @tape)
)
SELECT tapes, CAST(listed AS INTEGER) AS listed, count(*) AS files, CAST(sum(bytes) AS INTEGER) AS bytes FROM only_there GROUP BY tapes, listed;

-- How many contents are on a tape that another one has not read back, also those that it is known to lack.
-- name: CountOnlyThere :one
SELECT count(*) FROM (
    SELECT t.content_id AS content, t.part_offset AS begins, t.size AS bytes FROM tape_files t WHERE t.tape_id = @tape AND t.content_id IS NOT NULL
    UNION SELECT m.content_id, 0, c.size FROM tape_files t CROSS JOIN pack_members m ON m.pack_id = t.pack_id CROSS JOIN contents c ON c.id = m.content_id
        WHERE t.tape_id = @tape
    EXCEPT SELECT x.content_id, x.part_offset, x.size FROM tape_files x WHERE x.tape_id = @other AND x.content_id IS NOT NULL AND x.verified_at IS NOT NULL
    EXCEPT SELECT n.content_id, 0, k.size FROM tape_files x CROSS JOIN pack_members n ON n.pack_id = x.pack_id CROSS JOIN contents k ON k.id = n.content_id
        WHERE x.tape_id = @other AND x.verified_at IS NOT NULL);

-- name: DeleteMissingFiles :exec
DELETE FROM missing_files WHERE tape_id = ?;

-- name: CountMissingFiles :many
SELECT tape_id, count(*) AS files FROM missing_files WHERE own = 0 GROUP BY tape_id;

-- Everything on a tape, a file in a pack for itself, and what of it was read back.
-- name: CountFilesOnTape :one
SELECT CAST(coalesce(sum(n), 0) AS INTEGER) AS files, CAST(coalesce(sum(CASE WHEN verified_at IS NULL THEN 0 ELSE n END), 0) AS INTEGER) AS verified
FROM (SELECT t.verified_at, CASE WHEN t.pack_id IS NULL THEN 1 ELSE (SELECT count(*) FROM pack_members m WHERE m.pack_id = t.pack_id) END AS n
    FROM tape_files t WHERE t.tape_id = @tape);

-- name: GetPack :one
SELECT * FROM packs WHERE id = ?;

-- name: AddMovedPackMember :exec
INSERT INTO pack_members (pack_id, offset, content_id, file_id)
SELECT CAST(@pack AS INTEGER), CAST(@offset AS INTEGER), m.content_id, m.file_id FROM pack_members m WHERE m.pack_id = @old AND m.offset = @old_offset;

-- The first files of the NAS that have one of the contents, as the last scan has seen them. contents is a JSON
-- list. Hundreds of thousands can be the same, such as empty ones, so the limit is for each content.
-- name: ListFilesOnNASWithContents :many
SELECT CAST(one.value AS INTEGER) AS content, f.id FROM json_each(CAST(@contents AS TEXT)) one
CROSS JOIN files f ON f.id IN (SELECT s.id FROM files s WHERE s.content_id = one.value AND s.nas = 0 ORDER BY s.id LIMIT CAST(@at_most AS INTEGER));

-- How many of the missing files that a job has not found yet are on each tape, as far as the last
-- check could read them there. A part of a file counts only if one place has all of it.
-- name: CountMissingOnTapes :many
WITH wanted AS (
    SELECT u.tape_file, u.offset, c.id AS content_id,
        CASE WHEN t.pack_id IS NULL THEN t.part_offset ELSE 0 END AS begins,
        CASE WHEN t.pack_id IS NULL THEN t.part_offset + t.size ELSE c.size END AS ends
    FROM missing_files u JOIN tape_files t ON t.id = u.tape_file
    LEFT JOIN pack_members m ON m.pack_id = t.pack_id AND m.offset = u.offset JOIN contents c ON c.id = coalesce(t.content_id, m.content_id)
    WHERE u.tape_id = @tape AND u.state = 0
), places AS (
    SELECT w.tape_file, w.offset, x.tape_id FROM wanted w CROSS JOIN tape_files x ON x.content_id = w.content_id
    WHERE x.part_offset <= w.begins AND x.part_offset + x.size >= w.ends
        AND NOT EXISTS (SELECT 1 FROM unreadable_files b WHERE b.tape_file = x.id)
    UNION
    SELECT w.tape_file, w.offset, x.tape_id FROM wanted w CROSS JOIN pack_members n ON n.content_id = w.content_id CROSS JOIN tape_files x ON x.pack_id = n.pack_id
    WHERE NOT EXISTS (SELECT 1 FROM unreadable_files b WHERE b.tape_file = x.id AND b.offset = n.offset)
)
SELECT tape_id, count(*) AS files FROM places GROUP BY tape_id;

-- The tapes with a file that the last check could not read. It asks each tape, and not each file.
-- name: ListTapesWithUnreadable :many
SELECT tapes.id FROM tapes WHERE EXISTS (SELECT 1 FROM unreadable_files u WHERE u.tape_id = tapes.id) ORDER BY tapes.id;

-- How many files are left only where the last check could not read them, by the tape that has them there:
-- no job asks for a tape because of these. unread, wanted, beside and sources are JSON arrays of numbers in
-- the table of tapes: whose unreadable files count, the tapes whose files are wanted, with what they lack,
-- those of which the rest is wanted too, and the tapes from which a job would take a file. Of the tape partly,
-- which can be 0, only what its last check has read is there. The search begins with what is unreadable, which
-- is little, and looks for each such content by itself. source is 1 for a file of wanted, and 2 for one of beside.
-- name: CountLeftUnreadable :many
WITH unread AS (
    SELECT u.tape_id, c.id AS content,
        CASE WHEN t.pack_id IS NULL THEN t.part_offset ELSE 0 END AS begins,
        CASE WHEN t.pack_id IS NULL THEN t.part_offset + t.size ELSE c.size END AS ends
    FROM json_each(CAST(@unread AS TEXT)) one CROSS JOIN unreadable_files u ON u.tape_id = one.value CROSS JOIN tape_files t ON t.id = u.tape_file
    LEFT JOIN pack_members m ON m.pack_id = t.pack_id AND m.offset = u.offset CROSS JOIN contents c ON c.id = coalesce(t.content_id, m.content_id)
    WHERE c.size > 0 AND NOT EXISTS (SELECT 1 FROM files f WHERE f.content_id = c.id AND f.nas = 0)
), entries AS (
    SELECT w.tape_id, w.content, x.id AS tape_file, 0 AS place, x.tape_id AS has, x.file_id AS file, x.part_offset AS begins, x.part_offset + x.size AS ends
    FROM unread w CROSS JOIN tape_files x ON x.content_id = w.content WHERE x.part_offset >= w.begins AND x.part_offset + x.size <= w.ends
    UNION ALL
    SELECT w.tape_id, w.content, x.id, n.offset, x.tape_id, n.file_id, 0, c.size
    FROM unread w CROSS JOIN contents c ON c.id = w.content CROSS JOIN pack_members n ON n.content_id = w.content CROSS JOIN tape_files x ON x.pack_id = n.pack_id
    WHERE w.begins = 0 AND w.ends = c.size
), pieces AS (
    SELECT e.tape_id, e.content, e.file, e.begins, e.ends, 1 AS source FROM entries e
    WHERE e.has IN (SELECT one.value FROM json_each(CAST(@wanted AS TEXT)) one)
        OR EXISTS (SELECT 1 FROM missing_files l WHERE l.tape_file = e.tape_file AND l.offset = e.place AND l.tape_id IN (SELECT one.value FROM json_each(CAST(@wanted AS TEXT)) one))
    UNION SELECT e.tape_id, e.content, e.file, e.begins, e.ends, 2 FROM entries e
    WHERE e.has IN (SELECT one.value FROM json_each(CAST(@beside AS TEXT)) one)
        OR EXISTS (SELECT 1 FROM missing_files l WHERE l.tape_file = e.tape_file AND l.offset = e.place AND l.tape_id IN (SELECT one.value FROM json_each(CAST(@beside AS TEXT)) one))
)
SELECT piece.tape_id, count(*) AS files FROM pieces piece
WHERE (piece.source = 1 OR (piece.tape_id, piece.content, piece.begins) NOT IN (SELECT o.tape_id, o.content, o.begins FROM pieces o WHERE o.source = 1))
    AND NOT EXISTS (
        SELECT 1 FROM tape_files x WHERE x.content_id = piece.content AND x.part_offset <= piece.begins AND x.part_offset + x.size >= piece.ends
            AND x.tape_id IN (SELECT one.value FROM json_each(CAST(@sources AS TEXT)) one)
            AND NOT EXISTS (SELECT 1 FROM unreadable_files b WHERE b.tape_file = x.id)
            AND (x.tape_id <> @partly OR x.verified_at IS NOT NULL AND EXISTS (
                SELECT 1 FROM tape_readings r WHERE r.tape_id = x.tape_id AND (x.partition, x.start_block, x.id) <= (r.partition, r.start_block, r.tape_file))))
    AND NOT EXISTS (
        SELECT 1 FROM pack_members n CROSS JOIN tape_files x ON x.pack_id = n.pack_id WHERE n.content_id = piece.content
            AND x.tape_id IN (SELECT one.value FROM json_each(CAST(@sources AS TEXT)) one)
            AND NOT EXISTS (SELECT 1 FROM unreadable_files b WHERE b.tape_file = x.id AND b.offset = n.offset)
            AND (x.tape_id <> @partly OR x.verified_at IS NOT NULL AND EXISTS (
                SELECT 1 FROM tape_readings r WHERE r.tape_id = x.tape_id AND (x.partition, x.start_block, x.id) <= (r.partition, r.start_block, r.tape_file))))
GROUP BY piece.tape_id ORDER BY piece.tape_id;

-- A job that adds to a tape has ended, and some of the files that it has found were read back.
-- name: DeleteMissingThatIsThere :exec
DELETE FROM missing_files AS u WHERE u.tape_id = @tape AND u.state = 2 AND EXISTS (
    SELECT 1 FROM tape_files t LEFT JOIN pack_members m ON m.pack_id = t.pack_id AND m.offset = u.offset
    WHERE t.id = u.tape_file AND (
        EXISTS (SELECT 1 FROM tape_files x WHERE x.content_id = t.content_id AND x.tape_id = u.tape_id AND x.verified_at IS NOT NULL AND x.part_offset = t.part_offset AND x.size = t.size)
        OR EXISTS (SELECT 1 FROM pack_members n CROSS JOIN tape_files x ON x.pack_id = n.pack_id WHERE n.content_id = m.content_id AND x.tape_id = u.tape_id AND x.verified_at IS NOT NULL)));

-- The single files on some tapes, or that these are known to lack, whose paths had several contents. n is the
-- newest version of the file with that content. tapes is a JSON array of their numbers in the table.
-- name: ListSeveralVersions :many
WITH entries AS (
    SELECT t.tape_id AS tape, 0 AS lacks, t.id AS entry
        FROM json_each(CAST(@tapes AS TEXT)) one CROSS JOIN tape_files t ON t.tape_id = one.value WHERE t.file_id IS NOT NULL
    UNION ALL SELECT u.tape_id, 1, u.tape_file FROM json_each(CAST(@tapes AS TEXT)) one CROSS JOIN missing_files u ON u.tape_id = one.value
)
SELECT CAST(e.tape AS INTEGER) AS on_tape, CAST(e.lacks AS INTEGER) AS lacks, sqlc.embed(t), c.size AS whole,
    CAST(CASE WHEN f.content_id = t.content_id THEN f.n
        ELSE coalesce((SELECT max(v.n) FROM past_versions v WHERE v.file_id = f.id AND v.content_id = t.content_id), 0) END AS INTEGER) AS n
FROM entries e CROSS JOIN tape_files t ON t.id = e.entry CROSS JOIN files f ON f.id = t.file_id CROSS JOIN contents c ON c.id = t.content_id
WHERE EXISTS (SELECT 1 FROM past_versions v WHERE v.file_id = f.id);
