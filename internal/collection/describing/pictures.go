package describing

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/preview"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/summary"
)

// This file makes the small pictures of the entries after a run, in the background. Nothing
// about it is remembered for a restart: a picture that an exporter has sent lies in the
// folder of the run until there is an answer for it in the database with the previews, which
// is a small picture or the reason why there is none. Then the file is deleted. So what is
// left to do is what lies there.
//
// A kept entry needs no file either: its picture stays in the database as long as an entry
// names it.

// Pictures makes and keeps the small pictures.
type Pictures struct {
	Store *preview.Entries
	// Check says whether Make works at all, and Make makes one; see preview.Tools.
	Check func(context.Context) error
	Make  func(ctx context.Context, file *os.File) (jpeg []byte, failure string, err error)
	// AtOnce is how many Make may have at the same time. 0 is one. Make need not begin with all
	// of them at once; see preview.Slots.
	AtOnce int
	// Busy says whether a job uses files of the user. Meanwhile, one picture is made at a time.
	// nil means that there are no jobs.
	Busy func(context.Context) (bool, error)
}

const (
	// They are stored and shown after so many, or after this time. One more can take as long
	// as the programs may.
	picturesAtOnce = 100
	picturesFor    = 10 * time.Second
	// askEvery is how often to ask whether there is a job. The programs that run then come to
	// their end, which takes a moment and only processor time that nobody else wants.
	askEvery = 2 * time.Second
	// retryAfter is when to try again after something did not work that is not about a picture.
	retryAfter = time.Hour
	// endTime is how long it may take to store the last ones when the server stops.
	endTime = 5 * time.Second
)

// PictureState is how far the pictures of the last good summary are. It counts different
// pictures, not entries.
type PictureState struct {
	Ready   int64
	Waiting int64 // will be made soon
	LeftOut int64 // cannot be made, besides those that were no use when the answer came
	// Missing is how many are not here and come only with the next answer, for example after
	// the database with the previews was lost.
	Missing int64
	Bytes   int64             // of Ready
	Reasons []summary.Problem // for the first of LeftOut
	// Trouble is a sentence that says why nobody works on those that wait, or "".
	Trouble string
}

// PicturesLeftOut counts the pictures of the last good answer that nobody can use: those that
// were no use when it came, and those that could not be made small.
func (s *Summary) PicturesLeftOut() int64 {
	n := int64(0)
	if s.Last != nil {
		n = s.Last.PicturesLeftOut
	}
	if s.Pictures != nil {
		n += s.Pictures.LeftOut
	}
	return n
}

// Problems returns the first problems of the last good answer, also those with pictures that
// could not be made small, and how many there are besides. Last must not be nil.
func (s *Summary) Problems() (first []summary.Problem, more int64) {
	first, all := s.Last.Problems, s.Last.ProblemCount
	if p := s.Pictures; p != nil {
		first, all = append(slices.Clip(first), p.Reasons...), all+p.LeftOut
	}
	first = first[:min(len(first), maxProblems)]
	return first, all - int64(len(first))
}

// counted is what nobody can look up quickly.
type counted struct{ run, waiting, missing int64 }

// wakePictures lets somebody look at the pictures of all collections.
func (s *Service) wakePictures() {
	select {
	case s.wake <- struct{}{}:
	default: // that will happen anyway
	}
}

// pictureState returns nil if nobody has counted the pictures of the run yet.
func (s *Service) pictureState(ctx context.Context, c collection.Described, last *catalog.Summary) (*PictureState, error) {
	if s.Pictures == nil || last == nil || last.Run == 0 {
		return nil, nil
	}
	s.mu.Lock()
	n, ok := s.counted[c.ID]
	trouble := s.trouble
	s.mu.Unlock()
	if !ok || n.run != last.Run {
		return nil, nil
	}
	p := &PictureState{Waiting: n.waiting, Missing: n.missing}
	if n.waiting > 0 {
		p.Trouble = trouble
	}
	var err error
	if p.Ready, p.Bytes, err = s.Pictures.Store.Usage(ctx, c.Row); err == nil {
		p.LeftOut, p.Reasons, err = s.Pictures.Store.Failed(ctx, c.Row, maxProblems)
	}
	return p, err
}

// makePictures works until the end of ctx.
func (s *Service) makePictures(ctx context.Context) {
	for {
		var retry <-chan time.Time
		if err := s.pictures(ctx); err != nil && ctx.Err() == nil {
			s.troubled(err)
			retry = time.After(retryAfter)
		}
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-retry:
		}
	}
}

// broken means that the programs do not work.
type broken struct{ cause error }

func (b broken) Error() string { return b.cause.Error() }

// troubled notes why nothing is made, for the user and for the log.
func (s *Service) troubled(err error) {
	s.Log.Error("the pictures of summaries cannot be made", "error", err)
	text := "tapeshelf could not make or store them, and its log says why."
	if little, ok := errors.AsType[*noRoom](err); ok {
		text = sentence(little.Error())
	} else if errors.As(err, new(broken)) {
		text = "The program that makes them, " + preview.Programs[1] + ", is missing or does not work. The log of tapeshelf says more."
	}
	s.mu.Lock()
	changed := s.trouble != text
	s.trouble = text
	var waiting []string
	for id, n := range s.counted {
		if n.waiting > 0 {
			waiting = append(waiting, id)
		}
	}
	s.mu.Unlock()
	if changed {
		for _, id := range waiting {
			s.updated(id)
		}
	}
}

// sent is a picture as an exporter has sent it, of which there is no small one.
type sent struct {
	hash catalog.SHA256
	name string // in the bundle
	// fresh is false for one that has failed with another run, or was made by an older version.
	fresh bool
	// title and place are those of the first entry in the order of the view that has it: the
	// title as summary.TitleOrder has it, and the place by path, from 1 on.
	title string
	place int
}

// shownBy notes an entry that has the picture.
func (p *sent) shownBy(e catalog.SummaryPicture, place int) {
	if title := summary.TitleOrder(e.Title); p.place == 0 || title < p.title {
		p.name, p.title, p.place = e.Name, title, place
	}
}

// pictureWork is what is left to do for a collection.
type pictureWork struct {
	c    collection.Described
	run  int64
	todo []*sent // what people see first comes first, as in View.place
}

func (w *pictureWork) folder(s *Service) string {
	return s.folder(w.c.ID).run(strconv.FormatInt(w.run, 10))
}

// pictures makes everything that is missing, a hundred pictures of a collection at a time. When
// somebody wakes it, it looks at all collections again. The smallest rest comes first, so that
// thousands of pictures of one collection do not hold up the others.
func (s *Service) pictures(ctx context.Context) error {
	checked := false
	for {
		all, err := s.planPictures(ctx)
		if err != nil {
			return err
		}
		if len(all) > 0 && !checked {
			if err := s.Pictures.Check(ctx); err != nil {
				return broken{err}
			}
			checked = true
		}
		again := false
		for len(all) > 0 && !again {
			w := slices.MinFunc(all, func(a, b *pictureWork) int { return len(a.todo) - len(b.todo) })
			if err := s.makeSome(ctx, w); err != nil {
				return err
			}
			all = slices.DeleteFunc(all, func(w *pictureWork) bool { return len(w.todo) == 0 })
			select {
			case <-s.wake:
				again = true
			default:
			}
		}
		if !again {
			return nil
		}
	}
}

// planPictures finds what is missing in all collections, and deletes what nobody needs.
func (s *Service) planPictures(ctx context.Context) (all []*pictureWork, err error) {
	collections, err := s.Collections.AllDescribed(ctx)
	if err != nil {
		return nil, err
	}
	stored, err := s.Pictures.Store.Collections(ctx)
	if err != nil {
		return nil, err
	}
	for _, c := range collections {
		stored = slices.DeleteFunc(stored, func(row int64) bool { return row == c.Row })
		w, err := s.planOne(ctx, c)
		if err != nil {
			return nil, err
		}
		if w != nil && len(w.todo) > 0 {
			all = append(all, w)
		}
	}
	for _, row := range stored { // of collections that are gone
		var gone []catalog.SHA256
		err := s.Pictures.Store.Tried(ctx, row, 0, func(hash catalog.SHA256, _ bool) { gone = append(gone, hash) })
		if err == nil {
			err = s.Pictures.Store.Delete(ctx, row, gone)
		}
		if err != nil {
			return nil, err
		}
	}
	return all, nil
}

// planOne does it for a collection. While somebody asks its exporter, there is nothing to do.
func (s *Service) planOne(ctx context.Context, c collection.Described) (*pictureWork, error) {
	unlock, ok := s.tryLock(c.ID)
	if !ok {
		return nil, nil
	}
	w, found, err := s.look(ctx, c)
	unlock()
	if err != nil {
		return nil, err
	}
	// Without the lock, because a job can wait for it. A new run that names one of them has
	// brought it again.
	if err := s.Pictures.Store.Delete(ctx, c.Row, found.unnamed); err != nil {
		return nil, err
	}
	s.deleteSent(ctx, w, found.files)
	return w, nil
}

// needless is what nobody needs any more.
type needless struct {
	unnamed []catalog.SHA256 // the small pictures that no entry names
	files   []string         // in the folder of the run
}

// look finds what is missing, and what can go. The caller has the lock of the collection, so
// the entries and the folder belong together.
func (s *Service) look(ctx context.Context, c collection.Described) (w *pictureWork, old needless, err error) {
	w = &pictureWork{c: c}
	last, err := s.Catalog.Summary(ctx, c.Row)
	if err != nil {
		return w, old, err
	}
	// Only what lies there can be left to do, so nothing else needs its title.
	lying := map[catalog.SHA256]*sent{}
	if last != nil && last.Run != 0 {
		w.run = last.Run
		files, err := os.ReadDir(filepath.Join(w.folder(s), picturesFolder))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return w, old, err
		}
		for _, f := range files {
			if hash, ok := hashOf(f.Name()); ok {
				lying[hash] = &sent{hash: hash}
			} else {
				old.files = append(old.files, f.Name())
			}
		}
	}
	named := map[catalog.SHA256]struct{}{}
	if last != nil {
		place := 0
		for after, more := "", true; more; {
			some, err := s.Catalog.SummaryPictures(ctx, c.Row, after, 10*atOnce)
			if err != nil {
				return w, old, err
			}
			for _, p := range some {
				named[p.Hash], after = struct{}{}, p.Path
				place++
				if one := lying[p.Hash]; one != nil {
					one.shownBy(p, place)
				}
			}
			more = len(some) == 10*atOnce
		}
	}
	tried := map[catalog.SHA256]bool{} // and whether nothing is left to do
	if err := s.Pictures.Store.Tried(ctx, c.Row, w.run, func(hash catalog.SHA256, done bool) {
		if _, needed := named[hash]; needed {
			tried[hash] = done
		} else {
			old.unnamed = append(old.unnamed, hash)
		}
	}); err != nil {
		return w, old, err
	}
	n := counted{run: w.run}
	if w.run != 0 {
		for hash, one := range lying {
			done, again := tried[hash]
			if one.place == 0 || done {
				old.files = append(old.files, hash.String())
				continue
			}
			one.fresh = !again
			w.todo = append(w.todo, one)
			if !again {
				n.waiting++
			}
		}
		slices.SortFunc(w.todo, func(a, b *sent) int { return cmp.Or(strings.Compare(a.title, b.title), a.place-b.place) })
		n.missing = int64(len(named)-len(tried)) - n.waiting
	}
	s.count(c.ID, func(now *counted) { *now = n })
	return w, old, nil
}

// hashOf is the other way round of pictureFile.
func hashOf(name string) (hash catalog.SHA256, ok bool) {
	content, err := hex.DecodeString(name)
	if err != nil || len(content) != len(hash) {
		return hash, false
	}
	return catalog.SHA256(content), true
}

// count changes the numbers of a collection, and tells everybody if they are others now.
func (s *Service) count(id string, change func(*counted)) {
	s.mu.Lock()
	before, ok := s.counted[id]
	now := before
	change(&now)
	s.counted[id] = now
	s.mu.Unlock()
	if now != before || !ok && now.run != 0 {
		s.updated(id)
	}
}

// outcome is what came of a picture; see makeOne.
type outcome struct {
	*sent
	made    *preview.MadeEntry
	damaged bool
	err     error
}

// makeSome makes the next pictures of a collection, several at the same time, and stores them.
// An error is never about a picture.
func (s *Service) makeSome(ctx context.Context, w *pictureWork) error {
	if err := s.room(ctx); err != nil {
		return err
	}
	var (
		made   []preview.MadeEntry
		files  []string // that nobody needs after that
		failed error
		n      counted // how much less waits, and how much more is missing
	)
	some := w.todo[:min(len(w.todo), picturesAtOnce)]
	ended := make(chan outcome)
	begun, running := 0, 0
	wait := func() {
		o := <-ended
		running--
		if o.err != nil {
			failed = cmp.Or(failed, o.err)
			return
		}
		if o.fresh {
			n.waiting++
		}
		if o.made != nil {
			made = append(made, *o.made)
		} else if o.fresh {
			n.missing++
		}
		if o.made != nil || o.damaged {
			files = append(files, o.hash.String())
		}
	}
	limit, asked := 0, time.Time{}
	for began := time.Now(); begun < len(some) && time.Since(began) < picturesFor && failed == nil; {
		if limit == 0 || time.Since(asked) >= askEvery {
			asked = time.Now()
			if limit, failed = s.picturesNow(ctx); failed != nil {
				break
			}
		}
		if running >= limit {
			wait()
			continue
		}
		next := some[begun]
		begun++
		running++
		go func() {
			one, damaged, err := s.makeOne(ctx, w, next)
			ended <- outcome{next, one, damaged, err}
		}()
	}
	for running > 0 {
		wait()
	}
	// After an error, somebody looks again at what is left.
	w.todo = w.todo[begun:]
	// What is done is kept, also when the server stops.
	storing, cancel := context.WithTimeout(context.WithoutCancel(ctx), endTime)
	defer cancel()
	if err := s.Pictures.Store.Keep(storing, w.c.Row, w.run, made); err != nil {
		return cmp.Or(failed, err)
	}
	s.mu.Lock()
	if failed == nil {
		s.trouble = ""
	}
	s.mu.Unlock()
	s.count(w.c.ID, func(now *counted) {
		if now.run == w.run {
			now.waiting, now.missing = now.waiting-n.waiting, now.missing+n.missing
		}
	})
	if failed == nil {
		s.deleteSent(ctx, w, files)
	}
	return failed
}

// picturesNow says how many pictures may be made at the same time.
func (s *Service) picturesNow(ctx context.Context) (int, error) {
	if s.Pictures.Busy != nil {
		if busy, err := s.Pictures.Busy(ctx); busy || err != nil {
			return 1, err
		}
	}
	return max(s.Pictures.AtOnce, 1), nil
}

// makeOne makes one picture. It returns nil if that is not possible now: the file is gone,
// because another run has taken the place of this one, or it cannot be read, or it is damaged.
func (s *Service) makeOne(ctx context.Context, w *pictureWork, next *sent) (made *preview.MadeEntry, damaged bool, err error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	file, err := os.Open(pictureFile(w.folder(s), next.hash))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	hash := sha256.New()
	if err == nil {
		defer file.Close()
		if _, err = io.Copy(hash, file); err == nil {
			_, err = file.Seek(0, io.SeekStart)
		}
	}
	if err != nil {
		// One file must not hold up the others. It is tried again after the next answer or start.
		s.Log.Error("read a picture of a summary", "collection", w.c.ID, "picture", next.name, "error", err)
		return nil, false, nil
	}
	// The files are not synced, so after a power cut one can be a part of itself. Its small
	// picture would stay for ever.
	if catalog.SHA256(hash.Sum(nil)) != next.hash {
		s.Log.Warn("a picture of a summary is damaged, and comes with the next answer of the exporter", "collection", w.c.ID, "picture", next.name)
		return nil, true, nil
	}
	content, failure, err := s.Pictures.Make(ctx, file)
	if err != nil {
		return nil, false, err
	}
	if failure != "" {
		s.Log.Info("a picture of a summary cannot be used", "collection", w.c.ID, "picture", next.name, "reason", failure)
	}
	return &preview.MadeEntry{Hash: next.hash, JPEG: content, Failure: failure, Name: next.name}, false, nil
}

// room refuses to go on if too little stays free for the catalog.
func (s *Service) room(ctx context.Context) error {
	size, err := s.Size(ctx)
	if err != nil {
		return err
	}
	return (&disk{free: s.Free, path: s.Folder, floor: store.Spare + size}).check(0)
}

// deleteSent deletes pictures of a run as the exporter has sent them. First it makes sure that
// a power cut takes nothing that was made of them. If anything prevents it, the files wait for
// the next time.
func (s *Service) deleteSent(ctx context.Context, w *pictureWork, files []string) {
	if len(files) == 0 {
		return
	}
	done, err := s.Pictures.Store.Store.Sync(ctx)
	// In parts, because a job can wait for the lock.
	for part := range slices.Chunk(files, picturesAtOnce) {
		if err != nil || !done {
			break
		}
		var more bool
		if more, err = s.deletePart(ctx, w, part); err != nil || !more {
			break
		}
	}
	if err != nil && ctx.Err() == nil {
		s.Log.Error("delete pictures of a summary that were made small", "collection", w.c.ID, "error", err)
	}
}

// deletePart returns false if the folder is not for this work any more.
func (s *Service) deletePart(ctx context.Context, w *pictureWork, files []string) (more bool, err error) {
	unlock, ok := s.tryLock(w.c.ID)
	if !ok {
		return false, nil
	}
	defer unlock()
	last, err := s.Catalog.Summary(ctx, w.c.Row)
	if err != nil || last == nil || last.Run != w.run {
		return false, err // the whole folder goes
	}
	for _, name := range files {
		if err := os.RemoveAll(filepath.Join(w.folder(s), picturesFolder, name)); err != nil {
			return false, err
		}
	}
	return true, nil
}
