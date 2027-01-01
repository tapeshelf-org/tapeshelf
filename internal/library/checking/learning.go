package checking

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/pack"
	"github.com/tapeshelf-org/tapeshelf/internal/pipeline"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// This file is about a tape of which the catalog may not know everything; see library.Tape.Unlisted. The
// check adds what is missing to the catalog before it compares anything, and then compares these files
// like all others, so each of them is read twice. The first source is the list that the tape has of
// itself. If that is damaged, the files themselves say what they are:
//
//   - A file has its path, its time and its content. If the tape has several with one path, the numbers in
//     their names say which is newer. This is the only case in which they decide: otherwise the list does,
//     because a file that was changed and changed back is not written again, and then the current version has
//     the smaller number. Without the list nobody can know that. If the catalog has the path already, what it has stays the newest,
//     because a file whose writing was interrupted looks like any other. Among other versions, such as those in
//     packs or on other tapes, the time of the last change decides.
//   - A pack has all of that for each file in it, and the owner and the extended attributes. It is in the
//     folder of its item, so the other files there belong to that too. The rules of the collection find the
//     item of all others, if it still has their folder.
//   - A part of a file that was larger than a tape is a file of its own, with the name that it has on the
//     tape. Nobody knows how large the whole file was.
//
// Two files with the same content are on a tape only once, so the other paths of a content are lost with the
// list, and the log says so.
//
// What is learned is stored every minute, and what the catalog has already is not read again, so an
// interruption costs little. The tape is no longer Unlisted when everything was learned. If something cannot
// be read, it stays so, and the check fails.
//
// Only a check learns. All others who read a whole tape made a plan with what the catalog had, so they
// refuse such a tape before they begin. One that is marked as damaged they take as it is, because what the
// catalog knows of it is all that they can save.
//
// If nothing shows that the last session on the tape ended with an unmount (tape.Tape.Unmounted), the files can be
// in no index that an unmount has written. A later power cut could take them then, although they count from now on:
// the next mount for writing would begin with a repair, and a cut during that can take the end of the data. So the
// check closes the tape before it learns anything, and nobody repairs it again; see library.Tx.CloseForGood.
//
// A check also learns what is on a damaged tape, and that is often the only way: if the list on the tape is
// damaged, every check fails, so the tape never counts again. What is learned does not count either, and
// it does not change how the check ends; see library.Tx.Learned.

// unlisted finds out whether the catalog knows everything that is on the tape, and changes that.
func (w *work) unlisted(ctx context.Context, v tape.Volume, all []tape.File) error {
	t, err := w.Library.Tape(ctx, w.c.Tape)
	if err != nil {
		return storeError{err}
	}
	if t.Condition != library.OK && w.taker != nil {
		w.c.Looked = true
		return nil
	}
	if !t.Unlisted {
		unknown, err := w.unknownFiles(ctx, all)
		if err != nil {
			return err
		}
		known := len(unknown) == 0
		if !known {
			if known, err = w.leftBehind(ctx, v, t); err != nil {
				return err
			}
		}
		if known {
			w.c.Looked = true
			return nil
		}
		if err := w.Library.Change(ctx, func(tx *library.Tx) error { return tx.SetUnlisted(t.ID, true) }); err != nil {
			return storeError{err}
		}
		if t.Unlisted = true; w.taker == nil {
			if err := w.log("%s has %s that the catalog does not know, and it was written after the last time that the catalog knows, or nobody can say when.", t.ID, count(int64(len(unknown)), "file", "files")); err != nil {
				return err
			}
		}
	}
	if w.taker != nil {
		return library.RefuseUnlisted([]library.Tape{t}, "So this job cannot take everything from it.")
	}
	return w.learn(ctx, v, t, all)
}

// leftBehind says whether files that the catalog does not know can only be what an interrupted job has
// left: the tape says that it was not written after the last time of which the catalog knows.
func (w *work) leftBehind(ctx context.Context, v tape.Volume, t library.Tape) (bool, error) {
	f, err := ontape.Open(ctx, v)
	switch {
	case err == nil:
		return t.WrittenAt != nil && !f.WrittenAt.After(*t.WrittenAt), nil
	case errors.Is(err, ontape.ErrNone): // no job has ended with it
		return true, nil
	case tape.IsFinal(err) || ctx.Err() != nil:
		return false, err
	}
	return false, nil // damaged, or from a newer version of tapeshelf
}

// unknownFiles returns the files on the tape that the catalog does not have there.
func (w *work) unknownFiles(ctx context.Context, all []tape.File) (unknown []tape.File, err error) {
	at, empty := map[tape.Position]bool{}, map[string]bool{}
	for after := (catalog.Recorded{}); ; {
		page, err := w.Catalog.ToCheck(ctx, w.c.Row, after, atOnce)
		if err != nil {
			return nil, storeError{err}
		}
		if len(page) == 0 {
			break
		}
		for _, f := range page {
			if after = f.Recorded; f.Partition == "" {
				empty[f.Path] = true
			} else {
				at[placeOf(f.Recorded)] = true
			}
		}
	}
	for _, f := range all {
		if !ontape.Own(f.Path) && (f.Size == 0 && !empty[ontape.Original(f.Path)] || f.Size > 0 && !at[f.Position]) {
			unknown = append(unknown, f)
		}
	}
	return unknown, nil
}

// learning is one call of learn.
type learning struct {
	*work
	v          tape.Volume
	t          library.Tape
	collection int64
	lines      []catalog.Described // that are not stored yet
	stored     time.Time
	total      job.Amount // of the files that the catalog does not know
	done       int64
	shown      time.Time
	// versions has the content of each file that is not in a pack, by its path and by the number in its name on
	// the tape. It has only paths with several of them, and only what was read or is in the catalog.
	versions map[string]map[int]catalog.SHA256
}

// learn adds the files of the tape to the catalog that it does not have.
func (w *work) learn(ctx context.Context, v tape.Volume, t library.Tape, all []tape.File) error {
	l := &learning{work: w, v: v, t: t, stored: time.Now()}
	var collections []catalog.Collection
	err := w.Store.ReadTx(ctx, func(q *gen.Queries) (err error) {
		collections, err = catalog.In(ctx, q).Collections()
		return err
	})
	if err != nil {
		return storeError{err}
	}
	for _, c := range collections {
		if c.Slug == t.Collection {
			l.collection = c.ID
		}
	}
	if err := w.closeInterrupted(ctx, t, all); err != nil {
		return err
	}
	listed, err := l.fromList(ctx)
	if err != nil {
		return err
	}
	unknown, err := w.unknownFiles(ctx, all)
	if err != nil {
		return err
	}
	failed := int64(0)
	if len(unknown) > 0 {
		for _, f := range unknown {
			l.total.Files, l.total.Bytes = l.total.Files+1, l.total.Bytes+f.Size
		}
		if err := w.log("%s has %s, or packs, that the catalog does not know. They are read first and added to the catalog, and then everything is compared.", t.ID, count(l.total.Files, "file", "files")); err != nil {
			return err
		}
		if listed {
			// What the list does not have was left by a job that was interrupted.
		} else if err := w.log("The list of files on the tape cannot be used. If several files had the same content, the tape has it once, and only that list had their other paths."); err != nil {
			return err
		}
		if err := l.findVersions(ctx, all); err != nil {
			return err
		}
		failed, err = l.fromFiles(ctx, unknown)
		// Also after an error, so that nothing is read twice.
		if _, storing := errors.AsType[storeError](err); !storing {
			if stored := l.store(); stored != nil {
				return stored
			}
		}
		if err != nil {
			return err
		}
	}
	if failed == 0 {
		if err := w.Library.Change(ctx, func(tx *library.Tx) error { return tx.SetUnlisted(t.ID, false) }); err != nil {
			return storeError{err}
		}
		says := "The catalog knows everything now that is on %s."
		if len(unknown) > 0 && !listed { // but maybe not every path; see above
			says = "The catalog has the content of every file now that is on %s."
		}
		if err := w.log(says, t.ID); err != nil {
			return err
		}
	} else if err := w.log("%s on %s, or packs, cannot be read, so the catalog still does not know everything that is on it.", count(failed, "file", "files"), t.ID); err != nil {
		return err
	}
	sum, err := w.Catalog.SumToCheck(ctx, w.c.Row)
	if err != nil {
		return storeError{err}
	}
	w.c.Total = job.Amount{Bytes: sum.Bytes, Files: sum.Files}
	w.c.Looked, w.c.Unlisted = true, failed > 0
	return w.save()
}

// closeInterrupted closes a tape of which the check is going to learn files, if its last session may have been
// interrupted. Without an end of data, nothing is ever written to it, and what it shows is from an unmount.
func (w *work) closeInterrupted(ctx context.Context, t library.Tape, all []tape.File) error {
	if w.unmounted || w.c.NoEnd {
		return nil
	}
	if unknown, err := w.unknownFiles(ctx, all); err != nil || len(unknown) == 0 {
		return err
	}
	before := w.c.Closed
	w.c.Closed = before || !t.Full
	var tx *library.Tx
	err := w.store(func(ctx context.Context, q *gen.Queries) (err error) {
		if tx, err = w.Library.In(ctx, q); err != nil {
			return err
		}
		return tx.CloseForGood(t.ID)
	})
	if err != nil {
		w.c.Closed = before
		return storeError{err}
	}
	w.Library.Publish(tx)
	if t.Full {
		return nil
	}
	return w.log("Nothing shows that %s was unmounted properly after the last write, and it has files that the catalog does not know. From now on they count, and a power cut during another write could take them. So %s is closed: it gets no more files, and nothing repairs it.", t.ID, t.ID)
}

// fromList takes the list that the tape has of itself, if it is good.
func (l *learning) fromList(ctx context.Context) (good bool, err error) {
	f, err := ontape.Open(ctx, l.v)
	if err == nil && f.VolumeUUID != l.t.UUID {
		return false, nil
	}
	if err == nil { // only the end says whether the list is right, so nothing is stored before
		err = f.Manifest(ctx, func(ontape.Line) error { return nil })
	}
	if err != nil {
		if tape.IsFinal(err) || ctx.Err() != nil {
			return false, err
		}
		return false, nil
	}
	return true, f.Described(ctx, atOnce, func(lines []catalog.Described, _ []int) error {
		l.lines = lines
		for i := range lines {
			lines[i].Unseen = true
		}
		return l.store()
	})
}

// store adds what was learned since the last time to the catalog.
func (l *learning) store() error {
	if len(l.lines) == 0 {
		return nil
	}
	var tx *library.Tx
	err := l.work.store(func(ctx context.Context, q *gen.Queries) (err error) {
		if tx, err = l.Library.In(ctx, q); err != nil {
			return err
		}
		return tx.Learned(l.t.ID, func() error { return catalog.In(ctx, q).RecordDescribed(l.t.Row, l.collection, l.lines) })
	})
	if err != nil {
		return storeError{err}
	}
	l.lines, l.stored = nil, time.Now()
	l.Library.Publish(tx)
	l.changed()
	return nil
}

// findVersions prepares versions: which paths have several files on the tape, and what the catalog has of them.
func (l *learning) findVersions(ctx context.Context, all []tape.File) error {
	l.versions = map[string]map[int]catalog.SHA256{}
	for _, f := range all {
		if name, number := ontape.Version(f.Path); number > 1 && !pack.IsName(path.Base(name)) {
			l.versions[name] = map[int]catalog.SHA256{}
		}
	}
	if len(l.versions) == 0 {
		return nil
	}
	at := map[tape.Position]string{} // the names on the tape
	for _, f := range all {
		if l.versions[ontape.Original(f.Path)] != nil && f.Size > 0 {
			at[f.Position] = f.Path
		}
	}
	for after := (catalog.Recorded{}); ; {
		page, err := l.Catalog.ToCheck(ctx, l.t.Row, after, atOnce)
		if err != nil {
			return storeError{err}
		}
		if len(page) == 0 {
			return nil
		}
		for _, f := range page {
			after = f.Recorded
			if name, ok := at[placeOf(f.Recorded)]; ok && f.Pack == 0 && !f.Part() {
				file, number := ontape.Version(name)
				l.versions[file][number] = f.SHA256
			}
		}
	}
}

// fromFiles reads files on the tape, and returns how many of them it could not.
func (l *learning) fromFiles(ctx context.Context, files []tape.File) (failed int64, err error) {
	newest := map[string]int{}
	var paths []string
	for _, f := range files {
		name, version := ontape.Version(f.Path)
		newest[name] = max(newest[name], version)
		paths = append(paths, name)
	}
	has := map[string]bool{}
	for some := range slices.Chunk(paths, atOnce) {
		at, err := l.Catalog.FilesAt(ctx, l.t.Collection, some)
		if err != nil {
			return 0, storeError{err}
		}
		for name := range at {
			has[name] = true
		}
	}
	outdated := func(f tape.File) bool {
		name, version := ontape.Version(f.Path)
		return has[name] || version < newest[name]
	}
	// The newest ones come first, because the first one with a path is the one that the catalog takes as
	// that. There are few others, and the tape is read from its beginning to its end for each group.
	slices.SortStableFunc(files, func(a, b tape.File) int {
		group := func(f tape.File) int {
			if outdated(f) {
				return 1
			}
			return 0
		}
		return cmp.Or(cmp.Compare(group(a), group(b)), comparePlaces(a.Position, b.Position))
	})

	items := map[string]bool{} // the folders with packs
	for _, f := range files {
		if folder := path.Dir(ontape.Original(f.Path)); pack.IsName(path.Base(f.Path)) && folder != "." {
			items[folder] = true
		}
	}
	tries := 0 // that have failed one after the other
	for _, f := range files {
		var lines []catalog.Described
		err := error(tape.ErrMedia)
		if tries < maxTries {
			if pack.IsName(path.Base(f.Path)) {
				lines, err = l.pack(ctx, f)
			} else {
				if lines, err = l.file(ctx, f, outdated(f)); err == nil {
					for folder := path.Dir(lines[0].Path); folder != "." && lines[0].Item == ""; folder = path.Dir(folder) {
						if items[folder] {
							lines[0].Item = folder
						}
					}
				}
			}
		}
		if err != nil {
			if tape.IsFinal(err) || ctx.Err() != nil || errors.Is(err, pipeline.ErrStopped) {
				return failed, cmp.Or(ctx.Err(), err)
			}
			if _, storing := errors.AsType[storeError](err); storing {
				return failed, err
			}
			tries++
			l.Log.WarnContext(ctx, "cannot find out what a file on a tape is", "job", l.run.ID, "tape", l.t.ID, "block", f.Position.Block, "err", err)
			if failed++; failed <= maxTold {
				if err := l.log("“%s” on %s cannot be read, and the catalog knows nothing about it.", shown(f.Path), l.t.ID); err != nil {
					return failed, err
				}
			}
		} else {
			tries = 0
		}
		l.done += f.Size
		l.lines = append(l.lines, lines...)
		if len(l.lines) >= atOnce || time.Since(l.stored) >= storeEvery {
			if err := l.store(); err != nil {
				return failed, err
			}
		}
	}
	return failed, nil
}

// progress says how far the reading of a file is, and ends it if the job has to pause.
func (l *learning) progress(ctx context.Context, read int64) error {
	if l.run.PauseRequested() {
		return pipeline.ErrStopped
	}
	if time.Since(l.shown) >= time.Second {
		l.shown = time.Now()
		l.run.Detail("Files that the catalog does not know are read")
		l.run.Progress(job.Amount{Bytes: min(l.done+read, l.total.Bytes)}, l.total)
	}
	return ctx.Err()
}

// described is what a file and a file in a pack have in common.
func (l *learning) described(f tape.File, name string, size int64, at time.Time, hash catalog.SHA256) catalog.Described {
	return catalog.Described{
		WrittenContent: catalog.WrittenContent{Size: size, ModTime: at, SHA256: hash}, Path: name, Unseen: true,
		Partition: f.Position.Partition, Block: f.Position.Block, Name: f.Path, WrittenAt: *l.t.WrittenAt, VerifiedAt: time.Now(),
	}
}

func (l *learning) file(ctx context.Context, f tape.File, outdated bool) ([]catalog.Described, error) {
	name := ontape.Original(f.Path)
	if !catalog.ValidPath(name) {
		return nil, fmt.Errorf("%q is no path", name)
	}
	hash, err := l.hash(ctx, f)
	if err != nil {
		return nil, err
	}
	d := l.described(f, name, f.Size, f.ModTime, hash)
	if f.Size == 0 {
		d.Partition, d.Block = "", 0
	}
	d.Length, d.Outdated = f.Size, outdated
	_, number := ontape.Version(f.Path)
	for n, other := range l.versions[name] {
		d.Others = append(d.Others, catalog.OtherVersion{SHA256: other, Newer: n > number})
	}
	if l.versions[name] != nil {
		l.versions[name][number] = hash
	}
	return []catalog.Described{d}, nil
}

func (l *learning) hash(ctx context.Context, f tape.File) (hash catalog.SHA256, err error) {
	if f.Size == 0 {
		return sha256.Sum256(nil), nil
	}
	if d, ok := tape.As[tape.Digester](l.v); ok {
		ctx, stop := context.WithCancelCause(ctx)
		defer stop(nil)
		var one tape.Digest
		err := d.Digest(ctx, []tape.Range{{Path: f.Path, Length: f.Size}}, func(n int64) {
			if err := l.progress(ctx, n); err != nil {
				stop(err)
			}
		}, func(_ tape.Range, got tape.Digest) error { one = got; return nil })
		if stopped := context.Cause(ctx); stopped != nil {
			return hash, stopped
		}
		if err = cmp.Or(err, one.Err); err == nil && one.Size != f.Size {
			err = tape.ErrMedia
		}
		return one.SHA256, err
	}
	in, err := l.v.Open(ctx, f.Path, 0, f.Size)
	if err != nil {
		return hash, err
	}
	defer in.Close()
	sum, read := sha256.New(), int64(0)
	for buffer := make([]byte, 1<<20); ; {
		n, err := io.ReadFull(in, buffer)
		sum.Write(buffer[:n])
		read += int64(n)
		if stop := l.progress(ctx, read); stop != nil {
			return hash, stop
		}
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			if read != f.Size {
				return hash, fmt.Errorf("%w: only %d of %d bytes come", tape.ErrMedia, read, f.Size)
			}
			return catalog.SHA256(sum.Sum(nil)), nil
		}
		if err != nil {
			return hash, err
		}
	}
}

func (l *learning) pack(ctx context.Context, f tape.File) (lines []catalog.Described, err error) {
	files, whole, err := pack.Contents(ctx, l.v, f.Path, func(read int64) error { return l.progress(ctx, read) })
	if err != nil {
		return nil, err
	}
	if !whole {
		if err := l.log("The pack “%s” on %s ends too early, because its writing was interrupted. The catalog gets %s before that.", shown(f.Path), l.t.ID, count(int64(len(files)), "file", "files")); err != nil {
			return nil, err
		}
	}
	names := make([]string, len(files))
	for i, one := range files {
		if names[i] = one.Name; !catalog.ValidPath(one.Name) {
			return nil, fmt.Errorf("%q is no path", one.Name)
		}
	}
	item := itemOf(f.Path, names)
	for _, one := range files {
		d := l.described(f, one.Name, one.Size, one.ModTime, catalog.SHA256(one.SHA256))
		d.Pack, d.Offset, d.PackSize, d.Item, d.Owner = true, one.Offset, f.Size, cmp.Or(item, one.Name), one.Owner
		if !one.Attributes.Empty() {
			d.Attributes = &one.Attributes
		}
		lines = append(lines, d)
	}
	return lines, nil
}

// itemOf returns the item of a pack with these files, or "" if each of them is an item by itself. A pack is in
// the folder of its item, or in the nearest one above that can be on a tape; see pack.Names.
func itemOf(name string, files []string) string {
	if len(files) == 0 {
		return ""
	}
	inside := func(folder string) bool {
		return folder == "." || !slices.ContainsFunc(files, func(file string) bool { return !strings.HasPrefix(file, folder+"/") })
	}
	folder := path.Dir(ontape.Original(name))
	if !inside(folder) {
		folder = "." // nobody has written such a pack
	}
	next, _, below := strings.Cut(strings.TrimPrefix(files[0], folder+"/"), "/")
	if next = path.Join(folder, next); below && inside(next) && (folder == "." || !pack.Storable(next)) {
		folder = next
	}
	return strings.TrimPrefix(folder, ".")
}
