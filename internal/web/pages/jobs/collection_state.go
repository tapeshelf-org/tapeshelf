package jobs

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// This file says why a collection is where it is, and volume_state.go how its volumes and their copies
// are. Overview, Collections, What changed and the settings of a collection take their words, tones and
// buttons from here, so that nobody reads two sentences about one fact. The layout is that of each page.

// Known is what a page has loaded about its collections.
type Known struct {
	All    []collection.Collection
	Jobs   []job.Job              // those in one of job.NotEnded, in the order of the queue
	Waits  []collection.NotQueued // what waits without a job
	Copies []app.CopyDue          // the copies that no job makes; see WhyNoCopies
	Chains []app.ChainDue         // the same for the newest snapshots
	Now    time.Time
	// Scanning means that a scan runs. Then nobody can say that nothing is new.
	Scanning bool
}

// CollectionState is what happens with a collection now, or what it waits for.
type CollectionState struct {
	State string // "630 GB waiting"
	Tone  ui.Tone
	Note  string // the reason, or what comes next: "waits for 200 GB · 126 GB to go"
	// Short is Note for the middle of a line with little room, "waits for 200 GB". It is "" if a job
	// has come or gone a moment ago.
	Short  string
	Place  string    // in the queue, "Queued · next", or ""
	Link   ui.Link   // to the job that has begun; without a Label for none
	Action ui.Action // what somebody can do; without a Label for nothing
}

// State looks for the first of these: a job that has begun, the decision not to write, a job in the
// queue that writes what waits, and why there is none. A copy in the queue is not among them, because
// the volume has it. fragment is the element that a button changes.
func (k Known) State(c collection.Collection, fragment string) CollectionState {
	j := Begun(c.ID, k.Jobs)
	if j == nil {
		return k.waiting(c, fragment)
	}
	s := CollectionState{Note: join(TitleIn(j.Title, c.Name), Left(*j)), Link: LinkOf(*j)}
	s.State, s.Tone = WorkDone(*j)
	return s
}

// GoesOnTape says in a few words when what waits in a collection goes on tape. A job that only
// copies or checks a tape does nothing about that. It is "" if nobody can say.
func (k Known) GoesOnTape(c collection.Collection) string {
	if j := k.Writing(c); j != nil {
		state, _ := WorkNow(*j)
		return copy.ChangesJob(state)
	}
	return k.waiting(c, "").Short
}

// Writing returns the job that has begun to write what waits in a collection, or nil.
func (k Known) Writing(c collection.Collection) *job.Job {
	return Begun(c.ID, slices.DeleteFunc(slices.Clone(k.Jobs), func(j job.Job) bool { return !archives(j) }))
}

func archives(j job.Job) bool {
	return j.Kind == collection.WriteJob || j.Kind == collection.SnapshotJob
}

func begun(j job.Job) bool { return j.State != job.Queued && j.State != job.Scheduled }

// Begun returns the job of a collection that has begun, or nil. If there are several, it is one that
// runs.
func Begun(collection string, jobs []job.Job) *job.Job {
	var first *job.Job
	for i, j := range jobs {
		switch {
		case j.Collection != collection || !begun(j):
		case j.State == job.Running:
			return &jobs[i]
		case first == nil:
			first = &jobs[i]
		}
	}
	return first
}

// NeverScanned says that no scan has gone through any folder of the collection.
func NeverScanned(c collection.Collection) bool {
	return c.Statistics.Files == 0 && slices.ContainsFunc(c.Folders, func(f collection.Folder) bool { return f.Size == nil })
}

// Unscanned says whether the next scan will count files of a collection for the first time.
// A cloud mount is not among them, because only a scan that asks for it looks there.
func Unscanned(c collection.Collection) bool {
	return slices.ContainsFunc(c.Folders, func(f collection.Folder) bool { return f.Size == nil && f.MountKind != storage.Cloud })
}

// SoFar is what a scan that runs knows of a collection: "1.2 TB · 2,046 items so far".
func SoFar(c collection.Collection) string {
	if c.Statistics.Files == 0 {
		return copy.ScanCounting
	}
	if c.Kind == collection.Snapshot || c.Statistics.Items == 0 { // files get their items at the end of a scan
		return copy.ScanSoFar(join(format.Bytes(c.Statistics.Bytes), format.CountOf(c.Statistics.Files, copy.CollectionFile, copy.CollectionFileMany)))
	}
	return copy.ScanSoFar(join(format.Bytes(c.Statistics.Bytes), format.CountOf(c.Statistics.Items, copy.CollectionItem, copy.CollectionItems)))
}

func (k Known) waiting(c collection.Collection, fragment string) CollectionState {
	bytes, snapshot := c.Statistics.WaitingBytes, c.Kind == collection.Snapshot
	s := CollectionState{State: copy.CollectionNothingNew, Tone: ui.Ok}
	switch {
	case bytes > 0 && snapshot:
		s.State, s.Tone = copy.CollectionChanged(format.Bytes(bytes)), ui.Muted
	case bytes > 0:
		s.State, s.Tone = copy.CollectionWaiting(format.Bytes(bytes)), ui.Muted
	case snapshot:
		s.State = copy.CollectionNothingChanged
	case c.Statistics.LaterItems > 0:
		s.State = copy.CollectionNothingWaits // something is new, but nobody has ticked it
	}
	scanning := k.Scanning && len(c.Folders) > 0
	if bytes == 0 && Unscanned(c) {
		s.State, s.Tone = copy.CollectionPartlyUnscanned, ui.Muted
	}

	next := func(state job.State) *job.Job {
		i := slices.IndexFunc(k.Jobs, func(j job.Job) bool { return j.Collection == c.ID && j.State == state && archives(j) })
		if i < 0 {
			return nil
		}
		return &k.Jobs[i]
	}
	queued, scheduled := next(job.Queued), next(job.Scheduled)
	n := collection.NotQueued{Collection: c.ID, Name: c.Name}
	if i := slices.IndexFunc(k.Waits, func(n collection.NotQueued) bool { return n.Collection == c.ID }); i >= 0 {
		n = k.Waits[i]
	}
	if n.CanForce() && !snapshot {
		s.Action = Archive(n, fragment)
	}
	now := ui.Action{Label: copy.CollectionSnapshotNow, Of: c.Name, URL: routes.CollectionSnapshot(c.ID), Target: "#" + fragment}

	switch {
	case c.State == collection.Stopped:
		why := WhyNot(collection.NotQueued{Reason: collection.NotStopped})
		return CollectionState{State: copy.CollectionStopped, Tone: ui.Muted, Note: why.Note, Short: why.Short}
	case queued != nil:
		s.Action, s.Note, s.Short, s.Place = ui.Action{}, k.whyQueued(c, *queued), copy.ChangesQueued, copy.CollectionQueued(copy.CollectionNext)
		if len(queued.Tapes) > 0 {
			s.Short = copy.ChangesQueuedFor(queued.PresentTapes()[0])
		}
		if queued.Position > 1 {
			s.Place = copy.CollectionQueued(format.Ordinal(queued.Position))
		}
		if bytes > 0 {
			s.Tone = ui.Warn
		}
		if scanning {
			s.State, s.Tone, s.Note = copy.BeingScanned, ui.Info, SoFar(c)
		}
	case c.State == collection.Later:
		why := WhyNot(collection.NotQueued{Reason: collection.NotLater, Waiting: 1})
		s.State, s.Tone, s.Note, s.Short = copy.CollectionLater, ui.Muted, why.Note, why.Short
		if snapshot {
			s.Note, s.Action = copy.CollectionLaterSnapshot, now
		}
	case scanning:
		return CollectionState{State: copy.BeingScanned, Tone: ui.Info, Note: SoFar(c), Short: copy.ScanFirst}
	case NeverScanned(c):
		return CollectionState{State: copy.CollectionUnscanned, Tone: ui.Muted, Note: copy.CollectionUnscannedNote, Short: copy.CollectionUnscannedNote}
	case snapshot:
		s.Action, s.Note = now, copy.CollectionNoSnapshot
		if len(c.Volumes) == 0 {
			s.Note = copy.CollectionFirstSnapshot
		}
		s.Short = s.Note
		if scheduled != nil && scheduled.ScheduledAt != nil {
			s.Short = copy.CollectionNextSnap(format.Date(*scheduled.ScheduledAt, k.Now))
			s.Note = s.Short + ", " + format.RelDate(*scheduled.ScheduledAt, k.Now)
		}
	case scheduled != nil:
		s.Action, s.Note, s.Short = ui.Action{}, copy.CollectionInTurn, copy.ChangesQueued
	case bytes == 0:
		s.Action = ui.Action{}
		if Unscanned(c) {
			s.Note, s.Short = copy.CollectionUnscannedNote, copy.CollectionUnscannedNote
		}
	case n.Reason == "": // a job for it has come or gone a moment ago
	default:
		why := WhyNot(n)
		s.Note, s.Short = why.Note, why.Short
		if n.Reason == collection.NotEnough {
			s.Note, s.Short = join(why.Note, why.Short), why.Note
		}
		if why.Tone == ui.Bad || why.Tone == ui.Warn {
			s.Tone = why.Tone
		}
	}
	return s
}

// whyQueued says what a job in the queue waits for, or why it is there.
func (k Known) whyQueued(c collection.Collection, j job.Job) string {
	var under []job.Job
	for _, other := range k.Jobs {
		if begun(other) {
			under = append(under, other)
		}
	}
	if j.Position <= 1 && len(under) == 1 {
		name := under[0].Title
		if i := slices.IndexFunc(k.All, func(other collection.Collection) bool { return other.ID == under[0].Collection }); i >= 0 {
			name = k.All[i].Name
		}
		return copy.CollectionStartsAfter(name)
	}
	if a := c.Settings.Archive; j.Automatic && a != nil && a.StartVolumeAt > 0 && c.Statistics.WaitingBytes >= a.StartVolumeAt {
		return copy.CollectionOver(format.Bytes(a.StartVolumeAt))
	}
	return copy.CollectionInTurn
}

// CopiesApp knows why copies are not made.
type CopiesApp interface {
	CopiesNotQueued(ctx context.Context) ([]app.CopyDue, error)
	ChainsNotQueued(ctx context.Context) ([]app.ChainDue, error)
}

// WhyNoCopies loads Copies and Chains, each only if a volume of All lacks such a copy: Overview asks
// every second while a job runs.
func (k *Known) WhyNoCopies(ctx context.Context, a CopiesApp) (err error) {
	lacks := func(is func(collection.Collection, library.Volume) bool) bool {
		return slices.ContainsFunc(k.All, func(c collection.Collection) bool {
			return slices.ContainsFunc(c.Volumes, func(v library.Volume) bool { return is(c, v) })
		})
	}
	if lacks(func(_ collection.Collection, v library.Volume) bool {
		return len(v.MissingCopies())+len(v.Unfinished()) > 0
	}) {
		if k.Copies, err = a.CopiesNotQueued(ctx); err != nil {
			return err
		}
	}
	if lacks(func(c collection.Collection, v library.Volume) bool { return v.Chains && v.GoodCopies() < c.Copies }) {
		k.Chains, err = a.ChainsNotQueued(ctx)
	}
	return err
}

func join(parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(p string) bool { return p == "" }), " · ")
}
