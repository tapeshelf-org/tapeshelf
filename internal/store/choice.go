package store

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// Items says which items a choice is for: Below, or if it is 0, IDs.
type Items struct {
	Below int64 // a directory: it and everything below it
	IDs   []int64
	// Idle includes those of IDs that have nothing to choose. It decides what they do when
	// they get a new file.
	Idle bool
}

// Choose keeps items for later, or lets them wait for a tape, and returns how many have
// changed. An item with nothing that no tape has is left alone, unless Items says otherwise,
// and so is one that a job is writing.
//
// Nothing else may change items.later, except for an item that is new. The totals of the
// directories depend on it, and a trigger would have to add them up for each item. Here it
// is a few statements, whatever the number of items.
func Choose(ctx context.Context, q *gen.Queries, later bool, which Items) (int64, error) {
	db := q.DB()
	// What this transaction has changed before counts with the choice that it had then.
	if err := addTotals(ctx, db); err != nil {
		return 0, err
	}
	to := 0
	if later {
		to = 1
	}
	if _, err := db.ExecContext(ctx, makeMoving); err != nil {
		return 0, err
	}
	ids, err := json.Marshal(which.IDs)
	if err != nil {
		return 0, err
	}
	collect, from := chooseByID, any(string(ids))
	if which.Below != 0 {
		collect, from = chooseBelow, which.Below
	}
	collected, err := db.ExecContext(ctx, collect, from, to)
	if err != nil {
		return 0, fmt.Errorf("find the items of a choice: %w", err)
	}
	n, err := collected.RowsAffected()
	if err != nil {
		return 0, err
	}
	if n > 0 {
		for _, query := range chooseQueries {
			if _, err := db.ExecContext(ctx, query, to); err != nil {
				return 0, fmt.Errorf("change the choice of %d items: %w", n, err)
			}
		}
		if _, err := db.ExecContext(ctx, "DELETE FROM moving"); err != nil {
			return 0, err
		}
	}
	if which.Idle {
		_, err = db.ExecContext(ctx, chooseIdle, string(ids), to)
	}
	return n, err
}

const chooseIdle = `UPDATE items SET later = ?2 WHERE id IN (SELECT value FROM json_each(?1)) AND state > 1`

// DropChoices makes a collection one without a choice, so that everything in it waits.
// root is the root of its directories.
func DropChoices(ctx context.Context, q *gen.Queries, collection, root int64) error {
	if _, err := Choose(ctx, q, false, Items{Below: root}); err != nil {
		return err
	}
	// Those that had nothing to choose. This reads all items, and happens once in a
	// collection at most.
	_, err := q.DB().ExecContext(ctx, "UPDATE items SET later = 0, made_by = NULL WHERE collection_id = ? AND later = 1", collection)
	return err
}

// moving has the items whose choice changes, for the time of one call.
const makeMoving = `CREATE TEMP TABLE IF NOT EXISTS moving (
	id        INTEGER PRIMARY KEY,
	folder_id INTEGER NOT NULL,
	dir_id    INTEGER,          -- the directory that the item is, or NULL for a single file
	files     INTEGER NOT NULL, -- that no tape has
	bytes     INTEGER NOT NULL)`

// The root of a collection can be an item as well, and then it is its own folder_id.
const (
	chooseBelow = `WITH RECURSIVE tree (id) AS (
			SELECT ?1
			UNION ALL
			SELECT d.id FROM tree CROSS JOIN dirs d ON d.parent_id = tree.id
			WHERE iif(?2, d.waiting_items, d.later_items) > 0)
		INSERT INTO moving
		SELECT i.id, i.folder_id, iif(i.name = '', i.dir_id, NULL), i.unsaved_files, i.unsaved_bytes
		FROM tree CROSS JOIN items i ON i.dir_id = tree.id WHERE i.state = 1 - ?2 AND ` + notInWriting
	chooseByID = `INSERT INTO moving
		SELECT i.id, i.folder_id, iif(i.name = '', i.dir_id, NULL), i.unsaved_files, i.unsaved_bytes
		FROM items i WHERE i.id IN (SELECT value FROM json_each(?1)) AND i.state = 1 - ?2 AND ` + notInWriting
	// A job that has begun with its items writes them, whatever somebody chooses.
	notInWriting = `NOT EXISTS (SELECT 1 FROM job_items l CROSS JOIN jobs j ON j.id = l.job
		WHERE l.item = i.id AND j.items_fixed = 1 AND j.finished_at IS NULL)`
)

// All of them have the new choice as ?1, and change both amounts of a directory by the
// same: what waits, and what is kept for later.
var chooseQueries = []string{
	// The directories below an item that is a directory. Usually all that is unsaved there
	// belongs to the item, and then no file has to be read.
	`WITH RECURSIVE tree (id) AS (
		SELECT d.id FROM moving one CROSS JOIN dirs top ON top.id = one.dir_id CROSS JOIN dirs d ON d.parent_id = one.dir_id
		WHERE top.waiting_files + top.later_files = one.files AND iif(?1, d.waiting_files, d.later_files) > 0
		UNION ALL
		SELECT d.id FROM tree CROSS JOIN dirs d ON d.parent_id = tree.id WHERE iif(?1, d.waiting_files, d.later_files) > 0)
	UPDATE dirs SET
		waiting_files = iif(?1, 0, waiting_files + later_files), waiting_bytes = iif(?1, 0, waiting_bytes + later_bytes),
		later_files = iif(?1, waiting_files + later_files, 0), later_bytes = iif(?1, waiting_bytes + later_bytes, 0)
	WHERE id IN (SELECT id FROM tree)`,
	// Otherwise there are other items in it, or files of items that a tape has.
	`WITH RECURSIVE tree (item_id, top, id) AS (
		SELECT one.id, one.dir_id, d.id FROM moving one CROSS JOIN dirs top ON top.id = one.dir_id CROSS JOIN dirs d ON d.parent_id = one.dir_id
		WHERE top.waiting_files + top.later_files <> one.files AND d.waiting_files + d.later_files > 0
		UNION ALL
		SELECT tree.item_id, tree.top, d.id FROM tree CROSS JOIN dirs d ON d.parent_id = tree.id WHERE d.waiting_files + d.later_files > 0),
	up (top, id, files, bytes) AS (
		SELECT tree.top, tree.id, count(*), sum(f.size) FROM tree CROSS JOIN files f ON f.dir_id = tree.id
		WHERE f.item_id = tree.item_id AND f.nas = 0 AND NOT coalesce((SELECT c.archived FROM contents c WHERE c.id = f.content_id), 0)
		GROUP BY tree.item_id, tree.id
		UNION ALL
		SELECT up.top, d.parent_id, up.files, up.bytes FROM up CROSS JOIN dirs d ON d.id = up.id WHERE d.parent_id <> up.top)
	UPDATE dirs SET
		waiting_files = waiting_files - iif(?1, sums.files, -sums.files), waiting_bytes = waiting_bytes - iif(?1, sums.bytes, -sums.bytes),
		later_files = later_files + iif(?1, sums.files, -sums.files), later_bytes = later_bytes + iif(?1, sums.bytes, -sums.bytes)
	FROM (SELECT id, sum(files) AS files, sum(bytes) AS bytes FROM up GROUP BY id) sums
	WHERE dirs.id = sums.id`,
	// The directory that is an item, and all directories above an item.
	`WITH RECURSIVE up (id, files, bytes, items) AS (
		SELECT folder_id, sum(files), sum(bytes), count(*) FROM moving GROUP BY folder_id
		UNION ALL
		SELECT d.parent_id, up.files, up.bytes, up.items FROM up CROSS JOIN dirs d ON d.id = up.id WHERE d.parent_id IS NOT NULL)
	UPDATE dirs SET
		waiting_files = waiting_files - iif(?1, sums.files, -sums.files), waiting_bytes = waiting_bytes - iif(?1, sums.bytes, -sums.bytes),
		later_files = later_files + iif(?1, sums.files, -sums.files), later_bytes = later_bytes + iif(?1, sums.bytes, -sums.bytes),
		waiting_items = waiting_items - iif(?1, sums.items, -sums.items), later_items = later_items + iif(?1, sums.items, -sums.items)
	FROM (SELECT id, sum(files) AS files, sum(bytes) AS bytes, sum(items) AS items FROM (
			SELECT * FROM up
			UNION ALL
			SELECT dir_id, files, bytes, 1 FROM moving WHERE dir_id <> folder_id)
		GROUP BY id) sums
	WHERE dirs.id = sums.id`,
	`UPDATE items SET later = ?1, made_by = NULL WHERE id IN (SELECT id FROM moving)`,
}

// NamedItem is an item with files on the NAS, as far as a search by name needs it.
type NamedItem struct {
	ID      int64
	State   int64 // as in items.state
	Dir     int64
	Bytes   int64 // that no tape has
	Changed int64
	Name    string // of the file, or of the directory that it is
}

// ItemsBelow calls visit for every item that is a directory or below it. It is not a query
// of sqlc, because that would have all of them in the memory.
func ItemsBelow(ctx context.Context, q *gen.Queries, dir int64, visit func(NamedItem)) error {
	rows, err := q.DB().QueryContext(ctx, itemsBelow, dir)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var i NamedItem
		if err := rows.Scan(&i.ID, &i.State, &i.Dir, &i.Bytes, &i.Changed, &i.Name); err != nil {
			return err
		}
		visit(i)
	}
	return rows.Err()
}

const itemsBelow = `WITH RECURSIVE tree (id, name) AS (
		SELECT d.id, d.name FROM dirs d WHERE d.id = ?1
		UNION ALL
		SELECT d.id, d.name FROM tree CROSS JOIN dirs d ON d.parent_id = tree.id WHERE d.items > 0)
	SELECT i.id, i.state, i.dir_id, i.unsaved_bytes, i.changed, iif(i.name = '', tree.name, i.name)
	FROM tree CROSS JOIN items i ON i.dir_id = tree.id WHERE i.state <> 3`
