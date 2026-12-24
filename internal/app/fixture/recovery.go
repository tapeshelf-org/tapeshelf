package fixture

import (
	"cmp"
	"context"
	"fmt"
	"path"
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/rebuilding"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// run are files of the same size in one folder, with a verb for the number in their name.
type run struct {
	folder, name string
	files, size  int64
}

// goneFrom are the files on each tape that the NAS does not have any more: of the archives
// and the photos what was deleted, and of the snapshots also the old versions of what was
// changed. A copy has the same as its original.
var goneFrom = map[string][]run{
	"T001": { // three games, deleted in March
		{"/storage/games/ps5/Title 014", "part-%02d.pkg", 3, 46e8},
		{"/storage/games/ps5/Title 031", "part-%02d.pkg", 3, 46e8},
		{"/storage/games/ps5/Title 058", "part-%02d.pkg", 3, 46e8},
	},
	"T005": {{"/storage/photos/2023/04", "DSC_%04d.NEF", 104, 284e5}, {"/storage/photos/2023/05", "DSC_%04d.NEF", 5, 284e5}},
	"T007": {{"/storage/games/retro/psx/demos", "file-%02d.bin", 4, 31e7}},
	"T009": {
		{"/storage/projects/mesa-ps4", "radv-%04d.o", 1480, 285e5}, {"/storage/projects/tapeshelf", "screen-%04d.png", 1027, 285e5},
		{"/storage/docs", "draft-%03d.odt", 630, 285e5}, {"/storage/projects/old", "draft-%02d.odt", 19, 285e5},
	},
}

// RecoveryNeeded is false, because every scenario has its catalog.
func (a *App) RecoveryNeeded(context.Context) (bool, error) { return false, nil }

// RecoveryPlan says where the files of a tape still are. As an example, T001 has failed its
// check, as on the page Problems.
func (a *App) RecoveryPlan(ctx context.Context, id string) (app.RecoveryPlan, error) {
	t, err := a.Tape(ctx, id)
	if err != nil {
		return app.RecoveryPlan{}, err
	}
	h, first := a.home, a.home.original(t)
	one, err := a.TapeCase(ctx, id)
	if err != nil {
		return app.RecoveryPlan{}, err
	}
	p := app.RecoveryPlan{ScannedAt: h.scan.FinishedAt, Blank: &h.blank, BlankPlanned: len(h.promised), New: collection.TapesFor(h.drives).New}
	p.Recovery = library.Recovery{Tape: t, InDrive: one.InDrive, Job: one.Job, Can: library.CanMark(t.Condition), Next: h.newNumbers(1)[0]}
	p.Files = catalog.Amount{Files: h.contents[first].files, Bytes: t.Usage.Used()}
	if p.Files.Files == 0 {
		p.Files.Bytes = 0 // nothing was read back yet
	}
	var gone catalog.Amount
	for _, r := range h.gone[first] {
		if a.scenario != FreshInstall {
			n := catalog.Amount{Files: r.files, Bytes: r.files * r.size}
			gone.Add(n)
			p.Folders = append(p.Folders, catalog.ElsewhereFolder{Path: r.folder, Amount: n})
		}
	}
	p.OnNAS = catalog.Amount{Files: p.Files.Files - gone.Files, Bytes: p.Files.Bytes - gone.Bytes}
	p.Nowhere = gone
	if other := h.otherCopy(t); other != nil {
		p.Copies = []library.Tape{*other}
		if library.Away(*other, h.places) {
			p.CopiesAway = []string{other.ID}
		}
		if gone.Files > 0 {
			p.Others = []library.OtherTape{{Tape: *other, Away: library.Away(*other, h.places), Amount: gone}}
			p.OnTapes, p.Nowhere, p.Folders = gone, catalog.Amount{}, nil
		}
	}
	slices.SortStableFunc(p.Folders, func(a, b catalog.ElsewhereFolder) int { return cmp.Compare(b.Files, a.Files) })
	if taken, err := a.Snapshots(ctx, t.Collection); err == nil { // there are none of every other kind
		p.Snapshots, p.Again = h.chainOf(t, taken.Taken), &app.SnapshotAgain{Job: taken.Job}
		if taken.Next != nil {
			p.Again.At = taken.Next.At
		}
	}
	p.Write, p.Check = h.writing(t.Usage.Used()), reading(t.Usage.Used())

	if problems, err := a.Problems(ctx); err == nil {
		for _, one := range problems.All {
			if one.Kind == app.ProblemTapeCheck && one.Tape == id {
				p.Damage = h.damage(p, one)
				p.CleanedAt, p.OthersRead = new(at(2026, time.December, 15, 19, 0)), true
			}
		}
	}
	// The drive of the household is LTO-5 and reads every tape.
	p.TimeReads(true, func(g tape.Generation) int64 { _, speed := g.Native(); return speed }, h.fromNAS())
	return p, nil
}

// chainOf says what the other tapes have of the snapshots on a tape. The household has one chain.
func (h *household) chainOf(t library.Tape, taken []app.Snapshot) *library.SnapshotsElsewhere {
	e := &library.SnapshotsElsewhere{Begins: true, Chain: h.chainWithout(t)}
	for i, s := range taken {
		if s.Tape == t.ID {
			e.On++
		} else if i == 0 {
			newest := library.SnapshotTape{Tape: *h.tape(s.Tape)}
			if at := slices.Index(s.Needs, t.ID); at >= 0 {
				newest.Lacks, newest.Lost = s.FilesFrom[at], s.FilesFrom[at]
			}
			e.Newest = []library.SnapshotTape{newest}
		}
	}
	return e
}

// UnreadForRebuild is empty, because every file of the household that a check could not read is somewhere else.
func (a *App) UnreadForRebuild(context.Context, string, bool) ([]rebuilding.Unread, error) {
	return nil, nil
}

// UnreadForMove is empty for the same reason.
func (a *App) UnreadForMove(context.Context, string, tape.Generation) ([]rebuilding.Unread, error) {
	return nil, nil
}

// LeftByMove is empty, because no old tape of the household is an older copy.
func (a *App) LeftByMove(context.Context, string, tape.Generation) ([]rebuilding.Unread, error) {
	return nil, nil
}

// JobRebuilding is nil, because no job of the household rebuilds a tape.
func (a *App) JobRebuilding(context.Context, string) (*job.Job, error) { return nil, nil }

// damage is the example of a tape that failed its check. All files that the NAS does not
// have are among those that cannot be read.
func (h *household) damage(p app.RecoveryPlan, problem app.Problem) *library.Damage {
	files := problem.Check.Unreadable
	d := &library.Damage{Others: p.Others}
	d.At, d.Percent = problem.OpenedAt, 71
	d.Unreadable = catalog.Amount{Files: files, Bytes: p.Files.Bytes / p.Files.Files * files}
	d.Readable = catalog.Amount{Files: p.Files.Files - files, Bytes: p.Files.Bytes - d.Unreadable.Bytes}
	d.OnTapes, d.Nowhere = p.OnTapes, p.Nowhere
	d.OnNAS = catalog.Amount{
		Files: files - d.OnTapes.Files - d.Nowhere.Files, Bytes: d.Unreadable.Bytes - d.OnTapes.Bytes - d.Nowhere.Bytes,
	}
	return d
}

// otherCopy returns another tape with the same volume, or nil.
func (h *household) otherCopy(t library.Tape) *library.Tape {
	for i, other := range h.tapes {
		if other.Collection == t.Collection && other.Volume == t.Volume && other.ID != t.ID {
			return &h.tapes[i]
		}
	}
	return nil
}

// OnlyOnTape returns the files that exist nowhere else.
func (a *App) OnlyOnTape(ctx context.Context, id string) ([]catalog.NowhereElse, error) {
	p, err := a.RecoveryPlan(ctx, id)
	if err != nil || p.Nowhere.Files == 0 {
		return nil, err
	}
	var files []catalog.NowhereElse
	for _, r := range a.home.gone[a.home.original(p.Tape)] {
		for n := range r.files {
			files = append(files, catalog.NowhereElse{Path: path.Join(r.folder, fmt.Sprintf(r.name, n+1)), Size: r.size})
		}
	}
	slices.SortFunc(files, func(a, b catalog.NowhereElse) int { return cmp.Compare(a.Path, b.Path) })
	return files, nil
}

// MarkTape is refused, as every other action.
func (a *App) MarkTape(context.Context, string, library.Condition, int64) (library.Tape, error) {
	return library.Tape{}, Refused()
}

func (a *App) FindTape(context.Context, string, int64) (library.Tape, error) {
	return library.Tape{}, Refused()
}

func (a *App) KeepReplaced(context.Context, string, int64) (library.Tape, error) {
	return library.Tape{}, Refused()
}

// CatalogRecovery is what the page would show if the data folder of the household was
// lost, which has not happened:
//
//   - Everyday: the catalog was read from T007, and T008 and T009 may have more.
//   - Migration: T008 was read after that. On another day somebody goes on and inserts a tape
//     of another tapeshelf.
//   - FreshInstall: nothing was read yet, and the drive is empty.
func (a *App) CatalogRecovery(context.Context) (app.CatalogRecovery, error) {
	h := households[a.scenario]()
	d := &h.drives[0]
	d.State, d.Job, d.Loaded = drives.StateIdle, 0, nil
	r := app.CatalogRecovery{Needed: true, Possible: true, Example: true, Drives: h.drives[:1], Match: app.MatchWaits}
	if a.scenario == FreshInstall {
		return r, nil
	}
	older, newer := h.catalogOn("T007"), h.catalogOn("T008")
	r.Read = &older
	if a.scenario == Migration {
		r.Read = &newer
	}
	for _, t := range h.tapes {
		one := app.RecoveredTape{Tape: t, State: app.RecoveredKnown}
		one.WrittenAt = h.writtenBefore(t, r.Read.At)
		switch {
		case t.ID == r.Read.Tape:
			one.State = app.RecoveredSource
		case t.ID == older.Tape:
			one.State = app.RecoveredOlder
		case !t.Full:
			one.State = app.RecoveredWanted
		}
		r.Tapes = append(r.Tapes, one)
	}
	if a.scenario == Migration {
		d.Loaded = &drives.Loaded{LTFS: true, Cartridge: tape.Tape{Cartridge: "HP-S26000399102", Generation: 5, Content: tape.ContentVolume}}
		r.Found = &app.FoundCatalog{Kind: app.FoundOther, Tape: "T003", Name: "Scans Vol. 2", Barcode: barcode("T003", 5), WrittenAt: new(at(2026, time.May, 2, 17, 30)), Another: true,
			Why: "This tape belongs to another tapeshelf, or to a catalog that was lost: nothing connects the catalog on it with the one here. Its files were not added. They can be read without tapeshelf: /_tapeshelf/README.txt on the tape says how."}
		return r, nil
	}
	h.load("T007", 0)
	d.State = drives.StateIdle
	in := h.tape("T007")
	r.Found = &app.FoundCatalog{Kind: app.FoundRead, Tape: in.ID, Name: in.Name, Barcode: in.Barcode, WrittenAt: in.WrittenAt, Files: 3, Bytes: 51e6, Copy: &older}
	return r, nil
}

// StartCatalogRebuild, SkipRecoveryTape and StartFresh refuse, because nothing can change here.
func (a *App) StartCatalogRebuild(context.Context) (*job.Job, error) { return nil, Refused() }

func (a *App) SkipRecoveryTape(context.Context, string) (app.CatalogRecovery, error) {
	return app.CatalogRecovery{}, Refused()
}

func (a *App) StartFresh(context.Context, string) (app.CatalogRecovery, error) {
	return app.CatalogRecovery{}, Refused()
}

// catalogOn is the copy of the catalog on a tape.
func (h *household) catalogOn(id string) app.CatalogCopy {
	t := h.tape(id)
	c := app.CatalogCopy{Tape: t.ID, Name: t.Name, At: *t.WrittenAt, Collections: len(h.collections), Took: 6 * time.Second}
	for _, other := range h.tapes {
		if !other.FormattedAt.After(c.At) {
			c.Tapes++
		}
	}
	for _, one := range h.collections {
		c.Files += one.Statistics.Files
	}
	return c
}

// writtenBefore is when a tape was written the last time, as a copy of the catalog from a
// moment knows it.
func (h *household) writtenBefore(t library.Tape, at time.Time) *time.Time {
	if !t.WrittenAt.After(at) {
		return t.WrittenAt
	}
	for _, j := range h.jobs { // the newest first
		if j.State == job.Done && slices.Contains(j.Tapes, t.ID) && !j.FinishedAt.After(at) {
			return j.FinishedAt
		}
	}
	return &t.FormattedAt
}
