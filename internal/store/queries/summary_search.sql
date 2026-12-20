-- The search in the summaries; see internal/catalog/summarysearch.go. The table summary_entries
-- also has the entries of runs that do not count, so each query names the run.

-- The text of an entry of an earlier run, if it says the same. NULL if that has no row in the
-- index yet.
-- name: FindSameSummaryText :one
SELECT search_id FROM summary_entries
WHERE collection_id = ? AND run = ? AND path = ? AND title = ? AND subtitle = ? AND year = ? AND description = ? AND tags = ? AND fields = ? AND edition = ?;

-- The number for the next text. One that is free again is used again.
-- name: GetNextSummaryText :one
SELECT CAST(coalesce(max(search_id), 0) + 1 AS INTEGER) AS id FROM summary_entries;

-- The rows for several texts, whose numbers follow each other. One statement for each would make
-- SQLite write a part of the index for each, and put all of them together later.
-- name: AddSummaryTexts :exec
INSERT INTO summary_search_texts (id, pieces) SELECT CAST(@first AS INTEGER) + t."key", t.value FROM json_each(CAST(@texts AS TEXT)) t;

-- Entries of any run that have no row in the index yet.
-- name: ListSummariesWithoutText :many
SELECT * FROM summary_entries WHERE search_id IS NULL LIMIT ?;

-- name: SetSummaryText :exec
UPDATE summary_entries SET search_id = ?, title_key = ? WHERE id = ?;

-- name: HasSummariesWithoutText :one
SELECT CAST(EXISTS (SELECT 1 FROM summary_entries WHERE search_id IS NULL) AS INTEGER) AS some;

-- How many texts the index has.
-- name: CountDifferentTexts :one
SELECT count(DISTINCT search_id) FROM summary_entries;

-- How many texts have some pieces. It does not count further than a limit.
-- name: CountSummaryTexts :one
SELECT count(*) FROM (SELECT 1 FROM summary_search(CAST(@pieces AS TEXT)) LIMIT @count);

-- The entries of a run in which a word can be, by the number of their text. The + keeps SQLite from
-- another index, with which it would go through the whole run for each text.
-- name: FindSummaries :many
SELECT e.* FROM summary_search(CAST(@pieces AS TEXT)) s CROSS JOIN summary_entries e ON e.search_id = s.rowid
WHERE s.rowid > CAST(@after AS INTEGER) AND +e.collection_id = @collection AND +e.run = @run ORDER BY s.rowid LIMIT @count;

-- The same, sorted by path, and sorted by title.
-- name: FindSummariesByPath :many
SELECT e.* FROM summary_search(CAST(@pieces AS TEXT)) s CROSS JOIN summary_entries e ON e.search_id = s.rowid
WHERE +e.collection_id = @collection AND +e.run = @run AND +e.path > @after ORDER BY e.path LIMIT @count;

-- name: FindSummariesByTitle :many
SELECT e.* FROM summary_search(CAST(@pieces AS TEXT)) s CROSS JOIN summary_entries e ON e.search_id = s.rowid
WHERE +e.collection_id = @collection AND +e.run = @run AND (e.title_key, e.id) > (CAST(@title AS TEXT), CAST(@after AS INTEGER)) ORDER BY e.title_key, e.id LIMIT @count;

-- All entries of a run by title, if all have their row in the index.
-- name: ListSummariesByTitle :many
SELECT * FROM summary_entries
WHERE collection_id = @collection AND run = @run AND search_id IS NOT NULL AND (title_key, id) > (CAST(@title AS TEXT), CAST(@after AS INTEGER)) ORDER BY title_key, id LIMIT @count;

-- Two queries for putting the parts of the index together in steps, until a step changes nothing.
-- name: MergeSummaryTexts :exec
INSERT INTO summary_search_merge (pages) VALUES (@pages);

-- name: CountChanges :one
SELECT CAST(total_changes() AS INTEGER);
