-- Where the files of a tape still exist; see internal/catalog/elsewhere.go. Three of the queries
-- ask the same: whether a file of the NAS has the content of a file on the tape now
-- (files.nas = 0), and if not, which other tape has a copy that counts. A part of a file
-- that is larger than a tape is a file here. Keep the three alike.
--
-- Nearly every file is usually still under its path on the NAS, so the two that ask it of every
-- file on the tape leave those out first, and SumOnTape has them in its totals. With two million
-- files, the rest takes too long.

-- All files of a tape together. The last four are about what tape_readings says: how many
-- cannot be read, and how many are behind the last place or were never read back, also not after
-- they were written.
-- name: SumOnTape :one
SELECT count(*) AS files, CAST(coalesce(sum(length), 0) AS INTEGER) AS bytes,
    CAST(coalesce(sum(here = 1), 0) AS INTEGER) AS wrong_files, CAST(coalesce(sum(iif(here = 1, length, 0)), 0) AS INTEGER) AS wrong_bytes,
    CAST(coalesce(sum(here = 2), 0) AS INTEGER) AS unread_files, CAST(coalesce(sum(iif(here = 2, length, 0)), 0) AS INTEGER) AS unread_bytes
FROM (
    SELECT c.size AS length,
        CASE WHEN t.verified_at IS NULL OR r.tape_id IS NULL OR (t.partition, t.start_block, t.id) > (r.partition, r.start_block, r.tape_file) THEN 2
            WHEN EXISTS (SELECT 1 FROM unreadable_files x WHERE x.tape_file = t.id AND x.offset = m.offset) THEN 1
            ELSE 0 END AS here
    FROM tape_files t JOIN pack_members m ON m.pack_id = t.pack_id JOIN contents c ON c.id = m.content_id
    LEFT JOIN tape_readings r ON r.tape_id = t.tape_id
    WHERE t.tape_id = @tape
    UNION ALL
    SELECT t.size,
        CASE WHEN t.verified_at IS NULL OR r.tape_id IS NULL OR (t.partition, t.start_block, t.id) > (r.partition, r.start_block, r.tape_file) THEN 2
            WHEN EXISTS (SELECT 1 FROM unreadable_files x WHERE x.tape_file = t.id AND x.offset = 0) THEN 1
            ELSE 0 END
    FROM tape_files t LEFT JOIN tape_readings r ON r.tape_id = t.tape_id
    WHERE t.tape_id = @tape AND t.content_id IS NOT NULL
);

-- The files that are not as they were under their own path on the NAS: found is -1 if the NAS has
-- the same content under another one, the first other tape that has them, or 0. Those that exist
-- nowhere else are apart by the folder of their path. here is 0 if the file on the tape itself was
-- right, and 1 and 2 as in SumOnTape.
-- name: SumElsewhere :many
SELECT found, only_in, here, count(*) AS files, CAST(sum(length) AS INTEGER) AS bytes
FROM (
    SELECT found, length, here, CASE found WHEN 0 THEN dir_id ELSE 0 END AS only_in
    FROM (
        SELECT o.dir_id, c.size AS length,
            CASE WHEN t.verified_at IS NULL OR r.tape_id IS NULL OR (t.partition, t.start_block, t.id) > (r.partition, r.start_block, r.tape_file) THEN 2
                WHEN EXISTS (SELECT 1 FROM unreadable_files x WHERE x.tape_file = t.id AND x.offset = m.offset) THEN 1
                ELSE 0 END AS here,
            CASE WHEN EXISTS (SELECT 1 FROM files f WHERE f.content_id = m.content_id AND f.nas = 0) THEN -1
            ELSE CAST(coalesce(
                (SELECT min(u.tape_id) FROM tape_files u WHERE u.pack_id = m.pack_id AND u.tape_id <> t.tape_id AND u.readable = 1),
                (SELECT min(u.tape_id) FROM pack_members v JOIN tape_files u ON u.pack_id = v.pack_id
                 WHERE v.content_id = m.content_id AND u.tape_id <> t.tape_id AND u.readable = 1),
                (SELECT min(u.tape_id) FROM tape_files u
                 WHERE u.content_id = m.content_id AND u.tape_id <> t.tape_id AND u.readable = 1 AND u.part_offset = 0 AND u.size = c.size),
                0) AS INTEGER) END AS found
        FROM tape_files t JOIN pack_members m ON m.pack_id = t.pack_id JOIN files o ON o.id = m.file_id JOIN contents c ON c.id = m.content_id
        LEFT JOIN tape_readings r ON r.tape_id = t.tape_id
        WHERE t.tape_id = @tape AND (o.nas <> 0 OR o.content_id IS NOT m.content_id)
        UNION ALL
        SELECT o.dir_id, t.size,
            CASE WHEN t.verified_at IS NULL OR r.tape_id IS NULL OR (t.partition, t.start_block, t.id) > (r.partition, r.start_block, r.tape_file) THEN 2
                WHEN EXISTS (SELECT 1 FROM unreadable_files x WHERE x.tape_file = t.id AND x.offset = 0) THEN 1
                ELSE 0 END,
            CASE WHEN EXISTS (SELECT 1 FROM files f WHERE f.content_id = t.content_id AND f.nas = 0) THEN -1
            ELSE CAST(coalesce(
                (SELECT min(u.tape_id) FROM tape_files u
                 WHERE u.content_id = t.content_id AND u.tape_id <> t.tape_id AND u.readable = 1
                 AND u.part_offset <= t.part_offset AND u.part_offset + u.size >= t.part_offset + t.size),
                (SELECT min(u.tape_id) FROM pack_members v JOIN tape_files u ON u.pack_id = v.pack_id
                 WHERE v.content_id = t.content_id AND u.tape_id <> t.tape_id AND u.readable = 1),
                0) AS INTEGER) END
        FROM tape_files t JOIN files o ON o.id = t.file_id LEFT JOIN tape_readings r ON r.tape_id = t.tape_id
        WHERE t.tape_id = @tape AND t.content_id IS NOT NULL AND (o.nas <> 0 OR o.content_id IS NOT t.content_id)
    )
)
GROUP BY found, only_in, here
ORDER BY found, only_in;

-- The files on a tape of which the NAS has the content only in folders that no scan has seen. unseen has these
-- folders and seen the others, as JSON lists of directories: one can be inside another.
-- name: SumNotSeen :one
WITH RECURSIVE unseen (id) AS (
    SELECT CAST(one.value AS INTEGER) FROM json_each(CAST(@unseen AS TEXT)) one
    UNION
    SELECT d.id FROM unseen CROSS JOIN dirs d ON d.parent_id = unseen.id
    WHERE d.id NOT IN (SELECT one.value FROM json_each(CAST(@seen AS TEXT)) one)
)
SELECT count(*) AS files, CAST(coalesce(sum(length), 0) AS INTEGER) AS bytes
FROM (
    SELECT m.content_id AS content, c.size AS length
    FROM tape_files t JOIN pack_members m ON m.pack_id = t.pack_id JOIN contents c ON c.id = m.content_id WHERE t.tape_id = @tape
    UNION ALL
    SELECT t.content_id, t.size FROM tape_files t WHERE t.tape_id = @tape AND t.content_id IS NOT NULL
) one
WHERE EXISTS (SELECT 1 FROM files f WHERE f.content_id = one.content AND f.nas = 0)
    AND NOT EXISTS (SELECT 1 FROM files f WHERE f.content_id = one.content AND f.nas = 0 AND f.dir_id NOT IN (SELECT id FROM unseen));

-- The files that exist nowhere else, each with the path under which it was written.
-- name: ListNowhereElse :many
SELECT m.file_id, c.size AS length, m.content_id
FROM tape_files t JOIN pack_members m ON m.pack_id = t.pack_id JOIN files o ON o.id = m.file_id JOIN contents c ON c.id = m.content_id
WHERE t.tape_id = @tape AND (o.nas <> 0 OR o.content_id IS NOT m.content_id)
    AND NOT EXISTS (SELECT 1 FROM files f WHERE f.content_id = m.content_id AND f.nas = 0)
    AND NOT EXISTS (SELECT 1 FROM tape_files u WHERE u.pack_id = m.pack_id AND u.tape_id <> t.tape_id AND u.readable = 1)
    AND NOT EXISTS (SELECT 1 FROM pack_members v JOIN tape_files u ON u.pack_id = v.pack_id
        WHERE v.content_id = m.content_id AND u.tape_id <> t.tape_id AND u.readable = 1)
    AND NOT EXISTS (SELECT 1 FROM tape_files u
        WHERE u.content_id = m.content_id AND u.tape_id <> t.tape_id AND u.readable = 1 AND u.part_offset = 0 AND u.size = c.size)
UNION ALL
SELECT t.file_id, t.size, t.content_id
FROM tape_files t JOIN files o ON o.id = t.file_id
WHERE t.tape_id = @tape AND t.content_id IS NOT NULL AND (o.nas <> 0 OR o.content_id IS NOT t.content_id)
    AND NOT EXISTS (SELECT 1 FROM files f WHERE f.content_id = t.content_id AND f.nas = 0)
    AND NOT EXISTS (SELECT 1 FROM tape_files u
        WHERE u.content_id = t.content_id AND u.tape_id <> t.tape_id AND u.readable = 1
        AND u.part_offset <= t.part_offset AND u.part_offset + u.size >= t.part_offset + t.size)
    AND NOT EXISTS (SELECT 1 FROM pack_members v JOIN tape_files u ON u.pack_id = v.pack_id
        WHERE v.content_id = t.content_id AND u.tape_id <> t.tape_id AND u.readable = 1);

-- The versions with a content, without those of files that have moved, whose content is under the new path. past is 1
-- for a version before the current one.
-- name: ListVersionsOfContent :many
SELECT f.id AS file_id, f.n, 0 AS past FROM files f WHERE f.content_id = @content AND f.nas <> 2
UNION ALL
SELECT v.file_id, v.n, 1 FROM past_versions v WHERE v.content_id = @content;

-- How many files ListNowhereElse has without those that some other tapes have too, although these do not count
-- yet. others is a JSON array of their numbers in the table.
-- name: CountNowhereBut :one
SELECT count(*) FROM (
    SELECT 1
    FROM tape_files t JOIN pack_members m ON m.pack_id = t.pack_id JOIN files o ON o.id = m.file_id JOIN contents c ON c.id = m.content_id
    WHERE t.tape_id = @tape AND (o.nas <> 0 OR o.content_id IS NOT m.content_id)
        AND NOT EXISTS (SELECT 1 FROM files f WHERE f.content_id = m.content_id AND f.nas = 0)
        AND NOT EXISTS (SELECT 1 FROM tape_files u WHERE u.pack_id = m.pack_id AND u.tape_id <> t.tape_id AND (u.readable = 1 OR u.tape_id IN (SELECT one.value FROM json_each(CAST(@others AS TEXT)) one)))
        AND NOT EXISTS (SELECT 1 FROM pack_members v JOIN tape_files u ON u.pack_id = v.pack_id
            WHERE v.content_id = m.content_id AND u.tape_id <> t.tape_id AND (u.readable = 1 OR u.tape_id IN (SELECT one.value FROM json_each(CAST(@others AS TEXT)) one)))
        AND NOT EXISTS (SELECT 1 FROM tape_files u
            WHERE u.content_id = m.content_id AND u.tape_id <> t.tape_id AND (u.readable = 1 OR u.tape_id IN (SELECT one.value FROM json_each(CAST(@others AS TEXT)) one)) AND u.part_offset = 0 AND u.size = c.size)
    UNION ALL
    SELECT 1
    FROM tape_files t JOIN files o ON o.id = t.file_id
    WHERE t.tape_id = @tape AND t.content_id IS NOT NULL AND (o.nas <> 0 OR o.content_id IS NOT t.content_id)
        AND NOT EXISTS (SELECT 1 FROM files f WHERE f.content_id = t.content_id AND f.nas = 0)
        AND NOT EXISTS (SELECT 1 FROM tape_files u
            WHERE u.content_id = t.content_id AND u.tape_id <> t.tape_id AND (u.readable = 1 OR u.tape_id IN (SELECT one.value FROM json_each(CAST(@others AS TEXT)) one))
            AND u.part_offset <= t.part_offset AND u.part_offset + u.size >= t.part_offset + t.size)
        AND NOT EXISTS (SELECT 1 FROM pack_members v JOIN tape_files u ON u.pack_id = v.pack_id
            WHERE v.content_id = t.content_id AND u.tape_id <> t.tape_id AND (u.readable = 1 OR u.tape_id IN (SELECT one.value FROM json_each(CAST(@others AS TEXT)) one)))
);

-- The tape can have been made without a collection, and then there is no row.
-- name: GetCollectionOfTape :one
SELECT v.collection_id FROM tapes t JOIN volumes v ON v.id = t.volume_id WHERE t.id = ?;

-- The files that count on a tape and exist nowhere else for certain. That is ListNowhereElse, and every doubt counts
-- as "nowhere else": a file that the NAS has only in a folder of unsure or as one of unsure_files, and one that is
-- only on another tape which must be checked itself. elsewhere is how many of them are here only because of such a
-- doubt. unsure and seen are JSON lists of directories as unseen and seen in SumNotSeen. On a tape that does not count
-- any more, every file that was read back is a file that counts.
-- name: SumOnlyOn :one
WITH RECURSIVE unsure (id) AS (
    SELECT CAST(one.value AS INTEGER) FROM json_each(CAST(@unsure AS TEXT)) one
    UNION
    SELECT d.id FROM unsure CROSS JOIN dirs d ON d.parent_id = unsure.id
    WHERE d.id NOT IN (SELECT one.value FROM json_each(CAST(@seen AS TEXT)) one)
)
SELECT count(*) AS files, CAST(coalesce(sum(length), 0) AS INTEGER) AS bytes, CAST(coalesce(sum(elsewhere), 0) AS INTEGER) AS elsewhere
FROM (
    SELECT c.size AS length,
        EXISTS (SELECT 1 FROM files f WHERE f.content_id = m.content_id AND f.nas = 0)
        OR EXISTS (SELECT 1 FROM pack_members v JOIN tape_files u ON u.pack_id = v.pack_id
            WHERE v.content_id = m.content_id AND u.tape_id <> t.tape_id AND u.readable = 1)
        OR EXISTS (SELECT 1 FROM tape_files u
            WHERE u.content_id = m.content_id AND u.tape_id <> t.tape_id AND u.readable = 1 AND u.part_offset = 0 AND u.size = c.size) AS elsewhere
    FROM tape_files t JOIN tapes p ON p.id = t.tape_id JOIN pack_members m ON m.pack_id = t.pack_id JOIN files o ON o.id = m.file_id JOIN contents c ON c.id = m.content_id
    WHERE t.tape_id = @tape AND iif(p.condition = 'ok', t.readable = 1, t.verified_at IS NOT NULL)
        AND (o.nas <> 0 OR o.content_id IS NOT m.content_id OR o.dir_id IN (SELECT id FROM unsure) OR o.id IN (SELECT one.value FROM json_each(CAST(@unsure_files AS TEXT)) one))
        AND NOT EXISTS (SELECT 1 FROM files f WHERE f.content_id = m.content_id AND f.nas = 0
            AND f.dir_id NOT IN (SELECT id FROM unsure) AND f.id NOT IN (SELECT one.value FROM json_each(CAST(@unsure_files AS TEXT)) one))
        AND NOT EXISTS (SELECT 1 FROM tape_files u WHERE u.pack_id = m.pack_id AND u.tape_id <> t.tape_id AND u.readable = 1
            AND u.tape_id NOT IN (SELECT s.id FROM tapes s WHERE s.suspect_at IS NOT NULL))
        AND NOT EXISTS (SELECT 1 FROM pack_members v JOIN tape_files u ON u.pack_id = v.pack_id
            WHERE v.content_id = m.content_id AND u.tape_id <> t.tape_id AND u.readable = 1
            AND u.tape_id NOT IN (SELECT s.id FROM tapes s WHERE s.suspect_at IS NOT NULL))
        AND NOT EXISTS (SELECT 1 FROM tape_files u
            WHERE u.content_id = m.content_id AND u.tape_id <> t.tape_id AND u.readable = 1 AND u.part_offset = 0 AND u.size = c.size
            AND u.tape_id NOT IN (SELECT s.id FROM tapes s WHERE s.suspect_at IS NOT NULL))
    UNION ALL
    SELECT t.size,
        EXISTS (SELECT 1 FROM files f WHERE f.content_id = t.content_id AND f.nas = 0)
        OR EXISTS (SELECT 1 FROM tape_files u
            WHERE u.content_id = t.content_id AND u.tape_id <> t.tape_id AND u.readable = 1
            AND u.part_offset <= t.part_offset AND u.part_offset + u.size >= t.part_offset + t.size)
        OR EXISTS (SELECT 1 FROM pack_members v JOIN tape_files u ON u.pack_id = v.pack_id
            WHERE v.content_id = t.content_id AND u.tape_id <> t.tape_id AND u.readable = 1)
    FROM tape_files t JOIN tapes p ON p.id = t.tape_id JOIN files o ON o.id = t.file_id
    WHERE t.tape_id = @tape AND t.content_id IS NOT NULL AND iif(p.condition = 'ok', t.readable = 1, t.verified_at IS NOT NULL)
        AND (o.nas <> 0 OR o.content_id IS NOT t.content_id OR o.dir_id IN (SELECT id FROM unsure) OR o.id IN (SELECT one.value FROM json_each(CAST(@unsure_files AS TEXT)) one))
        AND NOT EXISTS (SELECT 1 FROM files f WHERE f.content_id = t.content_id AND f.nas = 0
            AND f.dir_id NOT IN (SELECT id FROM unsure) AND f.id NOT IN (SELECT one.value FROM json_each(CAST(@unsure_files AS TEXT)) one))
        AND NOT EXISTS (SELECT 1 FROM tape_files u
            WHERE u.content_id = t.content_id AND u.tape_id <> t.tape_id AND u.readable = 1
            AND u.part_offset <= t.part_offset AND u.part_offset + u.size >= t.part_offset + t.size
            AND u.tape_id NOT IN (SELECT s.id FROM tapes s WHERE s.suspect_at IS NOT NULL))
        AND NOT EXISTS (SELECT 1 FROM pack_members v JOIN tape_files u ON u.pack_id = v.pack_id
            WHERE v.content_id = t.content_id AND u.tape_id <> t.tape_id AND u.readable = 1
            AND u.tape_id NOT IN (SELECT s.id FROM tapes s WHERE s.suspect_at IS NOT NULL))
);

-- The files that the last check could not read, as in SumElsewhere, but also those that are
-- where they were on the NAS. A part of a file that no single tape has is in a row of its own, because
-- several others together can have it: part is its tape_files.id then, and otherwise 0.
-- name: SumUnreadableElsewhere :many
SELECT found, CAST(CASE WHEN found = 0 THEN part ELSE 0 END AS INTEGER) AS part, count(*) AS files
FROM (
    SELECT 0 AS part, CASE WHEN EXISTS (SELECT 1 FROM files f WHERE f.content_id = m.content_id AND f.nas = 0) THEN -1
        ELSE CAST(coalesce(
            (SELECT min(u.tape_id) FROM tape_files u WHERE u.pack_id = m.pack_id AND u.tape_id <> t.tape_id AND u.readable = 1),
            (SELECT min(u.tape_id) FROM pack_members v JOIN tape_files u ON u.pack_id = v.pack_id
             WHERE v.content_id = m.content_id AND u.tape_id <> t.tape_id AND u.readable = 1),
            (SELECT min(u.tape_id) FROM tape_files u
             WHERE u.content_id = m.content_id AND u.tape_id <> t.tape_id AND u.readable = 1 AND u.part_offset = 0 AND u.size = c.size),
            0) AS INTEGER) END AS found
    FROM unreadable_files x JOIN tape_files t ON t.id = x.tape_file JOIN pack_members m ON m.pack_id = t.pack_id AND m.offset = x.offset
    JOIN contents c ON c.id = m.content_id
    WHERE x.tape_id = @tape
    UNION ALL
    SELECT CASE WHEN t.size < c.size THEN t.id ELSE 0 END, CASE WHEN EXISTS (SELECT 1 FROM files f WHERE f.content_id = t.content_id AND f.nas = 0) THEN -1
        ELSE CAST(coalesce(
            (SELECT min(u.tape_id) FROM tape_files u
             WHERE u.content_id = t.content_id AND u.tape_id <> t.tape_id AND u.readable = 1
             AND u.part_offset <= t.part_offset AND u.part_offset + u.size >= t.part_offset + t.size),
            (SELECT min(u.tape_id) FROM pack_members v JOIN tape_files u ON u.pack_id = v.pack_id
             WHERE v.content_id = t.content_id AND u.tape_id <> t.tape_id AND u.readable = 1),
            0) AS INTEGER) END
    FROM unreadable_files x JOIN tape_files t ON t.id = x.tape_file JOIN contents c ON c.id = t.content_id
    WHERE x.tape_id = @tape
)
GROUP BY 1, 2 ORDER BY 1, 2;
