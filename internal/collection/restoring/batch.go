package restoring

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"path"
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/pack"
	"github.com/tapeshelf-org/tapeshelf/internal/pipeline"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// This file reads files from a mounted tape and gives them their names.

const (
	// batchFiles and batchBytes are how much the job can have to read again after an
	// interruption, besides that of one large file. Each batch takes three transactions.
	batchFiles = 200
	batchBytes = 4e9
)

// incoming is a file, or a part of one, that is read now.
type incoming struct {
	gen.RestoreRead
	row     gen.RestoreFile
	version collection.FileVersion
	from    collection.Location
	entry   string // under which path it was written, for a file in a pack
	at      storage.Place

	file *storage.NewFile // nil before it was made, and after it was closed
	// read means that the tape was asked. Then err says what came of it: nil is the content
	// that was written.
	read bool
	err  error
	// refused says why this file cannot be on that disk, or "".
	refused string
}

// part says whether the tape has only a part of the file.
func (i *incoming) part() bool { return i.from.Size < i.version.Size }

func (i *incoming) temporary(job int64) string { return storage.Temporary(i.row.Path, job, i.row.N) }

// tape reads everything that the job needs from a tape. Without a volume, it makes the empty
// files, for which no tape is necessary. done is false if something is left.
func (w *work) tape(ctx context.Context, v *volume, n *need) (out job.Outcome, done bool, err error) {
	row, name := int64(0), ""
	if n != nil {
		row, name = n.Row, n.ID
	}
	for {
		if ctx.Err() != nil {
			return out, false, ctx.Err()
		}
		if w.run.PauseRequested() {
			return job.Pause(), false, nil
		}
		if name != "" {
			w.run.Detail(fmt.Sprintf("Reading %s: %d of %s done", name, w.c.Done.Files, count(w.c.Total.Files, "file", "files")))
		}
		rows, err := w.Store.Read().ListRestoreReads(ctx, gen.ListRestoreReadsParams{Job: w.run.ID, Tape: row, Count: batchFiles})
		if err != nil {
			return out, false, storeError{err}
		}
		if len(rows) == 0 {
			return out, true, nil
		}
		if err := w.batch(ctx, v, rows); errors.Is(err, pipeline.ErrStopped) {
			return job.Pause(), false, nil
		} else if err != nil {
			return out, false, err
		}
	}
}

// load finds out everything about the next files, and returns those that go together. The
// others were not found on the tape any more.
func (w *work) load(ctx context.Context, v *volume, rows []gen.ListRestoreReadsRow) (batch []*incoming, gone []failure, err error) {
	var ids, writtenAs []int64
	for _, r := range rows {
		ids = append(ids, r.RestoreFile.FileID)
	}
	known, err := w.Collections.FilesByID(ctx, ids, w.c.Snapshot)
	if err != nil {
		return nil, nil, storeError{err}
	}
	bytes := int64(0)
	for _, r := range rows {
		i := &incoming{RestoreRead: r.RestoreRead, row: r.RestoreFile}
		var ok bool
		if i.version, ok = versionOf(known[i.row.FileID], i.row); ok {
			at := slices.IndexFunc(i.version.Locations, func(l collection.Location) bool {
				return l.TapeFile == r.RestoreRead.TapeFile && l.Offset == r.RestoreRead.Offset
			})
			if ok = at >= 0; ok {
				i.from = i.version.Locations[at]
			}
		}
		if !ok || v != nil && v.names[tape.Position{Partition: i.Partition, Block: i.StartBlock}] == "" {
			gone = append(gone, failure{i.row, r.RestoreRead.TapeFile})
			continue
		}
		// A part is many gigabytes long, so it goes alone.
		if len(batch) > 0 && (i.part() || batch[0].part() || bytes+i.from.Size > batchBytes) {
			break
		}
		bytes += i.from.Size
		batch = append(batch, i)
		if i.from.Pack != 0 {
			writtenAs = append(writtenAs, i.from.WrittenAs)
		}
	}
	if len(writtenAs) == 0 {
		return batch, gone, nil
	}
	var paths map[int64]string
	err = w.Store.ReadTx(ctx, func(q *gen.Queries) (err error) {
		paths, err = catalog.In(ctx, q).Paths(writtenAs)
		return err
	})
	if err != nil {
		return nil, nil, storeError{err}
	}
	for _, i := range batch {
		i.entry = paths[i.from.WrittenAs]
	}
	return batch, gone, nil
}

// batch brings some files back.
func (w *work) batch(ctx context.Context, v *volume, rows []gen.ListRestoreReadsRow) (err error) {
	files, gone, err := w.load(ctx, v, rows)
	if err != nil {
		return err
	}
	if err := w.again(ctx, gone, "its tape does not have it where the catalog says"); err != nil || len(files) == 0 {
		return err
	}
	places, err := w.look(ctx)
	if err != nil {
		return err
	}
	needed := map[string]int64{}
	for _, f := range files {
		if f.at, err = places.of(ctx, f.row.Path); err != nil {
			return err
		}
		needed[f.at.Path] += f.from.Size
	}
	if w.r.OnConflict == storage.Skip {
		if files, err = w.skip(ctx, files); err != nil || len(files) == 0 {
			return err
		}
	}
	for _, p := range places.places {
		if needed[p.Path] == 0 {
			continue
		}
		free, err := w.Folders.FreeBytes(ctx, p)
		if err != nil {
			return w.diskError(ctx, p.Path, p, err)
		}
		if free < needed[p.Path] {
			return stopError{fmt.Sprintf("Only %s are free at %s, and the next files need %s. Make room there, then resume the job. What has come back stays.", size(free), path.Join(w.StorageDir, p.Path), size(needed[p.Path]))}
		}
	}

	// What there is of a part must not be deleted, unless it is the first one.
	w.c.Hand = nil
	for _, f := range files {
		if f.row.Done == "" {
			w.c.Hand = append(w.c.Hand, f.row.N)
		}
	}
	if err := w.save(nil); err != nil {
		return err
	}
	if err := w.reached(ctx, "hand"); err != nil {
		return err
	}
	defer func() {
		for _, f := range files {
			if f.file != nil {
				_ = f.file.Close() // what went wrong is known already
			}
		}
	}()
	err = w.create(ctx, files)
	if err == errAfresh {
		return nil // there is another list now
	}
	if err == nil {
		err = w.contents(ctx, v, files)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// What is complete comes back also after an error, so that nothing is read twice.
	return errors.Join(err, w.complete(ctx, files))
}

// skip takes files off the list that are there already, so that no tape is read for them.
func (w *work) skip(ctx context.Context, files []*incoming) (left []*incoming, err error) {
	var there []*incoming
	for _, f := range files {
		exists, err := w.Folders.Exists(ctx, f.at, f.row.Path)
		if err != nil && refusedBecause(err) == "" {
			return nil, w.diskError(ctx, f.row.Path, f.at, err)
		}
		if exists && f.row.Done == "" {
			there = append(there, f)
		} else {
			left = append(left, f)
		}
	}
	if len(there) == 0 {
		return left, nil
	}
	before := w.c
	w.c.Result.Skipped += int64(len(there))
	for _, f := range there {
		w.c.Done.Files, w.c.Done.Bytes = w.c.Done.Files+1, w.c.Done.Bytes+f.version.Size
	}
	err = w.save(func(ctx context.Context, q *gen.Queries) error {
		for _, f := range there {
			if err := q.DeleteRestoreFile(ctx, gen.DeleteRestoreFileParams{Job: w.run.ID, N: f.row.N}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		w.c = before
	}
	w.run.Progress(w.c.Done, w.c.Total)
	return left, err
}

// create makes the files under their temporary names.
func (w *work) create(ctx context.Context, files []*incoming) (err error) {
	for _, f := range files {
		if f.row.Done != "" {
			if f.file, err = w.Folders.Reopen(ctx, f.at, f.temporary(w.run.ID)); errors.Is(err, fs.ErrNotExist) {
				if err := w.afresh(ctx, f); err != nil {
					return err
				}
				return errAfresh
			}
		} else {
			// Nobody else may read it as long as it is not known who may.
			f.file, err = w.Folders.Create(ctx, f.at, f.temporary(w.run.ID), storage.Creation{Private: f.version.Owner != nil, Follow: w.follow()})
			if f.file != nil {
				add(&w.c.Result.WithoutFolders, f.file.Refused)
			}
		}
		if f.refused = refusedBecause(err); err != nil && f.refused == "" {
			return w.diskError(ctx, f.row.Path, f.at, err)
		}
	}
	return nil
}

// errAfresh is the answer of create if a file in parts begins again.
var errAfresh = errors.New("the parts of a file are read again")

// afresh begins again with a file in parts, because somebody has deleted what there was.
func (w *work) afresh(ctx context.Context, f *incoming) error {
	better, err := w.better(ctx)
	if err != nil {
		return storeError{err}
	}
	before, enough := w.c, false
	w.c.Done.Bytes -= sum(list[span](f.row.Done))
	f.row.Done = ""
	err = w.save(func(ctx context.Context, q *gen.Queries) error {
		if err := q.SetRestoreFile(ctx, gen.SetRestoreFileParams{Failed: f.row.Failed, Job: w.run.ID, N: f.row.N}); err != nil {
			return err
		}
		enough, err = w.reread(ctx, q, f.row, f.version, better)
		return err
	})
	if err != nil {
		w.c = before
		return err
	}
	if !enough {
		return w.again(ctx, []failure{{row: f.row}}, "somebody has deleted what had come back of it")
	}
	return nil
}

// target takes the content of one file. If the disk does not take this one file, the rest of
// it is thrown away, and the others go on.
type target struct {
	ctx context.Context
	w   *work
	f   *incoming
	to  io.Writer
}

func (w *work) target(ctx context.Context, f *incoming) io.Writer {
	if f.file == nil || f.refused != "" {
		return io.Discard
	}
	offset := int64(0)
	if f.part() {
		offset = f.from.PartOffset
	}
	return &target{ctx, w, f, f.file.Writer(ctx, offset)}
}

func (t *target) Write(p []byte) (int, error) {
	if t.f.refused != "" {
		return len(p), nil
	}
	if err := t.w.reached(t.ctx, "write"); err != nil {
		return 0, t.w.diskError(t.ctx, t.f.row.Path, t.f.at, err)
	}
	if _, err := t.to.Write(p); err != nil {
		if t.f.refused = refusedBecause(err); t.f.refused == "" {
			return 0, t.w.diskError(t.ctx, t.f.row.Path, t.f.at, err)
		}
	}
	return len(p), nil
}

// contents reads the content of the files, in their order.
func (w *work) contents(ctx context.Context, v *volume, files []*incoming) error {
	settings, err := w.Settings(ctx)
	if err != nil {
		return storeError{err}
	}
	options := pipeline.Configured(settings.Writing, "", 0) // nothing is written to the tape
	options.Stop = w.run.PauseRequested
	if w.tune != nil {
		w.tune(&options)
	}
	files = slices.DeleteFunc(slices.Clone(files), func(f *incoming) bool { return f.refused != "" })
	before := w.c.Done
	began := time.Now()
	read := int64(0)
	show := func(bytes int64) {
		w.run.Progress(job.Amount{Bytes: min(before.Bytes+read+bytes, w.c.Total.Bytes), Files: before.Files}, w.c.Total)
		if spent := time.Since(began); spent >= time.Second && read+bytes > 0 {
			w.run.Measured(int64(float64(read+bytes) / spent.Seconds()))
		}
	}
	for len(files) > 0 {
		n := 1
		if v == nil {
			// An empty file has nothing that could be wrong.
			files[0].read = true
		} else if first := files[0]; first.from.Pack != 0 {
			for n < len(files) && files[n].from.TapeFile == first.from.TapeFile {
				n++
			}
			if err := w.packed(ctx, v, files[:n], show); err != nil {
				return err
			}
		} else {
			// Single files that follow each other go together, so that the tape keeps running.
			for n < len(files) && files[n].from.Pack == 0 {
				n++
			}
			options.Progress = func(p pipeline.Progress) { show(p.Bytes) }
			if err := w.single(ctx, v, files[:n], options); err != nil {
				return err
			}
		}
		for _, f := range files[:n] {
			read += f.from.Size
		}
		if files = files[n:]; len(files) > 0 && w.run.PauseRequested() {
			return pipeline.ErrStopped
		}
	}
	return nil
}

func (w *work) single(ctx context.Context, v *volume, files []*incoming, o pipeline.Options) error {
	writing, next := 0, 0
	_, err := w.pipeline(w.drive.Info().Serial).Read(ctx, v, func(yield func(pipeline.Expected) bool) {
		for _, f := range files {
			e := pipeline.Expected{Name: v.names[tape.Position{Partition: f.Partition, Block: f.StartBlock}], Size: f.from.Size, SHA256: *f.version.SHA256}
			if f.part() && f.from.PartSHA256 != nil {
				e.SHA256 = *f.from.PartSHA256
			}
			if !yield(e) {
				return
			}
		}
	}, o, func(pipeline.Expected) (io.Writer, error) {
		// done is called for each file, so next is the one whose content begins.
		writing = next
		return w.target(ctx, files[writing]), nil
	}, func(r pipeline.Verified) error {
		files[next].read, files[next].err = true, r.Err
		next++
		return nil
	})
	return err
}

// packed reads files from one pack in one pass.
func (w *work) packed(ctx context.Context, v *volume, files []*incoming, show func(int64)) error {
	name := v.names[tape.Position{Partition: files[0].Partition, Block: files[0].StartBlock}]
	// Several files can have the same content, which the pack has once.
	byOffset := map[int64][]*incoming{}
	var entries []pack.Entry
	for _, f := range files {
		if byOffset[f.Offset] == nil {
			entries = append(entries, pack.Entry{Name: f.entry, Offset: f.Offset, Size: f.version.Size, SHA256: *f.version.SHA256})
		}
		byOffset[f.Offset] = append(byOffset[f.Offset], f)
	}
	read := int64(0)
	to := func(e pack.Entry) io.Writer {
		var all []io.Writer
		for _, f := range byOffset[e.Offset] {
			all = append(all, w.target(ctx, f))
		}
		return io.MultiWriter(all...)
	}
	done := func(e pack.Entry, err error) {
		for _, f := range byOffset[e.Offset] {
			f.read, f.err = true, err
			read += e.Size
		}
		show(read)
	}
	var nearby []pack.Entry
	err := pack.Read(ctx, v, name, entries, func(e pack.Entry) (io.Writer, error) { return to(e), nil }, func(e pack.Entry, err error) error {
		done(e, err)
		if errors.Is(err, tape.ErrMedia) {
			nearby = append(nearby, e)
		}
		return nil
	})
	if err != nil {
		return err
	}
	// Read leaves out what is near a place that cannot be read. Each of those can be fine.
	for _, e := range nearby {
		err := pack.ReadOne(ctx, to(e), v, name, e)
		if _, ends := errors.AsType[*pipeline.TapeError](err); ends || ctx.Err() != nil {
			return err
		}
		if stop, ok := errors.AsType[stopError](err); ok {
			return stop
		}
		for _, f := range byOffset[e.Offset] {
			f.err = err
		}
	}
	return nil
}

// complete gives the files their names that have all of their content, and decides what
// happens to the others.
func (w *work) complete(ctx context.Context, files []*incoming) error {
	var good []*incoming
	var unread []failure
	var refused []*incoming
	without := map[string]int64{}
	for _, f := range files {
		switch {
		case f.refused != "":
			refused = append(refused, f)
		case f.read && f.err == nil:
			good = append(good, f)
		case f.read:
			w.Log.WarnContext(ctx, "a file could not be read from a tape", "job", w.run.ID, "file", shown(f.row.Path), "tape", f.from.Tape.ID, "block", f.StartBlock, "err", f.err)
			unread = append(unread, failure{f.row, f.from.TapeFile})
		}
	}
	var open []*storage.NewFile
	var named []ready
	for _, f := range good {
		if !f.part() {
			missing, err := f.file.Finish(ctx, storage.Details{ModTime: f.version.ModTime, Owner: f.version.Owner, Attributes: f.version.Attributes, Follow: w.follow()})
			if err != nil {
				return w.diskError(ctx, f.row.Path, f.at, err)
			}
			for _, what := range missing {
				without[what]++
			}
			named = append(named, ready{f.row.N, f.version.Size})
		}
		open = append(open, f.file)
	}
	if err := w.Folders.Store(ctx, open); err != nil {
		for _, f := range good {
			f.file = nil
		}
		return w.diskError(ctx, good[0].row.Path, good[0].at, err)
	}
	for _, f := range good {
		f.file = nil
	}
	if len(good) > 0 && good[0].part() {
		if err := w.partIsThere(ctx, good[0]); err != nil {
			return err
		}
	} else if len(good) > 0 {
		// Those that are not ready must go before they are forgotten.
		for _, f := range files {
			if f.read && f.err == nil && f.refused == "" {
				continue
			}
			if err := w.remove(ctx, f); err != nil {
				return err
			}
		}
		add(&w.c.Result.Without, without)
		w.c.Hand, w.c.Ready = nil, named
		if err := w.save(nil); err != nil {
			return err
		}
		if err := w.reached(ctx, "ready"); err != nil {
			return err
		}
		if err := w.publish(ctx, false); err != nil {
			return err
		}
	} else if err := w.settle(ctx); err != nil {
		return err
	}
	if err := w.refuse(ctx, refused); err != nil {
		return err
	}
	byReason := map[string][]failure{}
	for _, f := range unread {
		i := slices.IndexFunc(files, func(i *incoming) bool { return i.row.N == f.row.N })
		if errors.Is(files[i].err, pipeline.ErrMismatch) {
			drives.ReadWrong(w.drive) // it notices by itself what cannot be read
		}
		byReason[reason(files[i])] = append(byReason[reason(files[i])], f)
	}
	for _, why := range slices.Sorted(maps.Keys(byReason)) {
		if err := w.again(ctx, byReason[why], why); err != nil {
			return err
		}
	}
	w.run.Progress(w.c.Done, w.c.Total)
	return nil
}

func reason(f *incoming) string {
	switch {
	case errors.Is(f.err, pipeline.ErrMismatch):
		return f.from.Tape.ID + " does not have what was written to it"
	case errors.Is(f.err, fs.ErrNotExist):
		return f.from.Tape.ID + " does not have it"
	}
	return f.from.Tape.ID + " cannot be read there"
}

// add adds counts to those in all, which is a new map afterwards: a copy of the checkpoint can
// still have the old one.
func add(all *map[string]int64, more map[string]int64) {
	if len(more) == 0 {
		return
	}
	sum := maps.Clone(*all)
	if sum == nil {
		sum = map[string]int64{}
	}
	for what, n := range more {
		sum[what] += n
	}
	*all = sum
}

func (w *work) remove(ctx context.Context, f *incoming) error {
	if f.file != nil {
		_ = f.file.Close()
		f.file = nil
	}
	if err := w.Folders.Remove(ctx, f.at, f.temporary(w.run.ID)); err != nil && refusedBecause(err) == "" {
		return w.diskError(ctx, f.row.Path, f.at, err)
	}
	return nil
}

// refuse takes files off the list that cannot be on that disk.
func (w *work) refuse(ctx context.Context, files []*incoming) error {
	for _, f := range files {
		if err := w.remove(ctx, f); err != nil {
			return err
		}
		w.c.Result.Refused++
		w.c.Done.Files, w.c.Done.Bytes = w.c.Done.Files+1, w.c.Done.Bytes+f.version.Size-sum(list[span](f.row.Done))
		err := w.save(func(ctx context.Context, q *gen.Queries) error {
			return q.DeleteRestoreFile(ctx, gen.DeleteRestoreFileParams{Job: w.run.ID, N: f.row.N})
		})
		if err != nil {
			return err
		}
		if err := w.tell(w.c.Result.Refused, "“%s” could not be written, because %s.", shown(f.row.Path), f.refused); err != nil {
			return err
		}
	}
	return nil
}

// partIsThere notes that a part of a file is on the disk. The step verify does the rest.
func (w *work) partIsThere(ctx context.Context, f *incoming) error {
	before := w.c
	w.c.Hand = nil
	w.c.Done.Bytes += f.from.Size
	err := w.save(func(ctx context.Context, q *gen.Queries) error {
		done := append(list[span](f.row.Done), span{f.from.PartOffset, f.from.PartOffset + f.from.Size})
		if err := q.SetRestoreFile(ctx, gen.SetRestoreFileParams{Failed: f.row.Failed, Done: listed(done), Job: w.run.ID, N: f.row.N}); err != nil {
			return err
		}
		r := f.RestoreRead
		return q.DeleteRestoreRead(ctx, gen.DeleteRestoreReadParams{Job: r.Job, TapeID: r.TapeID, Partition: r.Partition, StartBlock: r.StartBlock, Offset: r.Offset, N: r.N})
	})
	if err != nil {
		w.c = before
	}
	return err
}

// publish gives the files in Ready their names, and takes them off the list. after is true
// after an interruption: then some can have their names already.
func (w *work) publish(ctx context.Context, after bool) error {
	places, err := w.look(ctx)
	if err != nil {
		return err
	}
	type folder struct{ id, path string }
	changed := map[folder]func() error{}
	var settled []int64
	was := w.c
	for _, r := range w.c.Ready {
		row, err := w.Store.Read().GetRestoreFile(ctx, gen.GetRestoreFileParams{Job: w.run.ID, N: r.N})
		if err != nil {
			return storeError{err}
		}
		at, err := places.of(ctx, row.Path)
		if err != nil {
			w.c = was
			return err
		}
		as, err := w.Folders.Settle(ctx, at, storage.Temporary(row.Path, w.run.ID, r.N), row.Path, w.r.OnConflict)
		if errors.Is(err, fs.ErrNotExist) {
			// It has its name, or somebody has deleted it. Then it is read again.
			exists := false
			if after {
				exists, err = w.Folders.Exists(ctx, at, row.Path)
			}
			if exists {
				as, err = row.Path, nil
			} else if err == nil || errors.Is(err, fs.ErrNotExist) {
				continue
			}
		}
		if err != nil {
			w.c = was
			return w.diskError(ctx, row.Path, at, err)
		}
		changed[folder{at.Path, path.Dir(row.Path)}] = func() error {
			if err := w.Folders.SyncFolder(ctx, at, row.Path); err != nil {
				return w.diskError(ctx, row.Path, at, err)
			}
			return nil
		}
		settled = append(settled, r.N)
		w.c.Done.Files, w.c.Done.Bytes = w.c.Done.Files+1, w.c.Done.Bytes+r.Size
		switch {
		case as == "":
			w.c.Result.Skipped++
			continue
		case as != row.Path:
			w.c.Result.Renamed++
		}
		w.c.Result.Restored.Files, w.c.Result.Restored.Bytes = w.c.Result.Restored.Files+1, w.c.Result.Restored.Bytes+r.Size
		if err := w.reached(ctx, "named"); err != nil {
			w.c = was
			return err
		}
	}
	for _, sync := range changed {
		if err := sync(); err != nil {
			w.c = was
			return err
		}
	}
	w.c.Hand, w.c.Ready = nil, nil
	err = w.save(func(ctx context.Context, q *gen.Queries) error {
		for _, n := range settled {
			if err := q.DeleteRestoreFile(ctx, gen.DeleteRestoreFileParams{Job: w.run.ID, N: n}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		w.c = was
		return err
	}
	w.run.Progress(w.c.Done, w.c.Total)
	return w.reached(ctx, "stored")
}

// settle finishes what an interruption has left, so that nothing is under a temporary name
// besides files in parts.
func (w *work) settle(ctx context.Context) error {
	if len(w.c.Ready) > 0 {
		if err := w.publish(ctx, true); err != nil {
			return err
		}
	}
	if len(w.c.Hand) == 0 {
		return nil
	}
	places, err := w.look(ctx)
	if err != nil {
		return err
	}
	var dead []int64
	for _, n := range w.c.Hand {
		row, err := w.Store.Read().GetRestoreFile(ctx, gen.GetRestoreFileParams{Job: w.run.ID, N: n})
		if missing(err) {
			continue
		}
		if err != nil {
			return storeError{err}
		}
		at, err := places.of(ctx, row.Path)
		if err != nil {
			return err
		}
		if err := w.remove(ctx, &incoming{row: row, at: at}); err != nil {
			return err
		}
		reads, err := w.Store.Read().CountRestoreReadsOf(ctx, gen.CountRestoreReadsOfParams{Job: w.run.ID, N: n})
		if err != nil {
			return storeError{err}
		}
		if reads == 0 {
			dead = append(dead, n) // see again
		}
	}
	w.c.Hand = nil
	return w.save(func(ctx context.Context, q *gen.Queries) error {
		for _, n := range dead {
			if err := q.DeleteRestoreFile(ctx, gen.DeleteRestoreFileParams{Job: w.run.ID, N: n}); err != nil {
				return err
			}
		}
		return nil
	})
}
