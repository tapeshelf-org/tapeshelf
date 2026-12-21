package app

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library/checking"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// CheckTape adds a job that reads a whole tape and compares it with the catalog.
func (a *App) CheckTape(ctx context.Context, id string) (*job.Job, error) {
	params, err := json.Marshal(checking.Request{Tape: id})
	if err != nil {
		return nil, err
	}
	return a.QueueJob(ctx, job.Spec{Kind: checking.Name, Params: params})
}

// CheckDue is a tape that has to be read back, because the last check is too long ago or
// because the tape is suspect, and for which there is no job yet. tapeshelf only offers the
// check: somebody has to insert the tape.
type CheckDue struct {
	library.Tape
	// At is the name of the place where the tape is, or "" if it is at home. The drive cannot
	// read it there.
	At    string
	Takes time.Duration // about
	// CannotRead means that no drive here can read the tape, so a check would be refused.
	CannotRead bool
	// Every is after how many months a tape is read back, from the settings. It is 0 without
	// the settings.
	Every int
}

// ChecksDue returns the tapes to check: first the suspect ones, then those that have waited the
// longest.
func (a *App) ChecksDue(ctx context.Context) ([]CheckDue, error) {
	all, err := a.library.Tapes(ctx)
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(all, func(t library.Tape) bool { return t.State == library.StateCheckDue }) {
		return nil, nil // most of the time
	}
	// The jobs that have not ended are few, so one page has them all.
	page, err := a.jobs.List(ctx, unfinished, paging.Request{Limit: paging.MaxLimit})
	if err != nil {
		return nil, err
	}
	places, err := a.library.Places(ctx)
	if err != nil {
		return nil, err
	}
	due := DueChecks(all, page.Items, places)
	var list []drives.Drive
	if a.drives != nil { // it is nil in tests without a drive
		list = a.drives.List()
	}
	s, err := a.speeds(ctx, list)
	if err != nil {
		return nil, err
	}
	every := 0
	if a.settings != nil {
		current, err := a.settings.Get(ctx)
		if err != nil {
			return nil, err
		}
		every = current.Checks.EveryMonths.Value
	}
	for i, t := range due {
		due[i].Every = every
		_, s.best = t.Generation.Native()
		due[i].CannotRead = drives.NoneReads(list, t.Generation)
		due[i].Takes = checking.Takes(t.Tape, s.of(job.Pass{Kind: checking.Name, Step: job.StepVerify}))
	}
	return due, nil
}

// DueChecks is ChecksDue for what somebody has read already.
func DueChecks(tapes []library.Tape, unfinished []job.Job, places []library.Place) (due []CheckDue) {
	for _, t := range tapes {
		if t.State != library.StateCheckDue {
			continue
		}
		if slices.ContainsFunc(unfinished, func(j job.Job) bool { return j.Kind == checking.Name && slices.Contains(j.Tapes, t.ID) }) {
			continue
		}
		_, best := t.Generation.Native()
		one := CheckDue{Tape: t, Takes: checking.Takes(t, best)}
		for _, p := range places {
			if p.ID == t.Place && !p.HasDrive {
				one.At = p.Name
			}
		}
		due = append(due, one)
	}
	slices.SortStableFunc(due, func(a, b CheckDue) int {
		if a.Suspect != b.Suspect {
			if a.Suspect {
				return -1
			}
			return 1
		}
		return cmp.Or(a.NextCheckAt.Compare(*b.NextCheckAt), cmp.Compare(a.ID, b.ID))
	})
	return due
}

// UnreadableFile is a file that the last check of a tape could not read there.
type UnreadableFile struct {
	catalog.Unreadable // its path is absolute
	// Tapes have the same content, or the same part of it, and count.
	Tapes []OtherCopy
}

// OtherCopy is another place on a tape with a file.
type OtherCopy struct {
	Tape string // its number
	// Place is the name of the place, or "" if nobody has said where the tape is.
	Place string
	// Verified is when it was read back last.
	Verified *time.Time
	Suspect  bool // the tape has to be checked itself
}

// UnreadableFiles returns what the last check of a tape could not read, in the order in which
// it was written, with every other place where each file is now. With lost, it returns only
// the files that are nowhere else; then a page can have fewer files than its limit, although
// another one follows.
func (a *App) UnreadableFiles(ctx context.Context, id string, lost bool, page paging.Request) (paging.Page[UnreadableFile], error) {
	tape, err := a.library.Tape(ctx, id)
	if err != nil {
		return paging.Page[UnreadableFile]{}, err
	}
	files, err := a.catalog.catalog.Unreadable(ctx, tape.Row, lost, page)
	if err != nil {
		return paging.Page[UnreadableFile]{}, err
	}
	return a.elsewhere(ctx, files)
}

// elsewhere adds what the library knows of the other tapes with the files.
func (a *App) elsewhere(ctx context.Context, files paging.Page[catalog.Unreadable]) (paging.Page[UnreadableFile], error) {
	result := paging.Page[UnreadableFile]{Next: files.Next}
	all, err := a.library.Tapes(ctx)
	if err != nil {
		return result, err
	}
	places, err := a.library.Places(ctx)
	if err != nil {
		return result, err
	}
	tapes, names := map[int64]library.Tape{}, map[string]string{}
	for _, t := range all {
		tapes[t.Row] = t
	}
	for _, p := range places {
		names[p.ID] = p.Name
	}
	for _, f := range files.Items {
		f.Path = a.absolute(f.Path)
		one := UnreadableFile{Unreadable: f}
		for _, l := range f.Others {
			t := tapes[l.Tape]
			other := OtherCopy{Tape: t.ID, Place: names[t.Place], Verified: l.VerifiedAt, Suspect: t.Suspect}
			if at := t.CheckedAt; at != nil && (l.VerifiedAt == nil || at.After(*l.VerifiedAt)) {
				other.Verified = at
			}
			one.Tapes = append(one.Tapes, other)
		}
		result.Items = append(result.Items, one)
	}
	return result, nil
}
