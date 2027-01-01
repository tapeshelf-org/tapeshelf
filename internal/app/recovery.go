package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/buffer"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/archiving"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/rebuilding"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/relay"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/scan"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// RecoveryPlan says where the files of a tape still exist, and how its volume gets a
// complete tape again.
type RecoveryPlan struct {
	library.Recovery // the folders in it are absolute

	// ScannedAt is when the last scan of the NAS ended, or nil if it was not complete, while one
	// runs, and before the first.
	ScannedAt *time.Time
	// NotSeen are the folders of the collection that the last scan could not judge, or that no
	// scan has found since the catalog was recovered. Nobody knows whether their files are still
	// there, and they count as if they were.
	NotSeen []string
	// CleanedAt is when the drive was cleaned between two checks of a damaged tape that both had
	// errors, or nil. OthersRead means that it has read other tapes without an error since.
	CleanedAt  *time.Time
	OthersRead bool
	// Read are the sources that a rebuild reads into the staging folder, in its order. Write and
	// Check are estimates for writing the new tape afterwards and reading it back, or 0 if nobody
	// can say. The job does one after the other, so it takes about ReadTime, Write and Check
	// together, and the time in which somebody changes a tape.
	Read         []RebuildRead
	Write, Check time.Duration
	// Refused is the message for the user if RebuildTape would refuse the tape now, or "".
	Refused string
	// CannotRead are the tapes of Others that no drive here can read, by their numbers.
	CannotRead []string
	// Blank are the tapes on the shelf, or nil if nobody has counted them. BlankPlanned is how
	// many of them have a number that a job was promised.
	Blank        *int
	BlankPlanned int
	// New is the generation of the tape that a drive here writes, or 0 if there is no drive.
	New     tape.Generation
	Rebuild *job.Job // the unfinished job that rebuilds the volume, or nil
	// Again is the next snapshot, for a tape that has some. Nothing rebuilds such a tape, so this
	// is what puts the folders on a tape again. It is nil for every other tape.
	Again *SnapshotAgain
}

// RebuildRead is a source that a rebuild reads into the staging folder before it writes the new
// tape. With two drives too, because the files come from several sources and each one is compared
// with its sha256 there; only a copy and a move go straight from one drive to the other.
type RebuildRead struct {
	Tape  string // the number of the tape, or "" for the NAS
	Bytes int64
	// Takes is about how long reading it takes, or 0 if nobody can say.
	Takes time.Duration
	// Away means that somebody has to bring the tape. "Rebuild now" reads it later, and only
	// "Wait for" before the new tape is written.
	Away bool
}

// ReadTime is about how long the job reads before it writes, without the tapes that are away. It is 0
// if nobody can say.
func (p RecoveryPlan) ReadTime() (sum time.Duration) {
	for _, r := range p.Read {
		if r.Away {
			continue
		}
		if r.Takes == 0 {
			return 0
		}
		sum += r.Takes
	}
	return sum
}

// TimeReads fills Read from the amounts of the plan. oldReads says whether a drive here can read the
// old tape, tapeSpeed how fast a tape of a generation is read, and nas how fast the NAS gives files,
// in bytes per second.
//
// The old tape is read as a whole, because reading it is a check, unless it is lost or destroyed. One without an
// end of data is read at the end, and only for files that nothing else has. The
// NAS and the other tapes are read for what the old tape does not have. Where nobody knows that yet,
// because no check has read the tape, they count for every file that they have, as the page does.
func (p *RecoveryPlan) TimeReads(oldReads bool, tapeSpeed func(tape.Generation) int64, nas int64) {
	p.Read = nil
	onNAS, others := p.OnNAS, p.Others
	noEnd := p.Tape.NoEndAt != nil
	if p.Damage != nil && !noEnd {
		onNAS, others = p.Damage.OnNAS, p.Damage.Others
	}
	old := oldReads && (p.Tape.Condition == library.OK || p.Tape.Condition == library.Damaged)
	if old && !noEnd {
		used := p.Tape.Usage.Used()
		p.Read = append(p.Read, RebuildRead{Tape: p.Tape.ID, Bytes: used, Takes: atSpeed(used, tapeSpeed(p.Tape.Generation))})
	}
	if onNAS.Bytes > 0 {
		p.Read = append(p.Read, RebuildRead{Bytes: onNAS.Bytes, Takes: atSpeed(onNAS.Bytes, nas)})
	}
	for _, o := range others {
		if !slices.Contains(p.CannotRead, o.Tape.ID) {
			p.Read = append(p.Read, RebuildRead{Tape: o.Tape.ID, Bytes: o.Bytes, Takes: atSpeed(o.Bytes, tapeSpeed(o.Tape.Generation)), Away: o.Away})
		}
	}
	if only := p.OnlyOld(); old && noEnd && only.Files > 0 {
		p.Read = append(p.Read, RebuildRead{Tape: p.Tape.ID, Bytes: only.Bytes, Takes: atSpeed(only.Bytes, tapeSpeed(p.Tape.Generation))})
	}
}

// OnlyOld is what only the old tape can still give: files that nothing else has, without those that a check
// could not read there.
func (p *RecoveryPlan) OnlyOld() catalog.Amount {
	only := p.Nowhere
	if p.Damage != nil {
		only.Files, only.Bytes = max(0, only.Files-p.Damage.Nowhere.Files), max(0, only.Bytes-p.Damage.Nowhere.Bytes)
	}
	return only
}

// SnapshotAgain says when a collection gets its next snapshot.
type SnapshotAgain struct {
	Job *job.Job  // that takes one already or is in the queue for it, or nil
	At  time.Time // when it comes by itself; zero while there is a job, and if nothing is scheduled
	// Refused is the message for the user if TakeSnapshot would refuse one now, or "".
	Refused string
}

// ToBuy returns how many blank tapes are missing for the new tape and for what the jobs in
// the queue need. It is 0 if nobody has counted the tapes.
func (p RecoveryPlan) ToBuy() int {
	if p.Blank == nil {
		return 0
	}
	needed := p.BlankPlanned
	if p.Rebuild == nil {
		needed++
	}
	return TapesToBuy(needed, *p.Blank, 0)
}

// RecoveryPlan looks for every file of a tape on the NAS and on the other tapes. For a tape with
// two million files that takes about two seconds, and up to half a minute if the NAS does not have
// any of them.
func (a *App) RecoveryPlan(ctx context.Context, id string) (RecoveryPlan, error) {
	found, err := a.library.Recovery(ctx, id)
	if err != nil {
		return RecoveryPlan{}, err
	}
	p := RecoveryPlan{Recovery: found}
	for i := range p.Folders {
		p.Folders[i].Path = a.absolute(p.Folders[i].Path)
	}
	if err := a.timeRebuild(ctx, &p); err != nil {
		return RecoveryPlan{}, err
	}
	if err := a.refusesRebuild(ctx, &p); err != nil {
		return RecoveryPlan{}, err
	}
	if p.Again, err = a.snapshotAgain(ctx, p); err != nil {
		return RecoveryPlan{}, err
	}
	blank, err := a.library.BlankTapes(ctx)
	if err != nil {
		return RecoveryPlan{}, err
	}
	p.Blank, p.BlankPlanned = blank.Count, blank.Promised
	if p.Rebuild, err = a.rebuildOf(ctx, p.Tape.ID); err != nil {
		return RecoveryPlan{}, err
	}
	p.ScannedAt, p.NotSeen, err = a.lastLook(ctx, p.Tape.Collection)
	return p, err
}

// lastLook returns when the last scan of the NAS ended, or nil as in RecoveryPlan.ScannedAt, and the folders of a
// collection that it could not judge.
func (a *App) lastLook(ctx context.Context, slug string) (at *time.Time, notThere []string, err error) {
	if a.scanner == nil { // as in a test without a storage folder
		return nil, nil, nil
	}
	s, err := a.scanner.Status(ctx)
	if err != nil {
		return nil, nil, err
	}
	if s.Result == scan.Complete || s.Result == scan.Incomplete {
		at = s.FinishedAt
	}
	all, err := a.collections.List(ctx)
	if err != nil {
		return nil, nil, err
	}
	return at, notSeen(all, slug, s.Report), nil
}

// notSeen returns the folders of a collection of which nobody knows what is there now. A problem can
// also be above them, such as a storage folder that is not mounted.
func notSeen(all []collection.Collection, slug string, last scan.Report) (folders []string) {
	add := func(path string) {
		if !slices.Contains(folders, path) {
			folders = append(folders, path)
		}
	}
	for _, p := range last.Problems {
		if c := collectionAt(all, p.Path); c != nil && c.ID == slug {
			add(p.Path)
		}
	}
	for _, c := range all {
		for _, f := range c.Folders {
			if c.ID != slug {
				continue
			}
			below := func(p scan.Problem) bool {
				return strings.HasPrefix(f.Path+"/", strings.TrimSuffix(p.Path, "/")+"/")
			}
			// Nobody has the paths of the problems that are too many for the list.
			if f.Unseen || last.MoreProblems > 0 || slices.ContainsFunc(last.Problems, below) {
				add(f.Path)
			}
		}
	}
	return folders
}

// timeRebuild estimates the steps from how fast the drive was lately, or else at best, and looks
// up what is known about the drive.
func (a *App) timeRebuild(ctx context.Context, p *RecoveryPlan) error {
	_, best := p.Tape.Generation.Native()
	s := speeds{best: best}
	oldReads := true
	if a.drives != nil { // it is nil in tests without a drive
		all := a.drives.List()
		measured, err := a.speeds(ctx, all)
		if err != nil {
			return err
		}
		s.measured, p.New = measured.measured, collection.TapesFor(all).New
		oldReads = !drives.NoneReads(all, p.Tape.Generation)
		for _, o := range slices.Concat(p.Others, p.damagedOthers()) {
			if drives.NoneReads(all, o.Tape.Generation) && !slices.Contains(p.CannotRead, o.Tape.ID) {
				p.CannotRead = append(p.CannotRead, o.Tape.ID)
			}
		}
		if p.Damage != nil {
			tried, err := a.drives.TriedAgain(ctx, p.Tape.ID)
			if err != nil {
				return err
			}
			p.CleanedAt, p.OthersRead = tried.Cleaned, tried.OthersRead
		}
	}
	for step, takes := range map[string]*time.Duration{job.StepWrite: &p.Write, job.StepVerify: &p.Check} {
		*takes = atSpeed(p.Tape.Usage.Used(), s.of(job.Pass{Kind: rebuilding.Name, Step: step}))
	}
	nas, err := a.nasSpeed(ctx, p.Tape.Collection)
	if err != nil {
		return err
	}
	p.TimeReads(oldReads, s.reading, nas)
	return nil
}

// reading is how fast the drive reads a tape of a generation for a rebuild. Reading back the new tape
// is reading a tape and nothing else, and a tape of an older generation is no faster than that
// generation is.
func (s speeds) reading(g tape.Generation) int64 {
	_, best := g.Native()
	return min(s.of(job.Pass{Kind: rebuilding.Name, Step: job.StepVerify}), cmp.Or(best, s.best))
}

// nasSpeed is how fast the job reads the files of a collection on the NAS, in bytes per second: the
// slowest of its mounts as the last jobs and measurements have found it, or what a network of one
// gigabit gives if nothing is known.
func (a *App) nasSpeed(ctx context.Context, slug string) (int64, error) {
	if a.flows == nil || a.storage == nil || a.drives == nil { // as in a test
		return storage.Gigabit, nil
	}
	c, err := a.collections.Get(ctx, slug)
	if f, ok := errors.AsType[*fault.Error](err); ok && f.Code == fault.NotFound {
		return storage.Gigabit, nil // its folders are gone with it
	} else if err != nil {
		return 0, err
	}
	b, err := a.Buffer(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return 0, err
		}
		return storage.Gigabit, nil // the plan does not wait for a share that is gone
	}
	return cmp.Or(slowestOf(c.Folders, b.Sources), storage.Gigabit), nil
}

// slowestOf returns the speed of the slowest source that has a folder, as far as it is known, or 0.
// The source of a folder is the deepest one above it or at it.
func slowestOf(folders []collection.Folder, sources []buffer.Source) (slowest int64) {
	for _, f := range folders {
		var at *buffer.Source
		for i, s := range sources {
			if buffer.Within(f.Path, s.Path) && (at == nil || len(s.Path) > len(at.Path)) {
				at = &sources[i]
			}
		}
		if at != nil && at.Speed > 0 && (slowest == 0 || at.Speed < slowest) {
			slowest = at.Speed
		}
	}
	return slowest
}

func (p RecoveryPlan) damagedOthers() []library.OtherTape {
	if p.Damage == nil {
		return nil
	}
	return p.Damage.Others
}

// refusesRebuild asks the job itself, so that the page never offers what the job refuses.
func (a *App) refusesRebuild(ctx context.Context, p *RecoveryPlan) error {
	if a.rebuilds == nil { // as in a test without jobs
		return nil
	}
	plan, err := a.rebuilds.Plan(ctx, p.Tape.ID)
	if err != nil {
		return err
	}
	refused := plan.Refused()
	if refused == nil && !plan.HasRoom {
		page, err := a.jobs.List(ctx, job.NotEnded, paging.Request{Limit: paging.MaxLimit})
		if err != nil {
			return err
		}
		// What another job has in the staging folder is gone before this one begins.
		if !slices.ContainsFunc(page.Items, relay.HasFiles) {
			refused = plan.NoRoom()
		}
	}
	if f, ok := errors.AsType[*fault.Error](refused); ok {
		p.Refused = f.Message
	}
	return nil
}

// snapshotAgain returns nil for a tape without snapshots.
func (a *App) snapshotAgain(ctx context.Context, p RecoveryPlan) (*SnapshotAgain, error) {
	if p.Snapshots == nil || a.jobs == nil {
		return nil, nil
	}
	c, err := a.collections.Get(ctx, p.Tape.Collection)
	if err != nil {
		return nil, err
	}
	page, err := a.jobs.List(ctx, job.NotEnded, paging.Request{Limit: paging.MaxLimit})
	if err != nil {
		return nil, err
	}
	again := &SnapshotAgain{Job: snapshotJob(page.Items, c.ID), At: c.NextSnapshot}
	if again.Job != nil {
		again.Refused = fmt.Sprintf("Job %d takes one.", again.Job.ID)
		return again, nil
	}
	_, err = a.jobs.DryRun(ctx, archiving.SnapshotSpec(c.ID))
	f, ok := errors.AsType[*fault.Error](err)
	if err != nil && !ok {
		return nil, err
	}
	if ok && !a.isScheduled(ctx, f) {
		again.Refused = f.Message
	}
	return again, nil
}

// absolute returns a path of the catalog as the user knows it.
func (a *App) absolute(relative string) string { return path.Join(a.storage.folders.Root, relative) }

// OnlyOnTape returns the files that exist on one tape and nowhere else, by their path.
func (a *App) OnlyOnTape(ctx context.Context, id string) ([]catalog.NowhereElse, error) {
	files, err := a.library.NowhereElse(ctx, id)
	for i := range files {
		files[i].Path = a.absolute(files[i].Path)
	}
	return files, err
}

// MarkTape records that a tape is lost, damaged or destroyed. A job that waits for it goes on
// without it.
//
// version is that of the tape when somebody decided it, as for EditTape, or 0 if nobody knows.
func (a *App) MarkTape(ctx context.Context, id string, reason library.Condition, version int64) (library.Tape, error) {
	if reason == library.OK {
		return library.Tape{}, fault.Invalid("reason", "must be lost, damaged or destroyed.")
	}
	return a.library.MarkAs(ctx, id, reason, version)
}

// FindTape records that a lost tape was found. It is what it was before. version is as for MarkTape.
func (a *App) FindTape(ctx context.Context, id string, version int64) (library.Tape, error) {
	return a.library.MarkAs(ctx, id, library.OK, version)
}

// KeepReplaced makes a tape count again that another one has replaced, as one more copy of its volume.
// version is as for MarkTape.
func (a *App) KeepReplaced(ctx context.Context, id string, version int64) (library.Tape, error) {
	return a.library.KeepReplaced(ctx, id, version)
}

// RetireTape does what somebody has decided about an old tape in whose place there is another one.
// It erases nothing. known says what somebody gives up with library.Discard; its version is as for MarkTape.
func (a *App) RetireTape(ctx context.Context, id string, d library.Disposition, known library.Discarded) (library.Tape, error) {
	stay := ""
	for _, one := range a.drives.List() {
		if one.Loaded != nil && one.Loaded.Tape == id {
			stay = one.Loaded.Stay
		}
	}
	return a.library.Decide(ctx, id, d, stay, known)
}

// GivingUp is what the question behind the button "Nobody needs it" says about an old tape.
type GivingUp struct {
	library.GivingUp // the folders in it are absolute

	// ScannedAt and NotSeen are as in RecoveryPlan.
	ScannedAt *time.Time
	NotSeen   []string
}

// MayGiveUp says whether the page of a tape has that button, and if not, why.
func (a *App) MayGiveUp(ctx context.Context, id string) (library.GivingUp, error) {
	return a.library.MayGiveUp(ctx, id)
}

// BeforeGivingUp looks for every file of an old tape on the NAS and on the other tapes. It takes as long as
// RecoveryPlan.
func (a *App) BeforeGivingUp(ctx context.Context, id string) (GivingUp, error) {
	found, err := a.library.BeforeGivingUp(ctx, id)
	if err != nil {
		return GivingUp{}, err
	}
	g := GivingUp{GivingUp: found}
	for i := range g.Elsewhere.Folders {
		g.Elsewhere.Folders[i].Path = a.absolute(g.Elsewhere.Folders[i].Path)
	}
	g.ScannedAt, g.NotSeen, err = a.lastLook(ctx, g.Tape.Collection)
	return g, err
}

// GiveUpTape is RetireTape with library.Discard for somebody who has answered that question, with the same rules;
// see library.Tx.Discard. missing is the number of files that the question has named, and version that
// of the tape then. Both are always compared with what is so now.
func (a *App) GiveUpTape(ctx context.Context, id string, missing, version int64) (library.Tape, error) {
	return a.library.GiveUp(ctx, id, library.Discarded{Version: version, Nowhere: missing})
}

// CatalogRecovery is how far a catalog is that comes back from the tapes, because the data
// folder was empty.
type CatalogRecovery struct {
	// Needed is false if there is a catalog.
	Needed bool
	// Possible means that the setup has not ended and nobody has begun with it, so a tape can
	// give this instance its catalog. It is always true if Needed is.
	Possible bool
	// Adds means that the setup has ended: the catalog belongs to the user, and reading a tape adds its files.
	Adds bool
	// Ready means that the catalog of the tapes is in use, so the user can end the setup.
	Ready  bool
	Drives []drives.Drive
	// Found is what is in a drive, or nil. If several drives have a tape and the catalog belongs to the user
	// already, it is the first one that the catalog does not know.
	Found *FoundCatalog
	// Holder is another job that keeps the drive with that tape, or the first drive if all are empty. No tape is
	// read there before it gives the drive back. It is nil for none.
	Holder *job.Job
	// Read is the newest copy of the catalog that was read, or nil for none.
	Read *CatalogCopy
	// Tapes are all tapes that tapeshelf knows of by now, by number.
	Tapes []RecoveredTape
	Job   *job.Job // that reads a tape now, or nil
	Match MatchState
	// Scan compares the catalog with the NAS, or has done it. It says nothing while Match is
	// MatchWaits.
	Scan scan.Status
	// Matched counts the files on the NAS that are on a tape, and Waiting those that go on one
	// after the setup. Both leave out the folders in NotFound.
	Matched, Waiting catalog.Amount
	// NotFound are the folders whose files the last scan has not found, by their path. They wait
	// until a scan finds them. NoFolder are collections without any folder: their tape had only
	// its own list, which does not say where the files were.
	NotFound []string
	NoFolder []collection.Collection
	Again    SetAgain
	// Problem says why the recovered catalog could not be put in place, or is "".
	Problem string
	// Example means that this is sample data.
	Example bool
}

// SetAgain is what does not come back from a tape, with what there is of it by now.
type SetAgain struct {
	Writers  []drives.Drive          // the drives that write new tapes
	Messages []Messages              // the ways on which messages go
	Tokens   int                     // how many there are
	NoSignIn bool                    // everybody who can reach this instance can do everything
	Commands []collection.Collection // the snapshots without a command that runs before them
	Photos   []collection.Collection // whose previews are made again
}

// CatalogCopy is a copy of the catalog in the folder /_tapeshelf/ of a tape.
type CatalogCopy struct {
	Tape, Name  string // "T007" and "Retro Games Vol. 1"
	At          time.Time
	Tapes       int
	Files       int64
	Collections int
	Took        time.Duration
}

// FoundCatalog is the tape in the drive.
type FoundCatalog struct {
	Kind FoundKind
	Tape string // its number, or "" if it has none
	Name string // from the chip of the cartridge
	// Barcode and WrittenAt are from the chip too.
	Barcode   string
	WrittenAt *time.Time
	Files     int   // in /_tapeshelf/
	Bytes     int64 // in /_tapeshelf/
	// Copy is the catalog on it, or nil if there is none that can be read.
	Copy *CatalogCopy
	// Why says for FoundOther why its files were not added, and what can be done. Another means that this is
	// because its catalog has nothing to do with the one here. For FoundRead, Why says what is missing, if the
	// catalog did not get everything from the tape.
	Why     string
	Another bool
	// Known means that the catalog in use has the tape. Added counts the files on it that it did not know before the
	// tape was read.
	Known bool
	Added catalog.Amount
}

// FoundKind says what the tape in the drive is good for.
type FoundKind string

const (
	FoundUnread  FoundKind = "unread" // its catalog was not read yet
	FoundRead    FoundKind = "read"
	FoundForeign FoundKind = "foreign" // written by another program
	// FoundOther is a tape that was not added to this library: it is of another tapeshelf, its number is taken,
	// or nothing says where it belongs. FoundCatalog.Why has the reason.
	FoundOther   FoundKind = "other_library"
	FoundDamaged FoundKind = "damaged" // of tapeshelf, but its folder cannot be read
	FoundNewer   FoundKind = "newer"   // written by a newer version of tapeshelf
	FoundBlank   FoundKind = "blank"
)

// RecoveredTape is a tape that a copy of the catalog names.
type RecoveredTape struct {
	library.Tape
	State RecoveredState
	// OldList is for a RecoveredDamaged tape that is not damaged: its list is from before its last files.
	OldList bool
}

// RecoveredState says whether the catalog has everything that is on a tape.
type RecoveredState string

const (
	RecoveredKnown  RecoveredState = "known"  // everything on it is in the catalog
	RecoveredSource RecoveredState = "source" // the catalog was read from it
	// RecoveredOlder: its catalog was read too, and another tape has a newer one.
	RecoveredOlder   RecoveredState = "older"
	RecoveredWanted  RecoveredState = "wanted"  // it may have more
	RecoveredSkipped RecoveredState = "skipped" // it may have more, and the user goes on without it
	RecoveredDamaged RecoveredState = "damaged" // it may have more, and cannot be read
)

// MatchState is how far the comparison of the catalog with the NAS is.
type MatchState string

const (
	MatchWaits   MatchState = "waits" // the catalog is not in use yet
	MatchRunning MatchState = "running"
	MatchDone    MatchState = "done"
	MatchStopped MatchState = "stopped" // the scan was cancelled or has failed
)
