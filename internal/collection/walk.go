package collection

import (
	"context"
	"slices"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

const (
	pageSize = 1000 // files that are read at once
	// readFor limits a read transaction, because the log of the database grows while one
	// is open.
	readFor = 250 * time.Millisecond
)

// walk goes through the folders that the catalog has in the tree of a collection, in the
// order of folders. It holds the subfolders of the folders on the way, and no files.
type walk struct {
	layout *Layout
	items  int            // the depth of the items
	mine   int64          // the collection in layout whose folders are visited
	stack  []walkedFolder // the next one is the last
}

type walkedFolder struct {
	path   string
	id     int64
	marked bool
	source *catalog.Source // to which its files belong; nil if not to mine
	level  *level[int64]   // nil outside of the folders of mine
}

// run calls visit for every folder with files that belong to the collection, again for the
// same one until it says that it is done. Between two calls of pause, visit reads from the
// same state of the catalog. A change in between can make the result wrong.
func (w *walk) run(ctx context.Context, st *store.Store, visit func(catalog.Tx, walkedFolder) (done bool, err error), pause func() error) error {
	for len(w.stack) > 0 {
		err := st.ReadTx(ctx, func(q *gen.Queries) error {
			tx := catalog.In(ctx, q)
			for started := time.Now(); len(w.stack) > 0 && time.Since(started) < readFor; {
				f := w.stack[len(w.stack)-1]
				w.place(&f)
				if f.source != nil {
					if done, err := visit(tx, f); err != nil || !done {
						return err
					}
				}
				inside, err := tx.ItemFolders(f.id)
				if err != nil {
					return err
				}
				w.stack = w.stack[:len(w.stack)-1]
				for _, sub := range slices.Backward(inside) {
					w.stack = append(w.stack, walkedFolder{path: join(f.path, sub.Name), id: sub.ID, marked: sub.Marked, level: f.level})
				}
			}
			return ctx.Err()
		})
		if err != nil {
			return err
		}
		if err := pause(); err != nil {
			return err
		}
	}
	return nil
}

// place finds out to whom a folder belongs and which item it is in. Its level is that of
// the folder above before.
func (w *walk) place(f *walkedFolder) {
	owner := w.layout.nearest(f.path)
	if owner != nil && owner.Collection == w.mine {
		f.source = owner
		if owner.Path == f.path {
			f.level = nil // a folder of the collection begins here
		}
	}
	if f.source != nil || f.level != nil {
		l := enter(f.level, f.id, f.marked, w.items)
		f.level = &l
	}
}

func join(folder, name string) string {
	if folder == "" {
		return name
	}
	return folder + "/" + name
}
