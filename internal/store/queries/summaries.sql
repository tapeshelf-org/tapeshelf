-- What the exporters say about the files; see internal/catalog/summaries.go.

-- name: GetSummary :one
SELECT * FROM summaries WHERE collection_id = ?;

-- name: ListSummaries :many
SELECT * FROM summaries ORDER BY collection_id;

-- The bytes of the texts in the whole catalog, and 100 for the rest of an entry: the hash of its picture and the indexes.
-- name: SumSummaryTexts :one
SELECT CAST(coalesce(sum(text_bytes + 100 * (entries + kept)), 0) AS INTEGER) AS bytes FROM summaries;

-- name: SetSummary :exec
INSERT INTO summaries (collection_id, run, at, reason, took_ms, address, exporter, exporter_version, generated_at, entry_one, entry_many,
    fields, entries, kept, pictures, without_path, left_out, items_without, text_bytes, problems, problem_count, pictures_left_out)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (collection_id) DO UPDATE SET run = excluded.run, at = excluded.at, reason = excluded.reason, took_ms = excluded.took_ms,
    address = excluded.address, exporter = excluded.exporter, exporter_version = excluded.exporter_version, generated_at = excluded.generated_at,
    entry_one = excluded.entry_one, entry_many = excluded.entry_many, fields = excluded.fields, entries = excluded.entries,
    kept = excluded.kept, pictures = excluded.pictures, without_path = excluded.without_path, left_out = excluded.left_out,
    items_without = excluded.items_without, text_bytes = excluded.text_bytes, problems = excluded.problems,
    problem_count = excluded.problem_count, pictures_left_out = excluded.pictures_left_out, failed_at = 0, failed_reason = '', failed_took_ms = 0, failure = '';

-- name: SetSummaryFailure :exec
INSERT INTO summaries (collection_id, failed_at, failed_reason, failed_took_ms, failure) VALUES (?, ?, ?, ?, ?)
ON CONFLICT (collection_id) DO UPDATE SET failed_at = excluded.failed_at, failed_reason = excluded.failed_reason,
    failed_took_ms = excluded.failed_took_ms, failure = excluded.failure;

-- The exporter of the collection is gone, and these entries stay.
-- name: SetSummaryKept :exec
UPDATE summaries SET entries = 0, kept = ?, pictures = ?, without_path = 0, left_out = 0, items_without = 0, text_bytes = ?,
    problems = '[]', problem_count = 0, pictures_left_out = 0, failed_at = 0, failed_reason = '', failed_took_ms = 0, failure = ''
WHERE collection_id = ?;

-- name: DeleteSummary :exec
DELETE FROM summaries WHERE collection_id = ?;

-- The newest run of which there is an entry.
-- name: GetLastSummaryRun :one
SELECT CAST(coalesce(max(run), 0) AS INTEGER) AS run FROM summary_entries WHERE collection_id = ?;

-- A later entry for the same path takes the place of the earlier one.
-- name: AddSummaryEntry :exec
INSERT INTO summary_entries (collection_id, run, path, file_id, dir_id, title, subtitle, year, description, picture, picture_sha256, tags, fields, links)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (collection_id, run, path) DO UPDATE SET file_id = excluded.file_id, dir_id = excluded.dir_id, title = excluded.title,
    subtitle = excluded.subtitle, year = excluded.year, description = excluded.description, picture = excluded.picture,
    picture_sha256 = excluded.picture_sha256, tags = excluded.tags, fields = excluded.fields, links = excluded.links;

-- The entries of a run that another run does not have, by path.
-- name: ListSummaryEntriesNotIn :many
SELECT o.id, o.path, o.file_id, o.dir_id, o.picture_sha256 FROM summary_entries o
WHERE o.collection_id = @collection AND o.run = @run AND o.path > @after
    AND NOT EXISTS (SELECT 1 FROM summary_entries n WHERE n.collection_id = @collection AND n.run = @other AND n.path = o.path)
ORDER BY o.path LIMIT @count;

-- name: KeepSummaryEntry :exec
INSERT INTO summary_entries (collection_id, run, path, file_id, dir_id, kept, title, subtitle, year, description, picture, picture_sha256, tags, fields, links)
SELECT o.collection_id, CAST(@run AS INTEGER), o.path, o.file_id, o.dir_id, 1, o.title, o.subtitle, o.year, o.description, o.picture, o.picture_sha256, o.tags, o.fields, o.links
FROM summary_entries o WHERE o.id = @id;

-- name: SetSummaryEntryKept :exec
UPDATE summary_entries SET kept = 1 WHERE id = ?;

-- name: DeleteSummaryEntry :exec
DELETE FROM summary_entries WHERE id = ?;

-- The entries of a collection that are of another run.
-- name: DeleteOtherSummaryRuns :execrows
DELETE FROM summary_entries WHERE id IN (
    SELECT o.id FROM summary_entries o WHERE o.collection_id = @collection AND o.run < @run
    UNION ALL
    SELECT o.id FROM summary_entries o WHERE o.collection_id = @collection AND o.run > @run
    LIMIT @count);

-- The bytes are those of the texts, which are most of a row.
-- name: CountSummaryEntries :one
SELECT CAST(coalesce(sum(1 - kept), 0) AS INTEGER) AS entries, CAST(coalesce(sum(kept), 0) AS INTEGER) AS kept,
    CAST(coalesce(sum(picture_sha256 IS NOT NULL), 0) AS INTEGER) AS pictures,
    CAST(coalesce(sum(length(CAST(path AS BLOB)) + length(CAST(title AS BLOB)) + length(CAST(subtitle AS BLOB)) + length(CAST(description AS BLOB))
        + length(picture) + length(CAST(tags AS BLOB)) + length(CAST(fields AS BLOB)) + length(CAST(links AS BLOB))), 0) AS INTEGER) AS text_bytes
FROM summary_entries WHERE collection_id = ? AND run = ?;

-- name: ListSummaryEntryPaths :many
SELECT path FROM summary_entries WHERE collection_id = @collection AND run = @run AND path > @after ORDER BY path LIMIT @count;

-- name: ListCurrentSummaries :many
SELECT * FROM current_summaries WHERE collection_id = @collection AND path > @after ORDER BY path LIMIT @count;

-- The entries with a picture, by path.
-- name: ListCurrentPictures :many
SELECT path, picture, picture_sha256 FROM current_summaries
WHERE collection_id = @collection AND path > @after AND picture_sha256 IS NOT NULL ORDER BY path LIMIT @count;

-- name: FindCurrentSummary :one
SELECT * FROM current_summaries WHERE collection_id = ? AND path = ?;

-- Whether a tape has content of a file, whatever path the content was written under. An
-- earlier version is only there if a tape has it.
-- name: FileIsOnTape :one
SELECT CAST(EXISTS (SELECT 1 FROM past_versions v WHERE v.file_id = f.id)
    OR EXISTS (SELECT 1 FROM tape_files t WHERE t.content_id = f.content_id)
    OR EXISTS (SELECT 1 FROM pack_members m JOIN tape_files t ON t.pack_id = m.pack_id WHERE m.content_id = f.content_id) AS INTEGER) AS on_tape
FROM files f WHERE f.id = ?;

-- The first file below a directory, or in it, of which a tape has content. The usual answer
-- is in dir_tapes; this is for content that was written under a path somewhere else. Empty files
-- do not count: many folders have one, and all of them have the same content.
-- name: FindFileOnTapeBelow :one
WITH RECURSIVE tree (id) AS (
    SELECT d.id FROM dirs d WHERE d.id = @dir
    UNION ALL
    SELECT d.id FROM tree CROSS JOIN dirs d ON d.parent_id = tree.id)
SELECT f.id FROM tree CROSS JOIN files f ON f.dir_id = tree.id
WHERE EXISTS (SELECT 1 FROM past_versions v WHERE v.file_id = f.id AND v.size > 0)
    OR f.size > 0 AND (EXISTS (SELECT 1 FROM tape_files t WHERE t.content_id = f.content_id)
        OR EXISTS (SELECT 1 FROM pack_members m JOIN tape_files t ON t.pack_id = m.pack_id WHERE m.content_id = f.content_id))
LIMIT 1;

-- name: ListFilesOddlyNamed :many
SELECT name FROM files WHERE dir_id = @dir AND name GLOB '*[^ -~]*' LIMIT @count;

-- name: ListDirsOddlyNamed :many
SELECT name FROM dirs WHERE parent_id = @parent AND name GLOB '*[^ -~]*' LIMIT @count;

-- The items of a collection with files on the NAS, by their number.
-- name: ListPresentItems :many
SELECT * FROM items WHERE collection_id = @collection AND files > 0 AND id > @after ORDER BY id LIMIT @count;

-- When a file of an item was changed last, in Unix nanoseconds. The second one is for an item
-- that is a directory: its files can be in directories below.
-- name: GetFileTime :one
SELECT mtime FROM files WHERE dir_id = ? AND name = ?;

-- name: GetLastFileTimeBelow :one
WITH RECURSIVE tree (id) AS (
    SELECT d.id FROM dirs d WHERE d.id = @dir
    UNION ALL
    SELECT d.id FROM tree CROSS JOIN dirs d ON d.parent_id = tree.id WHERE d.files > 0)
SELECT CAST(coalesce(max(f.mtime), 0) AS INTEGER) AS mtime FROM tree CROSS JOIN files f ON f.dir_id = tree.id
WHERE f.nas = 0 AND f.item_id = CAST(@item AS INTEGER);

-- The entries of a run with a picture, by path, and their titles.
-- name: ListPicturesOfRun :many
SELECT path, title, picture_sha256 FROM summary_entries
WHERE collection_id = @collection AND run = @run AND path > @after AND picture_sha256 IS NOT NULL ORDER BY path LIMIT @count;

-- What is on the NAS below some directories, and what of it waits for a tape.
-- name: ListFilesBelow :many
SELECT id, files, waiting_files FROM dirs WHERE id IN (sqlc.slice(dirs));

-- Whether a tape has content of a file below a directory, or in it, whatever path the content was
-- written under. It is for a directory that has no row for the tape in dir_tapes. Empty files do
-- not count, as in FindFileOnTapeBelow.
-- name: FolderIsOnTape :one
WITH RECURSIVE tree (id) AS (
    SELECT d.id FROM dirs d WHERE d.id = @dir
    UNION ALL
    SELECT d.id FROM tree CROSS JOIN dirs d ON d.parent_id = tree.id)
SELECT CAST(EXISTS (SELECT 1 FROM tree CROSS JOIN files f ON f.dir_id = tree.id
    WHERE f.size > 0 AND (EXISTS (SELECT 1 FROM tape_files t WHERE t.content_id = f.content_id AND t.tape_id = @tape AND t.verified_at IS NOT NULL)
            OR EXISTS (SELECT 1 FROM pack_members m CROSS JOIN tape_files t ON t.pack_id = m.pack_id
                WHERE m.content_id = f.content_id AND t.tape_id = @tape AND t.verified_at IS NOT NULL))
        OR EXISTS (SELECT 1 FROM past_versions v CROSS JOIN tape_files t ON t.content_id = v.content_id
            WHERE v.file_id = f.id AND v.size > 0 AND t.tape_id = @tape AND t.verified_at IS NOT NULL)
        OR EXISTS (SELECT 1 FROM past_versions v CROSS JOIN pack_members m ON m.content_id = v.content_id CROSS JOIN tape_files t ON t.pack_id = m.pack_id
            WHERE v.file_id = f.id AND v.size > 0 AND t.tape_id = @tape AND t.verified_at IS NOT NULL)) AS INTEGER) AS on_tape;

-- What the tapes say about the files on them; see internal/catalog/summaryontape.go.

-- name: SetTapeSummary :exec
INSERT INTO tape_summaries (tape_id, generated_at, entries) VALUES (?, ?, ?)
ON CONFLICT (tape_id) DO UPDATE SET generated_at = excluded.generated_at, entries = excluded.entries;

-- name: DeleteTapeSummary :exec
DELETE FROM tape_summaries WHERE tape_id = ?;

-- name: GetTapeSummary :one
SELECT * FROM tape_summaries WHERE tape_id = ?;
