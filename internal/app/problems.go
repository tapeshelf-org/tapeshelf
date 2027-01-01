package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/library/checking"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/blanktape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// Problems is everything that waits for the user and is more than a tape to insert.
type Problems struct {
	All []Problem
	// More are those of the last scan that it did not list, because there are too many.
	More int
	// Scanning means that a scan looks at the folders now. Those that it cannot judge are
	// in All again when it is done.
	Scanning bool
	// Examples means that nothing of this has happened. Only the sample data has it.
	Examples bool
}

// Problem is one of them. Each kind has facts of its own, so that the page and a
// notification can each say it in their own way.
type Problem struct {
	// ID is for the action resolve of the API. It is 0 for one that is not stored, because the
	// job or the scan has the actions itself.
	ID       int64
	Kind     ProblemKind
	OpenedAt time.Time
	Job      *job.Job // that has stopped or waits, or nil
	// Collection and Tape are what it is about, as far as that is known.
	Collection, CollectionName string
	Volume, Tape               string // "PS5 Vol. 1" and "T001"
	// Snapshots means that the collection takes snapshots, so nothing rebuilds the tape.
	Snapshots bool
	// Older means that the tape is an older copy, which nothing rebuilds either, and Damaged that it is marked so.
	Older, Damaged bool
	Drive          string // serial number
	// ResolvedAt is nil while it is open. Action is the answer, or "" if it went away without
	// one. The list has only open ones.
	ResolvedAt *time.Time
	Action     string

	// Message says in whole sentences what has happened. It is "" for a problem without an ID.
	Message string

	// Erase is set for ProblemErase.
	Erase *blanktape.Question
	// Dirty is set for ProblemDriveDirty, unless the drive is gone for good.
	Dirty *drives.Drive
	// Scan is set for ProblemFolder.
	Scan *scan.Problem

	// These are for ProblemPowerCut: when the job stopped, and until when everything that was
	// written is in the index of the tape.
	StoppedAt, SafeUntil time.Time
	// These are for ProblemSource. Why says what is wrong with the folder Path. Until RetryFor
	// has passed, tapeshelf tries again by itself every RetryEvery; then the job stops.
	Path, Why            string
	Items, ItemsLeft     int64
	RetryEvery, RetryFor time.Duration
	// Written is for ProblemWriteError, ProblemVerifyFailed and ProblemTapeUnreadable: the bytes that are on the tape
	// and were read back.
	Written int64
	// Check is for ProblemTapeCheck, as the check has found it. CheckNow says the same about this
	// moment: the NAS and the other tapes can have changed since. It is nil if the problem is
	// over, or if there are so many files that it would take too long for a list.
	Check    problem.CheckFacts
	CheckNow *problem.CheckFacts
	// OnlyCopy is for ProblemOnlyCopy. Its numbers are those of the moment when the job has asked.
	OnlyCopy problem.OnlyCopyFacts
	// NoEnd is for ProblemTapeNoEnd. Its numbers are those of now.
	NoEnd problem.NoEndFacts
	// Gone is for ProblemDriveGone.
	Gone problem.GoneFacts
}

// ProblemKind says what has happened.
type ProblemKind string

// The kinds. Those with a number are in the package problem, which says what they are, what
// they do to a job and which answers they take.
const (
	// ProblemJob is a job that has stopped, or waits for something other than a tape, without
	// a problem of its own. Its current step says what is wrong.
	ProblemJob ProblemKind = "job"
	// ProblemFolder is a folder that the last scan could not judge.
	ProblemFolder ProblemKind = "folder"

	ProblemErase          = ProblemKind(problem.Erase)
	ProblemPowerCut       = ProblemKind(problem.PowerCut)
	ProblemSource         = ProblemKind(problem.Source)
	ProblemWriteError     = ProblemKind(problem.WriteError)
	ProblemVerifyFailed   = ProblemKind(problem.VerifyFailed)
	ProblemTapeUnreadable = ProblemKind(problem.TapeUnreadable)
	ProblemTapeTooSmall   = ProblemKind(problem.TapeTooSmall)
	ProblemOnlyCopy       = ProblemKind(problem.OnlyCopy)
	ProblemTapeCheck      = ProblemKind(problem.TapeCheck)
	ProblemTapeNoEnd      = ProblemKind(problem.TapeNoEnd)
	ProblemDriveDirty     = ProblemKind(problem.DriveDirty)
	ProblemDriveGone      = ProblemKind(problem.DriveGone)
	ProblemCommand        = ProblemKind(problem.CommandFailed)
)

// Problems returns what waits for the user: the jobs that have stopped, wait for more than a
// tape or try again, then what is wrong with tapes and drives, and after them the folders that
// the last scan could not judge, with the questions first.
func (a *App) Problems(ctx context.Context) (Problems, error) {
	var p Problems
	page, err := a.jobs.List(ctx, []job.State{job.Running, job.Pausing, job.Waiting, job.Stopped}, paging.Request{Limit: paging.MaxLimit})
	if err != nil {
		return p, err
	}
	for _, j := range page.Items {
		one := Problem{Kind: ProblemJob, Job: &j, Collection: j.Collection, Drive: j.Drive}
		switch {
		case j.Cancelling:
			continue
		case j.Problem != nil:
			if one, err = a.Problem(ctx, *j.Problem); err != nil {
				return p, err
			}
			if one.ResolvedAt != nil {
				continue // a moment ago
			}
		case j.State == job.Running, j.State == job.Pausing, waitsForTape(j), j.Wait != nil && j.Wait.Answer != "":
			continue
		case j.Wait != nil:
			one.OpenedAt, one.Drive = j.Wait.Since, cmp.Or(j.Wait.Drive, j.Drive)
		}
		p.All = append(p.All, one)
	}
	stored, err := problem.List(ctx, a.store.Read(), true, paging.Request{Limit: paging.MaxLimit})
	if err != nil {
		return p, err
	}
	for _, one := range slices.Backward(stored.Items) { // the oldest first
		if one.Job != 0 {
			continue
		}
		shown, err := a.toProblem(ctx, one)
		if err != nil {
			return p, err
		}
		// Nobody has to look after a drive that is switched off or gets no jobs.
		if shown.Kind != ProblemDriveDirty || shown.Dirty != nil && shown.Dirty.State != drives.StateGone && shown.Dirty.Chosen() {
			p.All = append(p.All, shown)
		}
	}
	if a.scanner == nil { // as in a test without a storage folder
		return p, nil
	}
	s, err := a.scanner.Status(ctx)
	if err != nil {
		return p, err
	}
	p.Scanning, p.More = s.State != scan.Idle, s.MoreProblems
	if len(s.Problems) == 0 {
		return p, nil
	}
	collections, err := a.collections.List(ctx)
	if err != nil {
		return p, err
	}
	questions, others := []Problem{}, []Problem{}
	for _, found := range s.Problems {
		one := Problem{Kind: ProblemFolder, Scan: &found, Path: found.Path}
		if s.FinishedAt != nil {
			one.OpenedAt = *s.FinishedAt
		}
		if c := collectionAt(collections, found.Path); c != nil {
			one.Collection, one.CollectionName = c.ID, c.Name
		}
		if found.Deletion != nil {
			questions = append(questions, one)
		} else {
			others = append(others, one)
		}
	}
	p.All = slices.Concat(p.All, questions, others)
	return p, nil
}

// TapesWithoutEnd returns the open problems of the kind ProblemTapeNoEnd, the oldest first. Problems has them too,
// but takes longer.
func (a *App) TapesWithoutEnd(ctx context.Context) (all []Problem, err error) {
	stored, err := problem.List(ctx, a.store.Read(), true, paging.Request{Limit: paging.MaxLimit})
	if err != nil {
		return nil, err
	}
	for _, one := range slices.Backward(stored.Items) {
		if one.Kind != problem.TapeNoEnd {
			continue
		}
		shown, err := a.toProblem(ctx, one)
		if err != nil {
			return nil, err
		}
		all = append(all, shown)
	}
	return all, nil
}

// ListProblems returns the problems that have a number, the newest first, or only those that
// are open. The others are in Jobs and in ScanStatus.
func (a *App) ListProblems(ctx context.Context, open bool, page paging.Request) (paging.Page[Problem], error) {
	stored, err := problem.List(ctx, a.store.Read(), open, page)
	if err != nil {
		return paging.Page[Problem]{}, err
	}
	result := paging.Page[Problem]{Next: stored.Next}
	for _, one := range stored.Items {
		p, err := a.toProblem(ctx, one)
		if err != nil {
			return paging.Page[Problem]{}, err
		}
		result.Items = append(result.Items, p)
	}
	return result, nil
}

// Problem returns a problem that has a number, also one that is over.
func (a *App) Problem(ctx context.Context, id int64) (Problem, error) {
	stored, err := problem.Get(ctx, a.store.Read(), id)
	if err != nil {
		return Problem{}, err
	}
	return a.toProblem(ctx, *stored)
}

func (a *App) toProblem(ctx context.Context, stored problem.Problem) (Problem, error) {
	p := Problem{
		ID: stored.ID, Kind: ProblemKind(stored.Kind), OpenedAt: stored.OpenedAt, ResolvedAt: stored.ResolvedAt, Action: stored.Action,
		Tape: stored.Tape, Drive: stored.Drive, Message: stored.Message,
	}
	var err error
	if stored.Job != 0 {
		if p.Job, err = a.jobs.Get(ctx, stored.Job); err != nil {
			return p, err
		}
		p.Collection = p.Job.Collection
	}
	if p.Tape != "" && stored.Kind != problem.Erase { // that one asks about an old tape
		t, err := a.library.Tape(ctx, p.Tape)
		if f, ok := errors.AsType[*fault.Error](err); err != nil && (!ok || f.Code != fault.NotFound) {
			return p, err
		}
		p.Volume, p.Collection = t.Name, cmp.Or(p.Collection, t.Collection)
		p.Older, p.Damaged = t.PartOf != "", t.Condition == library.Damaged
	}
	if p.Collection != "" && a.collections != nil {
		c, err := a.collections.Get(ctx, p.Collection)
		if f, ok := errors.AsType[*fault.Error](err); err != nil && (!ok || f.Code != fault.NotFound) {
			return p, err
		}
		if err == nil {
			p.CollectionName, p.Snapshots = c.Name, c.Kind == collection.Snapshot
		}
	}
	if err := p.setFacts(&stored, a.drives); err != nil {
		return p, err
	}
	if p.Kind == ProblemTapeCheck && p.ResolvedAt == nil && p.Check.Unreadable <= checkNowUpTo {
		p.CheckNow, err = a.checkNow(ctx, p)
	}
	return p, err
}

// checkNowUpTo is how many unreadable files CheckNow looks for, which takes about 100 ms.
const checkNowUpTo = 20_000

// checkNow looks where the files are now that a check could not read. It is nil for a tape that
// the library does not know.
func (a *App) checkNow(ctx context.Context, p Problem) (*problem.CheckFacts, error) {
	tapes, err := a.library.Tapes(ctx)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(tapes, func(t library.Tape) bool { return t.ID == p.Tape })
	if i < 0 {
		return nil, nil
	}
	places, err := a.library.Places(ctx)
	if err != nil {
		return nil, err
	}
	unreadable, err := catalog.In(ctx, a.store.Read()).UnreadableNow(tapes[i].Row)
	if err != nil {
		return nil, err
	}
	now := checking.FactsOf(unreadable, tapes, places)
	now.Files, now.Description, now.Unlisted = p.Check.Files, p.Check.Description, tapes[i].Unlisted
	return &now, nil
}

// setFacts takes over what the kind has stored.
func (p *Problem) setFacts(stored *problem.Problem, all *drives.Registry) error {
	switch stored.Kind {
	case problem.Erase:
		p.Erase = &blanktape.Question{}
		err := stored.Facts(p.Erase)
		p.Message = cmp.Or(p.Message, p.Erase.Text())
		return err
	case problem.PowerCut:
		var f problem.PowerCutFacts
		err := stored.Facts(&f)
		p.StoppedAt, p.SafeUntil = f.StoppedAt, f.SafeUntil
		return err
	case problem.Source:
		var f problem.SourceFacts
		err := stored.Facts(&f)
		p.Path, p.Why, p.Items, p.ItemsLeft, p.RetryEvery, p.RetryFor = f.Path, f.Why, f.Items, f.ItemsLeft, f.RetryEvery, f.RetryFor
		return err
	case problem.WriteError, problem.VerifyFailed, problem.TapeUnreadable:
		var f problem.WrittenFacts
		err := stored.Facts(&f)
		p.Written = f.Bytes
		return err
	case problem.TapeCheck:
		return stored.Facts(&p.Check)
	case problem.OnlyCopy:
		return stored.Facts(&p.OnlyCopy)
	case problem.TapeNoEnd:
		return stored.Facts(&p.NoEnd)
	case problem.DriveGone:
		return stored.Facts(&p.Gone)
	case problem.DriveDirty:
		if all == nil { // as in a test without drives
			return nil
		}
		for _, d := range all.List() {
			if d.Serial == stored.Drive {
				p.Dirty = &d
			}
		}
	}
	return nil
}

// Actions are the answers that ResolveProblem takes now. A job that tries again at this
// moment takes none, because it finds out by itself whether there still is a problem.
func (p Problem) Actions() []string {
	if p.ResolvedAt != nil || p.ID == 0 || p.Trying() {
		return nil
	}
	if p.Kind == ProblemOnlyCopy {
		return p.OnlyCopy.Actions()
	}
	return problem.Kind(p.Kind).Actions()
}

// Trying says whether the job tries again at this moment, or will as soon as its drive is back.
func (p Problem) Trying() bool {
	if p.Job == nil {
		return false
	}
	return p.Job.State == job.Running || p.Job.State == job.Pausing || p.Job.Wait != nil && p.Job.Wait.Reason == job.ReasonDrive
}

// GaveUp says whether tapeshelf does not try again by itself any more.
func (p Problem) GaveUp() bool { return p.Job != nil && p.Job.State == job.Stopped }

// ResolveProblem answers a problem with one of its actions. confirm is the word that the user
// has typed, for an action that destroys something. An answer counts only as long as the
// problem is open; afterwards it is a fault.Conflict, also if it is the same one again.
func (a *App) ResolveProblem(ctx context.Context, id int64, action, confirm string) (Problem, error) {
	stored, err := problem.Get(ctx, a.store.Read(), id)
	if err != nil {
		return Problem{}, err
	}
	if err := stored.Check(action); err != nil {
		return Problem{}, err
	}
	switch action {
	case problem.ActionErase:
		_, err = a.blank.Answer(ctx, a.jobs, id, confirm)
	case problem.CheckAgain:
		var params []byte
		if params, err = json.Marshal(checking.Request{Tape: stored.Tape}); err == nil {
			_, err = a.QueueJob(ctx, job.Spec{Kind: checking.Name, Params: params, Answers: &job.Answered{Problem: id, Action: action}})
		}
	default:
		_, err = a.jobs.Answer(ctx, id, action, nil)
	}
	if err != nil {
		return Problem{}, err
	}
	return a.Problem(ctx, id)
}

// collectionAt returns the collection to which a folder belongs, or nil.
func collectionAt(all []collection.Collection, path string) *collection.Collection {
	var best *collection.Collection
	length := 0
	for i, c := range all {
		for _, f := range c.Folders {
			if strings.HasPrefix(path+"/", strings.TrimSuffix(f.Path, "/")+"/") && len(f.Path) > length {
				best, length = &all[i], len(f.Path)
			}
		}
	}
	return best
}
