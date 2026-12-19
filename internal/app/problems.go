package app

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/problem"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/scan"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/blanktape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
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
	// ID is for the action resolve of the API. It is 0 if the job or the scan has the
	// actions itself.
	ID       int64
	Kind     ProblemKind
	OpenedAt time.Time
	Job      *job.Job // that has stopped or waits, or nil
	// Collection and Tape are what it is about, as far as that is known.
	Collection, CollectionName string
	Volume, Tape               string // "PS5 Vol. 1" and "T001"
	Drive                      string // serial number
	// ResolvedAt is nil while it is open. Action is the answer, or "" if it went away without
	// one. The list has only open ones.
	ResolvedAt *time.Time
	Action     string

	// Erase is set for ProblemErase.
	Erase *blanktape.Question
	// Dirty is set for ProblemDriveDirty.
	Dirty *drives.Drive
	// Scan is set for ProblemFolder.
	Scan *scan.Problem

	// SafeUntil is for ProblemPowerCut: everything that was written before is in the index
	// of the tape.
	SafeUntil time.Time
	// These are for ProblemSource. tapeshelf tries again by itself every RetryEvery, until
	// RetryFor has passed.
	Path                 string
	Items, ItemsLeft     int64
	RetryEvery, RetryFor time.Duration
	// Written is for ProblemWriteError: the bytes that are on the tape and were read back.
	Written int64
	// These are for ProblemTapeCheck. Lost are the files that cannot be read and exist
	// nowhere else. CopyPlace is the place with another copy of the tape, or "".
	Files, Unreadable, Lost int64
	CopyPlace               string
}

// ProblemKind says what has happened.
type ProblemKind string

// The kinds that exist.
const (
	// ProblemJob is a job that has stopped, or waits for something other than a tape. Its
	// current step says what is wrong.
	ProblemJob ProblemKind = "job"
	// ProblemErase is the question of a job whether it may erase the tape in the drive.
	ProblemErase = ProblemKind(blanktape.Erase)
	// ProblemFolder is a folder that the last scan could not judge.
	ProblemFolder ProblemKind = "folder"
	// ProblemDriveDirty is a drive that asks for a cleaning cartridge. It is over when the
	// drive does not ask any more. It has no ID and no date, until tapeshelf-89u.9 stores
	// the problems.
	ProblemDriveDirty ProblemKind = "drive_dirty"
)

// Kinds of docs/api.md that nothing reports yet: only the sample data has them, until
// tapeshelf-89u.9 stores them.
const (
	ProblemPowerCut   ProblemKind = "power_cut"
	ProblemSource     ProblemKind = "source_unreachable"
	ProblemWriteError ProblemKind = "write_error"
	ProblemTapeCheck  ProblemKind = "tape_failed_check"
)

// Problems returns the jobs that have stopped or wait for more than a tape, then the
// drives that ask for cleaning, and after them the folders that the last scan could not
// judge, with the questions first.
func (a *App) Problems(ctx context.Context) (Problems, error) {
	var p Problems
	page, err := a.jobs.List(ctx, []job.State{job.Waiting, job.Stopped}, paging.Request{Limit: paging.MaxLimit})
	if err != nil {
		return p, err
	}
	for _, j := range page.Items {
		if j.Cancelling || waitsForTape(j) || j.Wait != nil && j.Wait.Answer != "" {
			continue
		}
		one := Problem{Kind: ProblemJob, Job: &j, Collection: j.Collection, Drive: j.Drive}
		if j.Wait != nil {
			one.OpenedAt = j.Wait.Since
		}
		if asksToErase(j) {
			if one, err = a.Problem(ctx, *j.Problem); err != nil {
				return p, err
			}
		}
		p.All = append(p.All, one)
	}
	p.All = append(p.All, a.dirtyDrives()...)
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

// Problem returns a problem that has a number, also one that is over.
func (a *App) Problem(ctx context.Context, id int64) (Problem, error) {
	stored, err := problem.Get(ctx, a.store.Read(), id)
	if err != nil {
		return Problem{}, err
	}
	p := Problem{
		ID: stored.ID, Kind: ProblemKind(stored.Kind), OpenedAt: stored.OpenedAt, ResolvedAt: stored.ResolvedAt, Action: stored.Action,
		Tape: stored.Tape, Drive: stored.Drive,
	}
	if stored.Job != 0 {
		if p.Job, err = a.jobs.Get(ctx, stored.Job); err != nil {
			return p, err
		}
		p.Collection = p.Job.Collection
	}
	if stored.Kind == blanktape.Erase {
		p.Erase = &blanktape.Question{}
		err = stored.Facts(p.Erase)
	}
	return p, err
}

// Actions are the answers that ResolveProblem takes now.
func (p Problem) Actions() []string {
	if p.Kind == ProblemErase && p.ResolvedAt == nil {
		return []string{blanktape.ActionErase}
	}
	return nil
}

// ResolveProblem answers a problem with one of its actions. confirm is the word that the user
// has typed, for an action that destroys something. An answer counts only as long as the
// problem is open; afterwards it is a fault.Conflict, also if it is the same one again.
func (a *App) ResolveProblem(ctx context.Context, id int64, action, confirm string) (Problem, error) {
	p, err := a.Problem(ctx, id)
	if err != nil {
		return p, err
	}
	if p.ResolvedAt != nil {
		return p, problem.Over(id)
	}
	if !slices.Contains(p.Actions(), action) {
		return p, fault.Invalid("action", "must be one of "+strings.Join(p.Actions(), ", ")+".")
	}
	if _, err := a.blank.Answer(ctx, a.jobs, id, confirm); err != nil { // the only kind so far
		return p, err
	}
	return a.Problem(ctx, id)
}

// dirtyDrives returns a problem for each drive that asks for cleaning, also while a job
// uses it. Nobody has to look after one that is switched off or not accepted yet.
func (a *App) dirtyDrives() []Problem {
	if a.drives == nil { // as in a test without drives
		return nil
	}
	var all []Problem
	for _, d := range a.drives.List() {
		if d.WantsCleaning() && d.State != drives.StateGone && d.State != drives.StateNew {
			all = append(all, Problem{Kind: ProblemDriveDirty, Drive: d.Serial, Dirty: &d})
		}
	}
	return all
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
