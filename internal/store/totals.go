package store

import (
	"context"
	"database/sql"
	"fmt"
)

// addTotals brings the totals of directories and items up to date with the files
// that the transaction has changed. Triggers leave the differences in
// total_changes, so no code can change a file and forget its totals.
//
// The SQL is here and not in queries/, because sqlc does not know UPDATE FROM.
func addTotals(ctx context.Context, tx *sql.Tx) error {
	var changed bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM total_changes)").Scan(&changed); err != nil || !changed {
		return err
	}
	for _, query := range totalsQueries {
		if _, err := tx.ExecContext(ctx, query); err != nil {
			return fmt.Errorf("add to the totals of directories and items: %w", err)
		}
	}
	return nil
}

var totalsQueries = []string{
	`WITH RECURSIVE up (id, files, bytes, waiting_files, waiting_bytes, gone_files) AS (
		SELECT dir_id, sum(files), sum(bytes), sum(waiting_files), sum(waiting_bytes), sum(gone_files)
		FROM total_changes GROUP BY dir_id
		UNION ALL
		SELECT d.parent_id, up.files, up.bytes, up.waiting_files, up.waiting_bytes, up.gone_files
		FROM up JOIN dirs d ON d.id = up.id WHERE d.parent_id IS NOT NULL)
	UPDATE dirs SET
		files = dirs.files + sums.files, bytes = dirs.bytes + sums.bytes,
		waiting_files = dirs.waiting_files + sums.waiting_files, waiting_bytes = dirs.waiting_bytes + sums.waiting_bytes,
		gone_files = dirs.gone_files + sums.gone_files
	FROM (SELECT id, sum(files) AS files, sum(bytes) AS bytes, sum(waiting_files) AS waiting_files,
			sum(waiting_bytes) AS waiting_bytes, sum(gone_files) AS gone_files
		FROM up GROUP BY id) sums
	WHERE dirs.id = sums.id`,
	`UPDATE items SET
		files = items.files + sums.files, bytes = items.bytes + sums.bytes,
		waiting_files = items.waiting_files + sums.waiting_files, waiting_bytes = items.waiting_bytes + sums.waiting_bytes,
		gone_files = items.gone_files + sums.gone_files
	FROM (SELECT item_id, sum(files) AS files, sum(bytes) AS bytes, sum(waiting_files) AS waiting_files,
			sum(waiting_bytes) AS waiting_bytes, sum(gone_files) AS gone_files
		FROM total_changes WHERE item_id <> 0 GROUP BY item_id) sums
	WHERE items.id = sums.item_id`,
	`DELETE FROM total_changes`,
}
