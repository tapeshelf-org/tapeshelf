package restoring

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// This file makes the list, and changes it when a file cannot be read.

// listAtOnce is how many files are in memory, and in one transaction.
const listAtOnce = 500

func (w *work) plan(ctx context.Context) (job.Outcome, error) {
	if err := w.begin(ctx); err != nil {
		if f, ok := errors.AsType[*fault.Error](err); ok {
			return job.Outcome{}, stopError{f.Message + " Then resume the job, or begin a new one."}
		}
		return job.Outcome{}, err
	}
	// With the tape that is in the drive now, nobody has to change it at first.
	var inDrive []string
	if in, err := tape.Inside(ctx, w.drive); err != nil && !errors.Is(err, tape.ErrNoTape) {
		return job.Outcome{}, err
	} else if in != nil {
		inDrive = append(inDrive, in.Volume.UUID)
	}
	better, err := w.better(ctx, inDrive...)
	if err != nil {
		return job.Outcome{}, storeError{err}
	}
	selection := w.r.Selection()
	var then collection.SelectedAsOf
	if w.c.Snapshot != 0 {
		selection.Snapshot = w.c.Snapshot
		if then, err = w.Collections.SelectedAsOf(ctx, selection, w.never(), better); err != nil {
			return job.Outcome{}, storeError{err}
		}
		better = then.Better
	}
	for !w.c.Listed {
		if ctx.Err() != nil {
			return job.Outcome{}, ctx.Err()
		}
		if w.run.PauseRequested() {
			return job.Pause(), nil
		}
		list, next, _, err := w.Collections.Chosen(ctx, selection, w.c.At, listAtOnce)
		if err != nil {
			return job.Outcome{}, storeError{err}
		}
		before := w.c
		var gone, refused []string
		err = w.save(func(ctx context.Context, q *gen.Queries) error {
			for i := range list {
				had, could := w.c.Result.NotOnTape, w.c.Result.Refused
				if err := w.enter(ctx, q, &list[i], better); err != nil {
					return err
				}
				if w.c.Snapshot != 0 && w.c.Result.NotOnTape > had {
					gone = append(gone, w.whyNot(&list[i]))
				}
				if w.c.Result.Refused > could {
					name := list[i].File.File.Path
					if w.c.To != "" {
						name = w.c.To + "/" + name
					}
					refused = append(refused, shown(name))
				}
			}
			w.c.At, w.c.Listed = next, next.Done
			return nil
		})
		if err != nil {
			w.c = before
			return job.Outcome{}, err
		}
		for i, line := range gone {
			if err := w.tell(before.Result.NotOnTape+int64(i)+1, "%s", line); err != nil {
				return job.Outcome{}, err
			}
		}
		for i, name := range refused {
			if err := w.tell(before.Result.Refused+int64(i)+1, "“%s” could not be written, because %s.", name, noSuchName); err != nil {
				return job.Outcome{}, err
			}
		}
		w.run.Detail(count(w.c.Total.Files, "file", "files") + " found")
		if err := w.reached(ctx, "listed"); err != nil {
			return job.Outcome{}, err
		}
	}
	if w.c.Files == 0 && w.c.Result.Refused == 0 {
		return job.Outcome{}, fault.New(fault.Conflict, "No tape that can be used has any of these files.")
	}
	if w.c.To != "" && w.r.OnConflict != storage.Skip {
		places, err := w.look(ctx)
		if err != nil {
			return job.Outcome{}, err
		}
		at, err := places.of(ctx, w.c.To)
		if err != nil {
			return job.Outcome{}, err
		}
		free, err := w.Folders.FreeBytes(ctx, at)
		if err != nil {
			return job.Outcome{}, w.diskError(ctx, w.c.To, at, err)
		}
		if free < w.c.Total.Bytes {
			return job.Outcome{}, stopError{fmt.Sprintf("Only %s are free at %s, and %s would come back there. Make room there, then resume the job.", size(free), path.Join(w.StorageDir, at.Path), size(w.c.Total.Bytes))}
		}
	}
	if w.c.Snapshot != 0 {
		w.c.Result.LeftOut = then.LeftOut
		if err := errors.Join(w.save(nil), w.snapshot(&then)); err != nil {
			return job.Outcome{}, err
		}
	}
	if n := w.c.Result.NotOnTape; n > 0 {
		if err := w.log("%s.", count(n, "file cannot come back, because no tape that can be used has it", "files cannot come back, because no tape that can be used has them")); err != nil {
			return job.Outcome{}, err
		}
	}
	if n := w.c.Result.OnlyDamaged; n > 0 {
		if err := w.log("%s. To read from it all the same, restore again and allow that.", count(n, "of them is on a tape that is marked as damaged", "of them are on tapes that are marked as damaged")); err != nil {
			return job.Outcome{}, err
		}
	}
	if n := w.c.Result.Older; n > 0 {
		if err := w.log("%s in an older version, because no tape that can be used has the current one.", count(n, "file comes back", "files come back")); err != nil {
			return job.Outcome{}, err
		}
	}
	if w.c.Files == 0 {
		return job.Outcome{}, noneRestored()
	}
	if _, err := w.needs(ctx); err != nil {
		return job.Outcome{}, err
	}
	w.run.Progress(w.c.Done, w.c.Total)
	return job.End(), nil
}

// snapshot says which one it is, and what it does not have. The job can have been added before
// the snapshot was taken, if it is for a time that was still to come.
func (w *work) snapshot(then *collection.SelectedAsOf) error {
	if err := w.run.SetTitle(title(&then.Selected, &w.c.TakenAt)); err != nil {
		return storeError{err}
	}
	if err := w.log("The files are those of the snapshot of %s.", w.c.TakenAt.UTC().Format(time.RFC3339)); err != nil {
		return err
	}
	for _, name := range then.LeftOutFiles {
		if err := w.log("“%s” is not in the snapshot, because it could not be read or was changed when that was taken. No other version comes back for it.", shown(name)); err != nil {
			return err
		}
	}
	if more := then.LeftOut - int64(len(then.LeftOutFiles)); more > 0 {
		return w.log("%s not in the snapshot either.", count(more, "more file like this is", "more files like this are"))
	}
	return nil
}

// whyNot says why a file of a snapshot is on no tape that can be used.
func (w *work) whyNot(f *collection.ChosenFile) string {
	var tapes, why []string
	for _, v := range f.Versions {
		if f.Chosen != 0 && v.N != f.Chosen {
			continue
		}
		for _, l := range v.Locations {
			if slices.Contains(tapes, l.Tape.ID) {
				continue
			}
			tapes = append(tapes, l.Tape.ID)
			switch l.Tape.Condition {
			case library.Lost, library.Destroyed, library.Retired, library.Replaced:
				why = append(why, fmt.Sprintf("%s is %s", l.Tape.ID, l.Tape.Condition))
			case library.Damaged:
				why = append(why, l.Tape.ID+" is marked as damaged")
			default:
				why = append(why, l.Tape.ID+" does not count")
			}
		}
	}
	name := shown(path.Join(w.StorageDir, f.File.File.Path))
	if len(why) == 0 {
		return fmt.Sprintf("“%s” cannot come back, because no tape has it any more.", name)
	}
	return fmt.Sprintf("“%s” cannot come back, because %s.", name, strings.Join(why, ", and "))
}

// enter puts a file on the list, with the places from which it is read.
func (w *work) enter(ctx context.Context, q *gen.Queries, f *collection.ChosenFile, better func(a, b library.Tape) int) error {
	var version collection.FileVersion
	var from []collection.Location
	onlyDamaged := false
	for _, v := range slices.Backward(f.Versions) { // the newest first
		if f.Chosen != 0 && v.N != f.Chosen || v.SHA256 == nil {
			continue
		}
		if from = places(v, nil, w.r.AllowDamagedTapes, better); from != nil {
			version = v
			break
		}
		onlyDamaged = onlyDamaged || places(v, nil, true, better) != nil
	}
	if from == nil {
		w.c.Result.NotOnTape++
		if onlyDamaged {
			w.c.Result.OnlyDamaged++
		}
		return nil
	}
	name := f.File.File.Path
	if w.c.To != "" {
		name = w.c.To + "/" + name
	}
	if err := storage.CheckName(name); err != nil {
		w.c.Result.Refused++
		w.Log.WarnContext(ctx, "a file cannot come back, because of its name", "job", w.run.ID, "file", shown(name), "err", err)
		return nil
	}
	// Two versions of a file can come back, and so can the files that two collections had
	// under one path.
	for i, first := 1, name; ; i++ {
		other, err := q.FindRestoreFile(ctx, gen.FindRestoreFileParams{Job: w.run.ID, Path: name})
		if errors.Is(err, sql.ErrNoRows) {
			break
		}
		if err != nil {
			return err
		}
		if [32]byte(other.Sha256) == [32]byte(*version.SHA256) {
			return nil // it was selected twice
		}
		end := fmt.Sprintf(".version-%d", version.N)
		if i > 1 {
			end += fmt.Sprintf("-%d", i)
		}
		name = withEnd(first, end)
	}
	if f.Chosen == 0 && version.N != f.N {
		w.c.Result.Older++
	}
	w.c.Files++
	w.c.Total.Files, w.c.Total.Bytes = w.c.Total.Files+1, w.c.Total.Bytes+version.Size
	err := q.AddRestoreFile(ctx, gen.AddRestoreFileParams{
		Job: w.run.ID, N: w.c.Files, Path: name, FileID: f.ID, Version: version.N, Sha256: version.SHA256[:],
	})
	if err != nil {
		return err
	}
	return w.enterReads(ctx, q, w.c.Files, version.Size, from)
}

// withEnd adds something to the name of a file, and shortens the name if it must.
func withEnd(file, end string) string {
	dir, name := path.Split(file)
	if cut := 255 - len(end); len(name) > cut {
		for cut > 0 && !utf8.RuneStart(name[cut]) {
			cut--
		}
		name = name[:cut]
	}
	return dir + name + end
}

func (w *work) enterReads(ctx context.Context, q *gen.Queries, n, size int64, from []collection.Location) error {
	for _, l := range from {
		read := gen.AddRestoreReadParams{
			Job: w.run.ID, TapeID: l.Location.Tape, Partition: l.Partition, StartBlock: l.Block, Offset: l.Offset, N: n, TapeFile: l.TapeFile, Size: l.Size,
		}
		if size == 0 {
			read.TapeID = 0 // there is nothing to read
		}
		if err := q.AddRestoreRead(ctx, read); err != nil {
			return err
		}
		if l.VerifiedAt == nil {
			w.c.Result.Unverified++
		}
	}
	return nil
}

// span is a part of a file, from its offset to its end.
type span [2]int64

// covered says whether some parts have all of another one.
func covered(done []span, from, end int64) bool {
	slices.SortFunc(done, func(a, b span) int { return int(min(1, max(-1, a[0]-b[0]))) })
	for _, s := range done {
		if s[0] <= from {
			from = max(from, s[1])
		}
	}
	return from >= end
}

// list reads a JSON list of restore_files.
func list[T any](text string) (l []T) {
	if text != "" {
		// Only this package writes it. Without it, the job reads a part again.
		_ = json.Unmarshal([]byte(text), &l)
	}
	return l
}

func listed[T any](l []T) string {
	if len(l) == 0 {
		return ""
	}
	text, err := json.Marshal(l)
	if err != nil {
		panic(err) // numbers are always valid
	}
	return string(text)
}

// failure is a file that could not be read from one place.
type failure struct {
	row  gen.RestoreFile
	from int64 // in tape_files
}

// again finds other places for files that could not be read, or takes them off the list. why
// completes the sentence "“x” could not be restored: …".
func (w *work) again(ctx context.Context, failures []failure, why string) error {
	if len(failures) == 0 {
		return nil
	}
	better, err := w.better(ctx)
	if err != nil {
		return storeError{err}
	}
	return w.againFrom(ctx, failures, why, better)
}

// againFrom is again with the order in which the other places are chosen.
func (w *work) againFrom(ctx context.Context, failures []failure, why string, better func(a, b library.Tape) int) error {
	ids := make([]int64, len(failures))
	for i, f := range failures {
		ids[i] = f.row.FileID
	}
	known, err := w.Collections.FilesByID(ctx, ids, w.c.Snapshot)
	if err != nil {
		return storeError{err}
	}
	before := w.c
	type given struct {
		row gen.RestoreFile
		end string // of the sentence about it
	}
	var lost, older []given
	err = w.save(func(ctx context.Context, q *gen.Queries) error {
		for _, f := range failures {
			// With another part of the same file, the row can have changed since.
			row, err := q.GetRestoreFile(ctx, gen.GetRestoreFileParams{Job: w.run.ID, N: f.row.N})
			if missing(err) {
				continue
			}
			if err != nil {
				return err
			}
			if slices.Contains(w.c.Hand, row.N) {
				continue // it is given up, because of another part
			}
			row.Failed = listed(append(list[int64](row.Failed), f.from))
			if err := q.SetRestoreFile(ctx, gen.SetRestoreFileParams{Failed: row.Failed, Done: row.Done, Job: w.run.ID, N: row.N}); err != nil {
				return err
			}
			v, ok := versionOf(known[row.FileID], row)
			if ok {
				var enough bool
				if enough, err = w.reread(ctx, q, row, v, better); err != nil {
					return err
				} else if enough {
					continue
				}
			}
			if last, found := w.older(known[row.FileID], row, v, better); ok && found {
				if err := w.takeOlder(ctx, q, row, v, last, better); err != nil {
					return err
				}
				older = append(older, given{row, fmt.Sprintf("comes back in an older version, of %s, because %s", last.ModTime.UTC().Format(time.DateOnly), why)})
				continue
			}
			end := ", and there is no other place to read it from."
			if ok && !w.r.AllowDamagedTapes && places(v, list[int64](row.Failed), true, better) != nil {
				end = ". Only a tape that is marked as damaged may still have it. To read it from there, restore it again and allow that."
			}
			lost = append(lost, given{row, "could not be restored: " + why + end})
			w.c.Result.Unreadable++
			w.c.Done.Files, w.c.Done.Bytes = w.c.Done.Files+1, w.c.Done.Bytes+v.Size-sum(list[span](row.Done))
			// settle deletes what is on the disk of it, and then the row.
			w.c.Hand = append(slices.Clone(w.c.Hand), row.N)
			if err := q.DeleteRestoreReadsOf(ctx, gen.DeleteRestoreReadsOfParams{Job: w.run.ID, N: row.N}); err != nil {
				return err
			}
			if err := q.SetRestoreFile(ctx, gen.SetRestoreFileParams{Failed: row.Failed, Job: w.run.ID, N: row.N}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		w.c = before
		return err
	}
	for i, l := range lost {
		if err := w.tell(w.c.Result.Unreadable-int64(len(lost)-1-i), "“%s” %s", shown(l.row.Path), l.end); err != nil {
			return err
		}
	}
	for i, o := range older {
		if err := w.tell(w.c.Result.Fallen-int64(len(older)-1-i), "“%s” %s.", shown(o.row.Path), o.end); err != nil {
			return err
		}
	}
	return w.settle(ctx)
}

// older returns the version that comes back in place of one that only damaged tapes had and that cannot be
// read: the one that would have come back without these tapes. There is none if somebody has chosen the version.
func (w *work) older(f collection.File, row gen.RestoreFile, v collection.FileVersion, better func(a, b library.Tape) int) (last collection.FileVersion, found bool) {
	if !w.r.AllowDamagedTapes || w.c.Snapshot != 0 || places(v, nil, false, better) != nil ||
		slices.ContainsFunc(w.r.Files, func(one File) bool { return one.ID == row.FileID }) {
		return last, false
	}
	for _, one := range slices.Backward(f.Versions) {
		if one.N < v.N && one.SHA256 != nil && places(one, nil, false, better) != nil {
			return one, true
		}
	}
	return last, false
}

// takeOlder puts an older version of a file on the list.
func (w *work) takeOlder(ctx context.Context, q *gen.Queries, row gen.RestoreFile, v, older collection.FileVersion, better func(a, b library.Tape) int) error {
	w.c.Result.Older++
	w.c.Result.Fallen++
	w.c.Done.Bytes -= sum(list[span](row.Done))
	w.c.Total.Bytes += older.Size - v.Size
	w.c.Hand = append(slices.Clone(w.c.Hand), row.N) // settle deletes what is on the disk
	row.Version, row.Sha256, row.Failed, row.Done = older.N, older.SHA256[:], "", ""
	if err := q.SetRestoreFileVersion(ctx, gen.SetRestoreFileVersionParams{Version: row.Version, Sha256: row.Sha256, Job: w.run.ID, N: row.N}); err != nil {
		return err
	}
	_, err := w.reread(ctx, q, row, older, better)
	return err
}

// instead returns the order in which other tapes are chosen for what was to be read from one that does not count any
// more. For a snapshot, it chooses again, so that the job asks for as few tapes as possible: those that it needs anyway
// come first.
func (w *work) instead(ctx context.Context) (func(a, b library.Tape) int, error) {
	better, err := w.better(ctx)
	if err != nil {
		return nil, storeError{err}
	}
	if w.c.Snapshot == 0 {
		return better, nil
	}
	selection, never := w.r.Selection(), w.never()
	selection.Snapshot = w.c.Snapshot
	then, err := w.Collections.SelectedAsOf(ctx, selection, never, better)
	if err != nil {
		return nil, storeError{err}
	}
	needed := func(t library.Tape) bool {
		return slices.ContainsFunc(w.c.Tapes, func(n need) bool { return n.Row == t.Row })
	}
	return func(a, b library.Tape) int {
		if a.Suspect != b.Suspect || never(a) != never(b) || (a.Condition == library.Damaged) != (b.Condition == library.Damaged) {
			return better(a, b)
		}
		return cmp.Or(compareBool(!needed(a), !needed(b)), then.Better(a, b))
	}, nil
}

// replan gives everything that was to be read from a tape to others that have it too. The rest stays with
// this one.
func (w *work) replan(ctx context.Context, tape int64) error {
	better, err := w.instead(ctx)
	if err != nil {
		return err
	}
	for after := int64(0); ; {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		rows, err := w.Store.Read().ListRestoreFilesOn(ctx, gen.ListRestoreFilesOnParams{Job: w.run.ID, After: after, Tape: tape, Count: listAtOnce})
		if err != nil {
			return storeError{err}
		}
		if len(rows) == 0 {
			w.c.Damaged = append(slices.Clone(w.c.Damaged), tape)
			return w.save(nil)
		}
		ids := make([]int64, len(rows))
		for i, row := range rows {
			ids[i] = row.FileID
		}
		known, err := w.Collections.FilesByID(ctx, ids, w.c.Snapshot)
		if err != nil {
			return storeError{err}
		}
		before := w.c
		err = w.save(func(ctx context.Context, q *gen.Queries) error {
			for _, row := range rows {
				if v, ok := versionOf(known[row.FileID], row); ok {
					if _, err := w.reread(ctx, q, row, v, better); err != nil {
						return err
					}
				}
			}
			return nil
		})
		if err != nil {
			w.c = before
			return err
		}
		after = rows[len(rows)-1].N
	}
}

func sum(done []span) (bytes int64) {
	for _, s := range done {
		bytes += s[1] - s[0]
	}
	return bytes
}

// reread replaces what has to be read of a file. It returns false if a part of it is nowhere.
func (w *work) reread(ctx context.Context, q *gen.Queries, row gen.RestoreFile, v collection.FileVersion, better func(a, b library.Tape) int) (bool, error) {
	from := places(v, list[int64](row.Failed), w.r.AllowDamagedTapes, better)
	if from == nil {
		return false, nil
	}
	done := list[span](row.Done)
	from = slices.DeleteFunc(from, func(l collection.Location) bool {
		return len(done) > 0 && covered(done, l.PartOffset, l.PartOffset+l.Size)
	})
	if err := q.DeleteRestoreReadsOf(ctx, gen.DeleteRestoreReadsOfParams{Job: w.run.ID, N: row.N}); err != nil {
		return false, err
	}
	return true, w.enterReads(ctx, q, row.N, v.Size, from)
}

// versionOf returns the version of a file that is on the list. Its number changes if the file
// on the NAS gets that content again.
func versionOf(f collection.File, row gen.RestoreFile) (collection.FileVersion, bool) {
	same := func(v collection.FileVersion) bool {
		return v.SHA256 != nil && [32]byte(*v.SHA256) == [32]byte(row.Sha256)
	}
	i := slices.IndexFunc(f.Versions, func(v collection.FileVersion) bool { return v.N == row.Version && same(v) })
	if i < 0 {
		i = slices.IndexFunc(f.Versions, same)
	}
	if i < 0 {
		return collection.FileVersion{}, false
	}
	return f.Versions[i], true
}

func missing(err error) bool { return errors.Is(err, sql.ErrNoRows) }
