package restoring

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// verify checks the files that were in parts, and says what came of the job.
func (w *work) verify(ctx context.Context) (job.Outcome, error) {
	if err := w.settle(ctx); err != nil {
		return job.Outcome{}, err
	}
	for {
		rows, err := w.Store.Read().ListRestoreParts(ctx, w.run.ID)
		if err != nil {
			return job.Outcome{}, storeError{err}
		}
		if len(rows) == 0 {
			return w.result()
		}
		for _, row := range rows {
			if w.run.PauseRequested() {
				return job.Pause(), nil
			}
			whole, err := w.whole(ctx, row)
			if err != nil {
				return job.Outcome{}, err
			}
			if !whole {
				// Somebody has deleted what there was, so its tapes are read again.
				return job.End(job.StepRead, job.StepVerify), nil
			}
		}
	}
}

// whole checks a file of which all parts are there, and gives it its name. It returns false
// if the parts have to be read again.
func (w *work) whole(ctx context.Context, row gen.RestoreFile) (bool, error) {
	known, err := w.Collections.FilesByID(ctx, []int64{row.FileID}, w.c.Snapshot)
	if err != nil {
		return false, storeError{err}
	}
	f := &incoming{row: row}
	var ok bool
	if f.version, ok = versionOf(known[row.FileID], row); !ok {
		return true, w.lost(ctx, f, "the catalog does not have the version any more")
	}
	places, err := w.look(ctx)
	if err != nil {
		return false, err
	}
	if f.at, err = places.of(ctx, row.Path); err != nil {
		return false, err
	}
	f.file, err = w.Folders.Reopen(ctx, f.at, f.temporary(w.run.ID))
	if errors.Is(err, fs.ErrNotExist) {
		return false, w.afresh(ctx, f)
	}
	if err != nil {
		return false, w.diskError(ctx, row.Path, f.at, err)
	}
	defer func() {
		if f.file != nil {
			_ = f.file.Close()
		}
	}()
	hash := sha256.New()
	block := make([]byte, 1<<20)
	for at := int64(0); ; {
		n, err := f.file.ReadAt(ctx, block, at)
		if err != nil && err != io.EOF {
			return false, w.diskError(ctx, row.Path, f.at, err)
		}
		hash.Write(block[:n])
		if at += int64(n); err == io.EOF || n == 0 {
			break
		}
		w.run.Detail(fmt.Sprintf("Checking “%s”, which was in parts: %s of %s", shown(path.Base(row.Path)), size(at), size(f.version.Size)))
	}
	if [32]byte(hash.Sum(nil)) != [32]byte(*f.version.SHA256) {
		return true, w.lost(ctx, f, "its parts are right one by one, but together they are not the file that was archived")
	}
	without, err := f.file.Finish(ctx, storage.Details{ModTime: f.version.ModTime, Owner: f.version.Owner, Attributes: f.version.Attributes, Follow: w.follow()})
	if err != nil {
		return false, w.diskError(ctx, row.Path, f.at, err)
	}
	file := f.file
	f.file = nil
	if err := w.Folders.Store(ctx, []*storage.NewFile{file}); err != nil {
		return false, w.diskError(ctx, row.Path, f.at, err)
	}
	count := map[string]int64{}
	for _, what := range without {
		count[what]++
	}
	add(&w.c.Result.Without, count)
	// What its parts were is in Done already.
	w.c.Done.Bytes -= f.version.Size
	w.c.Ready = []ready{{row.N, f.version.Size}}
	if err := w.save(nil); err != nil {
		return false, err
	}
	if err := w.reached(ctx, "ready"); err != nil {
		return false, err
	}
	if err := w.publish(ctx, false); err != nil {
		return false, err
	}
	return true, nil
}

// lost gives up a file in parts.
func (w *work) lost(ctx context.Context, f *incoming, why string) error {
	places, err := w.look(ctx)
	if err != nil {
		return err
	}
	if f.at, err = places.of(ctx, f.row.Path); err != nil {
		return err
	}
	if err := w.remove(ctx, f); err != nil {
		return err
	}
	w.c.Result.Unreadable++
	w.c.Done.Files++
	err = w.save(func(ctx context.Context, q *gen.Queries) error {
		return q.DeleteRestoreFile(ctx, gen.DeleteRestoreFileParams{Job: w.run.ID, N: f.row.N})
	})
	if err != nil {
		return err
	}
	return w.tell(w.c.Result.Unreadable, "“%s” could not be restored: %s.", shown(f.row.Path), why)
}

func noneRestored() error {
	return fault.New(fault.Conflict, "None of the files could be restored. The log of the job says why.")
}

// result says what came of the job.
func (w *work) result() (job.Outcome, error) {
	r := &w.c.Result
	to := path.Join(w.StorageDir, w.c.To)
	if r.Restored.Files == 0 && r.Skipped == 0 {
		return job.Outcome{}, noneRestored()
	}
	text := fmt.Sprintf("%s restored to %s.", count(r.Restored.Files, "file was", "files were"), to)
	for _, left := range []struct {
		n         int64
		one, many string
	}{
		{r.Renamed, "of them got another name, because there was a file already.", "of them got another name, because there was a file already."},
		{r.Skipped, "was left out, because there was a file already.", "were left out, because there was a file already."},
		{r.Fallen, "of them came back in an older version, because the last one could not be read.", "of them came back in an older version, because the last one could not be read."},
		{r.Unreadable, "could not be read.", "could not be read."},
		{r.Refused, "could not be written.", "could not be written."},
		{r.NotOnTape, "is on no tape that can be used.", "are on no tape that can be used."},
		{r.LeftOut, "is not in the snapshot.", "are not in the snapshot."},
	} {
		if left.n > 0 {
			text += " " + count(left.n, left.one, left.many)
		}
	}
	w.run.Detail(text)
	if err := w.log("%s", text); err != nil {
		return job.Outcome{}, err
	}
	if len(r.Damaged) > 0 {
		if err := w.log("%s marked as damaged. What only such a tape has does not count as archived until you archive it again.", map[bool]string{true: r.Damaged[0] + " stays", false: strings.Join(r.Damaged, ", ") + " stay"}[len(r.Damaged) == 1]); err != nil {
			return job.Outcome{}, err
		}
	}
	for _, what := range slices.Sorted(maps.Keys(r.Without)) {
		text := fmt.Sprintf("The system did not allow to set this for %s: %s.", count(r.Without[what], "file", "files"), what)
		if what == "owner" && w.follow() {
			text += " Their permissions follow the folder in which they are."
		}
		if err := w.log("%s", text); err != nil {
			return job.Outcome{}, err
		}
	}
	for _, what := range slices.Sorted(maps.Keys(r.WithoutFolders)) {
		if err := w.log("The system did not allow to set this for %s: %s. It may be that only tapeshelf can open or delete them.", count(r.WithoutFolders[what], "new folder", "new folders"), what); err != nil {
			return job.Outcome{}, err
		}
	}
	return job.End(), nil
}
