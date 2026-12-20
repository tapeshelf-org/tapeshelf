-- Where the files of a tape still exist; see internal/catalog/elsewhere.go. Both queries
-- ask the same of every file on the tape: whether a file of the NAS has its content now
-- (files.nas = 0), and if not, which other tape has a copy that counts. A part of a file
-- that is larger than a tape is a file here. Keep the two alike.

-- The files together: found is -1 for the NAS, the first other tape that has them, or 0.
-- Those that exist nowhere else are apart by the folder of their path. here is what tape_readings
-- says about the file on the tape itself: 0 if it was right, 1 if it cannot be read, and 2 if
-- it is behind the last place or was never read back, also not after it was written.
-- name: SumElsewhere :many
SELECT found, only_in, here, count(*) AS files, CAST(sum(length) AS INTEGER) AS bytes
FROM (
    SELECT found, length, here,
        CASE found WHEN 0 THEN (SELECT f.dir_id FROM files f WHERE f.id = e.file_id) ELSE 0 END AS only_in
    FROM (
        SELECT m.file_id, c.size AS length,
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
        FROM tape_files t JOIN pack_members m ON m.pack_id = t.pack_id JOIN contents c ON c.id = m.content_id
        LEFT JOIN tape_readings r ON r.tape_id = t.tape_id
        WHERE t.tape_id = @tape
        UNION ALL
        SELECT t.file_id, t.size,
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
        FROM tape_files t LEFT JOIN tape_readings r ON r.tape_id = t.tape_id
        WHERE t.tape_id = @tape AND t.content_id IS NOT NULL
    ) e
)
GROUP BY found, only_in, here
ORDER BY found, only_in;

-- The files that exist nowhere else, each with the path under which it was written.
-- name: ListNowhereElse :many
SELECT m.file_id, c.size AS length
FROM tape_files t JOIN pack_members m ON m.pack_id = t.pack_id JOIN contents c ON c.id = m.content_id
WHERE t.tape_id = @tape
    AND NOT EXISTS (SELECT 1 FROM files f WHERE f.content_id = m.content_id AND f.nas = 0)
    AND NOT EXISTS (SELECT 1 FROM tape_files u WHERE u.pack_id = m.pack_id AND u.tape_id <> t.tape_id AND u.readable = 1)
    AND NOT EXISTS (SELECT 1 FROM pack_members v JOIN tape_files u ON u.pack_id = v.pack_id
        WHERE v.content_id = m.content_id AND u.tape_id <> t.tape_id AND u.readable = 1)
    AND NOT EXISTS (SELECT 1 FROM tape_files u
        WHERE u.content_id = m.content_id AND u.tape_id <> t.tape_id AND u.readable = 1 AND u.part_offset = 0 AND u.size = c.size)
UNION ALL
SELECT t.file_id, t.size
FROM tape_files t
WHERE t.tape_id = @tape AND t.content_id IS NOT NULL
    AND NOT EXISTS (SELECT 1 FROM files f WHERE f.content_id = t.content_id AND f.nas = 0)
    AND NOT EXISTS (SELECT 1 FROM tape_files u
        WHERE u.content_id = t.content_id AND u.tape_id <> t.tape_id AND u.readable = 1
        AND u.part_offset <= t.part_offset AND u.part_offset + u.size >= t.part_offset + t.size)
    AND NOT EXISTS (SELECT 1 FROM pack_members v JOIN tape_files u ON u.pack_id = v.pack_id
        WHERE v.content_id = t.content_id AND u.tape_id <> t.tape_id AND u.readable = 1);
