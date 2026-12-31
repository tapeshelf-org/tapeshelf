package scan

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
)

// This file decides about a folder of a collection of which no file is left. See "When
// a file counts as gone" in the package comment.

// Emptied is a folder whose last files count as deleted since a scan.
type Emptied struct {
	Path string `json:"path"` // absolute
	catalog.Amount
}

// Deletion is what the user can confirm about a Problem: that the files were deleted on
// purpose, although not all of them are on tape.
type Deletion struct {
	catalog.Amount // of all files that would count as deleted
	// NotOnTape are those of them that no tape has, as they were at last.
	NotOnTape catalog.Amount `json:"not_on_tape"`
	// Version stands for exactly these files and what the tapes have of them.
	Version string `json:"version"`
}

// heldBy returns the emptied region to which a missing file belongs, or nil. Files of
// other regions count as deleted without a question.
func heldBy(emptied []*region, id int64) *region {
	for _, region := range emptied {
		if _, ok := slices.BinarySearch(region.missing, id); ok {
			return region
		}
	}
	return nil
}

// decide records the files of an emptied region as deleted if a tape has each of them,
// or if the user has confirmed exactly this. Otherwise nothing changes, and there is a
// problem. The same goes for every missing file on a place that answers only since the second
// try, because a server that has just started may not have all of its disks yet.
func (r *run) decide(ctx context.Context, region *region, w *writer) error {
	if len(region.held) == 0 {
		return nil // all of them were moved
	}
	if region.place.again {
		region.broken = true
		shown := r.absolute(region.at())
		region.place.problems.add(shown, Changed, shown+" did not answer earlier in this scan, and now some of its files are not there. Nothing counts as deleted. The next scan looks again.")
		return nil
	}
	d, err := r.deletion(ctx, region, region.held)
	if err != nil {
		return err
	}
	shown := r.absolute(region.at())
	if (d.NotOnTape.Files > 0 || region.source.Unseen) && !slices.Contains(r.options.confirmed, d.Version) {
		region.broken = true
		region.place.problems.addProblem(region.problem(shown, d))
		return nil
	}
	for _, id := range region.held {
		if err := w.gone(ctx, region.source.Collection, id); err != nil {
			return err
		}
	}
	if err := w.flush(ctx); err != nil {
		return err
	}
	r.emptied = append(r.emptied, Emptied{shown, d.Amount})
	return nil
}

func (r *region) problem(shown string, d Deletion) Problem {
	if r.source.Unseen {
		return r.unseenProblem(shown, d)
	}
	are := "are"
	if d.NotOnTape.Files == 1 {
		are = "is"
	}
	reason, begin := Empty, shown+" has no files any more"
	hint := "A share that has lost its disk looks the same, so nothing counts as deleted until you say so. Scan again when the files are back, or confirm that you have deleted them."
	if r.absent {
		reason, begin = Missing, "There is no folder "+shown+" any more"
		hint = "Nothing counts as deleted until you say so. Scan again when the folder is back, or confirm that you have deleted it. If it has another name now, add that folder to the collection."
	}
	return Problem{
		Path: shown, Reason: reason, Deletion: &d,
		Message: fmt.Sprintf("%s, and %d of its %d files, with %d bytes, %s on no tape. %s", begin, d.NotOnTape.Files, d.Files, d.NotOnTape.Bytes, are, hint),
	}
}

// unseenProblem is problem after the catalog was recovered. Most likely the NAS is not complete
// yet, or it is lost too.
func (r *region) unseenProblem(shown string, d Deletion) Problem {
	p := Problem{Path: shown, Reason: MostlyGone, Deletion: &d}
	begin := shown + " has no files"
	switch {
	case r.absent:
		begin = "There is no folder " + shown
	case r.files > 0:
		begin = "Most of the files are not in " + shown
	}
	tapes := "Tapes have all of them."
	if d.NotOnTape.Files > 0 {
		tapes = fmt.Sprintf("%d of them, with %d bytes, are on no tape.", d.NotOnTape.Files, d.NotOnTape.Bytes)
	}
	p.Message = fmt.Sprintf("%s, and the catalog that came back from the tapes has %d more there. %s Nothing counts as deleted until you say so. "+
		"If the NAS is not complete yet, or the folder is at another place, correct that and scan again. If the files are lost, you can restore them. If you have deleted them, say so.",
		begin, d.Files, tapes)
	return p
}

// deletion sums up files of a region, in the order of their ids. Files that are kept for
// later are on no tape like the others, and they would be lost as well.
func (r *run) deletion(ctx context.Context, region *region, ids []int64) (d Deletion, err error) {
	hash := sha256.New()
	fmt.Fprintf(hash, "%q %q\n", region.at(), region.place.Identity)
	for part := range slices.Chunk(ids, pageSize) {
		files, err := r.Catalog.Unsaved(ctx, part)
		if err != nil {
			return d, err
		}
		for _, f := range files {
			one := catalog.Amount{Files: 1, Bytes: f.Size}
			d.Add(one)
			if f.Unsaved {
				d.NotOnTape.Add(one)
			}
			fmt.Fprintln(hash, f.ID, f.Size, f.ModTime().UnixNano(), f.Content, f.Unsaved)
		}
	}
	d.Version = hex.EncodeToString(hash.Sum(nil)[:16])
	return d, nil
}

// confirmLimit is how long a share may take to show that it is still empty.
const confirmLimit = 15 * time.Second

var errNotTheSame = fault.New(fault.Conflict, "This was changed in the meantime, so nothing counts as deleted. Scan again and look at what it says now.")

// ConfirmDeleted takes the word of the user that the files behind a Problem of the last
// scan were deleted. path and version are those of the Problem. It looks whether all is
// still as that scan saw it, and begins a scan that marks the files. That scan looks at
// everything itself, as every scan does. If it finds something else, it marks nothing,
// and the problem stays.
func (s *Scanner) ConfirmDeleted(ctx context.Context, path, version string) (Status, error) {
	if version == "" {
		return Status{}, fault.Invalid("version", "is required. Send the version that you read.")
	}
	s.mu.Lock()
	state, last, problems := s.status.State, s.lastID, s.status.Problems
	s.mu.Unlock()
	if state != Idle {
		return Status{}, errScanRuns()
	}
	at := slices.IndexFunc(problems, func(p Problem) bool { return p.Path == path && p.Deletion != nil && p.Deletion.Version == version })
	if at < 0 {
		return Status{}, errNotTheSame
	}
	// If some files are left, only the scan itself can say which ones are not.
	if problems[at].Reason != MostlyGone {
		if err := s.stillEmptied(ctx, path, version); err != nil {
			return Status{}, err
		}
	}
	s.mu.Lock()
	if s.status.State != Idle || s.lastID != last {
		s.mu.Unlock()
		return Status{}, errScanRuns()
	}
	s.begin(Options{confirmed: []string{version}})
	s.notify()
	s.mu.Unlock()
	return s.Status(ctx)
}

func errScanRuns() error {
	return fault.New(fault.Conflict, "A scan is running. Wait until it has ended, and look at what it says then.")
}

// stillEmptied returns an error unless a folder has no files, as at the last scan, and
// the version still stands for what the catalog has there.
func (s *Scanner) stillEmptied(ctx context.Context, path, version string) error {
	limited, cancel := context.WithTimeout(ctx, confirmLimit)
	defer cancel()
	r := newRun(s, 0, time.Now(), Options{})
	slow := func(err error) error {
		if err != nil && ctx.Err() == nil && limited.Err() != nil {
			return &fault.Error{Code: fault.SourceUnreachable, Message: path + " does not answer. Nothing counts as deleted.", Cause: err}
		}
		return err
	}
	if err := r.prepare(limited); err != nil {
		return slow(err)
	}
	for _, source := range r.layout.Sources() {
		for _, p := range r.places {
			region := &region{source: source, place: p}
			if here := within(source.Path, p.Path) || r.placeOf(source.Path) == p; !here || p.skip || r.absolute(region.at()) != path {
				continue
			}
			files, err := r.hasFiles(limited, region, region.at())
			if err != nil {
				return slow(err)
			}
			if files {
				return errNotTheSame
			}
			folder, err := r.Catalog.FindFolder(ctx, source.Collection, region.at())
			if err != nil {
				return err
			}
			if err := r.missingIn(ctx, p, region.at(), folder.ID, source.Collection); err != nil {
				return err
			}
			ids := r.regionOf(source, p).missing
			slices.Sort(ids)
			d, err := r.deletion(ctx, region, ids)
			if err != nil {
				return err
			}
			if d.Version == version {
				return nil
			}
		}
	}
	return errNotTheSame
}

// hasFiles says whether a region has a file in a folder or below it. What the patterns leave out
// does not count, as in a scan: a Mac leaves its .DS_Store where the files were.
func (r *run) hasFiles(ctx context.Context, region *region, folder string) (bool, error) {
	if source, ok := r.layout.Owner(folder); !ok || source.ID != region.source.ID {
		return false, nil
	}
	entries, err := r.Files.ReadFolder(ctx, region.place.Place, folder)
	if ctx.Err() != nil {
		return false, context.Cause(ctx)
	}
	switch why := storage.Why(err); why {
	case storage.NoTrouble:
	case storage.NotThere:
		return false, nil
	default:
		_, message := explain(r.absolute(folder), why)
		return false, &fault.Error{Code: fault.SourceUnreachable, Message: message + " Nothing counts as deleted.", Cause: err}
	}
	for _, e := range entries {
		if e.Type == storage.File && r.layout.FileLeftOut(e.Name) == "" || e.Type == storage.Unreadable {
			return true, nil
		}
	}
	for _, e := range entries {
		if below := join(folder, e.Name); e.Type == storage.Folder && !r.isPlace(below) {
			if found, err := r.hasFiles(ctx, region, below); found || err != nil {
				return found, err
			}
		}
	}
	return false, nil
}
