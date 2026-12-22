package store

import (
	"context"
	"fmt"
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// addTotals brings the totals of directories and items up to date with the files
// that the transaction has changed. Triggers leave the differences in
// total_changes, so no code can change a file and forget its totals.
//
// The SQL is here and not in queries/, because sqlc does not know UPDATE FROM.
func addTotals(ctx context.Context, db gen.DBTX) error {
	var changed, moved bool
	err := db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM total_changes), EXISTS (SELECT 1 FROM moved_tape_changes)").Scan(&changed, &moved)
	if err != nil {
		return err
	}
	var queries []string
	if changed {
		queries = totalsQueries
	}
	if moved {
		queries = slices.Concat(queries, movedQueries)
	}
	for _, query := range queries {
		if _, err := db.ExecContext(ctx, query); err != nil {
			return fmt.Errorf("add to the totals of directories and items: %w", err)
		}
	}
	return nil
}

// movedQueries do the same for dir_moved_tapes, whose differences are in moved_tape_changes.
var movedQueries = []string{
	// A file that was counted again as it was leaves a difference of 0.
	`DELETE FROM moved_tape_changes WHERE files = 0 AND bytes = 0`,
	`INSERT INTO dir_moved_tapes (dir_id, tape_id, files, bytes)
	SELECT id, tape_id, sum(files), sum(bytes) FROM (
		WITH RECURSIVE up (id, tape_id, files, bytes) AS (
			SELECT dir_id, tape_id, files, bytes FROM moved_tape_changes
			UNION ALL
			SELECT d.parent_id, up.tape_id, up.files, up.bytes FROM up JOIN dirs d ON d.id = up.id WHERE d.parent_id IS NOT NULL)
		SELECT id, tape_id, files, bytes FROM up)
	WHERE true GROUP BY id, tape_id
	ON CONFLICT (dir_id, tape_id) DO UPDATE SET files = files + excluded.files, bytes = bytes + excluded.bytes`,
	`DELETE FROM dir_moved_tapes WHERE files = 0 AND dir_id IN (
		WITH RECURSIVE up (id) AS (
			SELECT dir_id FROM moved_tape_changes
			UNION
			SELECT d.parent_id FROM up JOIN dirs d ON d.id = up.id WHERE d.parent_id IS NOT NULL)
		SELECT id FROM up)`,
	`DELETE FROM moved_tape_changes`,
}

var totalsQueries = []string{
	// The items first, because a trigger then adds to total_changes which of them have got
	// another state.
	`UPDATE items SET
		files = items.files + sums.files, bytes = items.bytes + sums.bytes,
		unsaved_files = items.unsaved_files + sums.unsaved_files, unsaved_bytes = items.unsaved_bytes + sums.unsaved_bytes,
		gone_files = items.gone_files + sums.gone_files, changed = max(items.changed, sums.changed)
	FROM (SELECT item_id, sum(files) AS files, sum(bytes) AS bytes, sum(unsaved_files) AS unsaved_files,
			sum(unsaved_bytes) AS unsaved_bytes, sum(gone_files) AS gone_files, max(changed) AS changed
		FROM total_changes WHERE item_id <> 0 GROUP BY item_id) sums
	WHERE items.id = sums.item_id`,
	`WITH RECURSIVE up (id, files, bytes, unsaved_files, unsaved_bytes, later_files, later_bytes, gone_files, moved_files, kept_files, items, waiting_items, later_items) AS (
		SELECT dir_id, sum(files), sum(bytes), sum(unsaved_files), sum(unsaved_bytes), sum(later_files), sum(later_bytes),
			sum(gone_files), sum(moved_files), sum(kept_files), sum(items), sum(waiting_items), sum(later_items)
		FROM total_changes GROUP BY dir_id
		UNION ALL
		SELECT d.parent_id, up.files, up.bytes, up.unsaved_files, up.unsaved_bytes, up.later_files, up.later_bytes,
			up.gone_files, up.moved_files, up.kept_files, up.items, up.waiting_items, up.later_items
		FROM up JOIN dirs d ON d.id = up.id WHERE d.parent_id IS NOT NULL)
	UPDATE dirs SET
		files = dirs.files + sums.files, bytes = dirs.bytes + sums.bytes,
		waiting_files = dirs.waiting_files + sums.unsaved_files - sums.later_files,
		waiting_bytes = dirs.waiting_bytes + sums.unsaved_bytes - sums.later_bytes,
		later_files = dirs.later_files + sums.later_files, later_bytes = dirs.later_bytes + sums.later_bytes,
		gone_files = dirs.gone_files + sums.gone_files, moved_files = dirs.moved_files + sums.moved_files,
		kept_files = dirs.kept_files + sums.kept_files, items = dirs.items + sums.items,
		waiting_items = dirs.waiting_items + sums.waiting_items, later_items = dirs.later_items + sums.later_items
	FROM (SELECT id, sum(files) AS files, sum(bytes) AS bytes, sum(unsaved_files) AS unsaved_files, sum(unsaved_bytes) AS unsaved_bytes,
			sum(later_files) AS later_files, sum(later_bytes) AS later_bytes, sum(gone_files) AS gone_files,
			sum(moved_files) AS moved_files, sum(kept_files) AS kept_files, sum(items) AS items, sum(waiting_items) AS waiting_items, sum(later_items) AS later_items
		FROM up GROUP BY id) sums
	WHERE dirs.id = sums.id`,
	`DELETE FROM total_changes`,
}
