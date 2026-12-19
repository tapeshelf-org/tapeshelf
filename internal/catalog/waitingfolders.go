package catalog

import (
	"database/sql"
	"errors"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// foldersAtOnce is how many folders are read to look for those where something waits.
const foldersAtOnce = 1000

// WaitingFolders returns the folders directly in a folder of a collection, "" for the
// root, that have files which wait for a tape, with the totals of everything below. The
// totals are stored, so nothing depends on how many files there are.
func (t Tx) WaitingFolders(collection int64, path string) ([]Folder, error) {
	parent, err := findDir(t.ctx, t.q, collection, path)
	if errors.Is(err, sql.ErrNoRows) || err == nil && parent.WaitingFiles == 0 {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var waiting []Folder
	for after := ""; ; {
		rows, err := t.q.ListDirs(t.ctx, gen.ListDirsParams{Parent: &parent.ID, After: after, Count: foldersAtOnce})
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			if after = r.Name; r.WaitingFiles > 0 {
				waiting = append(waiting, toFolder(r, join(path, r.Name)))
			}
		}
		if len(rows) < foldersAtOnce {
			return waiting, nil
		}
	}
}
