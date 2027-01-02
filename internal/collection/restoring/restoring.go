// Package restoring is the job kind restore: it brings files back from the tapes.
//
// # Steps
//
//	plan    makes the list of files, and chooses for each from which tape it is read.
//	read    reads one tape after the other, each in the order of what is on it. The tape that
//	        is in the drive comes first, and then the job waits for the others.
//	verify  puts the files together that were in parts on several tapes, and checks each as a
//	        whole. All other files were checked while they were read.
//
// The list is in the tables restore_files and restore_reads, because a collection can have
// millions of files. A row goes when its file has come back, so what is left is what is
// still to do.
//
// # From where
//
// Of several tapes that have a file, the one in the drive is taken, then one at home, then
// the one with the lowest number. A suspect tape comes after all others, see library.Tape.
// A place on a tape
// that was never read back is the last resort: it is used if no other place has the version,
// because the hash tells in any case whether it is right. If a file cannot be read or is not
// what was written, the job takes another place for it, until there is none. Then it says so
// in its log and goes on with the others.
//
// A tape that is marked as damaged comes after all of these, and only if the request has
// AllowDamagedTapes, because somebody has to know what that means. So the job reads from it only what no
// tape that counts has, or what could not be read from any of those. If it cannot be read from the damaged tape
// either, the last older version comes back that a tape has that counts, as it would without the damaged tape,
// unless somebody has chosen the version. A tape that is lost, destroyed, replaced or retired is never asked for.
// Whatever comes back, the damaged tape stays damaged, and nothing on it counts.
//
// A tape is only mounted read-only, so nothing on it changes. After a power cut, LTFS would
// first have to repair the volume, which writes to the tape. This job never does that: it
// asks for the tape with its write-protect tab closed, and then LTFS reads it as it is.
//
// # As of a time
//
// With as_of, everything comes back as one snapshot has it. The job looks for the snapshot when
// it begins and keeps its number, so one that is taken later changes nothing. Its list has the
// files that the snapshot has, each with the content of that time, and the rest of the job is
// the same. Only the choice of the tape is another one: that with most of the files comes
// first; see collection.SelectedAsOf. A folder can come back in part: only what the next snapshot
// has deleted, for example.
//
// # What is true when the job ends at any moment
//
// A file gets its content under a temporary name, and its own name only after the hash was
// right and the disk has stored it; see storage.NewFile. The job does that for a batch of
// files, and says in its checkpoint first what it is going to do:
//
//	Hand    these files get their content now    after an interruption: delete what is there
//	Ready   all of them are complete             after an interruption: those that have no
//	                                             temporary file any more have their name, if
//	                                             their content is there. Others are read again
//
// So a file comes back once, and the job goes on after the last batch. Of a file in parts,
// the parts that were read stay under the temporary name until the last one is there.
package restoring

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/pipeline"
	"github.com/tapeshelf-org/tapeshelf/internal/storage"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// Name is the name of the kind in the API.
const Name = "restore"

// Request is what comes back, and where: the parameters of the job.
type Request struct {
	Files []File `json:"files"`
	// Items and Folders come back with everything that is in them.
	Items   []int64  `json:"items"`
	Folders []Folder `json:"folders"`
	// Photos are whole months of the page Photos.
	Photos []Photos `json:"photos,omitempty"`
	// AsOf brings everything back as the last snapshot at that time or before has it. nil
	// means the last version that a tape has.
	AsOf *time.Time `json:"as_of"`
	// To is a folder. Every file comes back below it with its path in the storage folder,
	// so the storage folder itself is the place where the files were. "" is a folder of its
	// own; see Own and OwnOf.
	To string `json:"to"`
	// OnConflict says what happens if there is a file already. "" is storage.Rename, which
	// keeps it.
	OnConflict storage.Conflict `json:"on_conflict"`
	// AllowDamagedTapes means that what no other tape has is read from tapes that are marked as damaged.
	AllowDamagedTapes bool `json:"allow_damaged_tapes,omitempty"`
}

// File is a version of a file.
type File struct {
	ID      int64 `json:"id"`
	Version int64 `json:"version,omitempty"` // 0 for the current one
}

// Folder is a folder of a collection.
type Folder struct {
	Collection string `json:"collection"`
	Path       string `json:"path"`
	// Only leaves out the files that are not a part of the snapshot of AsOf, such as those that
	// the next one has deleted.
	Only catalog.Only `json:"only,omitempty"`
}

// Photos are the photos of some months that a tape has, as the page Photos counts them.
type Photos struct {
	Collection string `json:"collection"`
	// FirstMonth and LastMonth are such as "2019-12". "" leaves the range open at that end.
	FirstMonth string `json:"first_month,omitempty"`
	LastMonth  string `json:"last_month,omitempty"`
	// Tape is that of the first copy that counts, or "" for every tape. The photos can come
	// from another copy.
	Tape string `json:"tape,omitempty"`
	// Except are the ids of the files that stay out.
	Except []int64 `json:"except,omitempty"`
}

// Selection returns what comes back.
func (r *Request) Selection() collection.Selection {
	s := collection.Selection{Items: r.Items, EachRest: true}
	for _, f := range r.Files {
		s.Files = append(s.Files, collection.SelectedFile(f))
	}
	for _, f := range r.Folders {
		s.Folders = append(s.Folders, collection.SelectedFolder(f))
	}
	for _, p := range r.Photos {
		s.Photos = append(s.Photos, collection.SelectedPhotos(p))
	}
	return s
}

// Own returns the folder for a restore for which nobody has chosen one.
func Own(storageDir string, day time.Time) string {
	return path.Join(storageDir, storage.RestoreFolder, day.Format(time.DateOnly))
}

// OwnOf is Own for a snapshot. It has another folder for each one, so that the files of two
// snapshots never get mixed, also if both are from the same minute.
func OwnOf(storageDir string, s collection.SnapshotOf) string {
	return path.Join(storageDir, storage.RestoreFolder, s.Collection+"-"+s.TakenAt.Format("2006-01-02-150405"))
}

// Drives is what the kind needs from *drives.Registry.
type Drives interface {
	List() []drives.Drive
}

// Folders is what the kind needs from *storage.Folders.
type Folders interface {
	Places(context.Context) ([]storage.Place, error)
	Destination(ctx context.Context, folder string) (string, storage.Place, error)
	FreeBytes(context.Context, storage.Place) (int64, error)
	Create(ctx context.Context, at storage.Place, temporary string, how storage.Creation) (*storage.NewFile, error)
	Reopen(ctx context.Context, at storage.Place, temporary string) (*storage.NewFile, error)
	Store(context.Context, []*storage.NewFile) error
	Remove(ctx context.Context, at storage.Place, temporary string) error
	Exists(ctx context.Context, at storage.Place, file string) (bool, error)
	Settle(ctx context.Context, at storage.Place, temporary, name string, how storage.Conflict) (string, error)
	Settled(ctx context.Context, at storage.Place, name string, size int64, content [32]byte, how storage.Conflict) (string, error)
	SyncFolder(ctx context.Context, at storage.Place, file string) error
}

// Config is what the jobs work with.
type Config struct {
	Log         *slog.Logger
	Store       *store.Store
	Collections *collection.Collections
	Catalog     *catalog.Catalog
	Library     *library.Library
	Drives      Drives
	Folders     Folders
	Settings    func(context.Context) (config.Settings, error)
	StorageDir  string
}

// Kind implements job.Kind.
type Kind struct {
	Config
	// These are for tests. tune changes the options of the pipeline, and reached is called at
	// every moment at which an interruption matters.
	tune    func(*pipeline.Options)
	reached func(ctx context.Context, moment string) error

	mu        sync.Mutex
	pipelines map[string]*pipeline.Pipeline // by the serial number of the drive
}

var _ job.Kind = (*Kind)(nil)

// New returns the kind. Register it as Name.
func New(c Config) *Kind {
	return &Kind{Config: c, pipelines: map[string]*pipeline.Pipeline{}, reached: func(context.Context, string) error { return nil }}
}

func (k *Kind) pipeline(serial string) *pipeline.Pipeline {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.pipelines[serial] == nil {
		k.pipelines[serial] = pipeline.New()
	}
	return k.pipelines[serial]
}

// maxSelected is how many files, items, folders and exceptions one request can have. A folder
// or a range of months with any number of files counts as one.
const maxSelected = 10000

func read(raw json.RawMessage) (r Request, err error) {
	if err := job.ReadParams(raw, &r); err != nil {
		return r, fault.New(fault.BadRequest, "A restore has the parameters files, a list of objects with id and version, items, a list of numbers, folders, a list of objects with collection, path and only, photos, a list of objects with collection, first_month, last_month, tape and except, as_of, to, on_conflict and allow_damaged_tapes.")
	}
	r.OnConflict = cmp.Or(r.OnConflict, storage.Rename)
	n := len(r.Files) + len(r.Items) + len(r.Folders) + len(r.Photos)
	for _, p := range r.Photos {
		n += len(p.Except)
		for _, month := range []string{p.FirstMonth, p.LastMonth} {
			if _, err := catalog.ParseMonth(month); month != "" && err != nil {
				return r, fault.Invalid("photos", "must have months such as 2019-12.")
			}
		}
	}
	switch {
	case n == 0:
		return r, fault.Invalid("files", "must have something, or items, folders or photos.")
	case n > maxSelected:
		return r, fault.Invalid("files", fmt.Sprintf("must not have more than %d entries together with items and folders. Select the folder around them.", maxSelected))
	case r.AsOf != nil && len(r.Photos) > 0:
		return r, fault.Invalid("photos", "must be empty with as_of, because only collections of the kind Snapshot have snapshots.")
	case r.AsOf != nil && slices.ContainsFunc(r.Files, func(f File) bool { return f.Version != 0 }):
		return r, fault.Invalid("files", "must not have a version together with as_of. The snapshot says which version it is.")
	case r.AsOf == nil && slices.ContainsFunc(r.Folders, func(f Folder) bool { return f.Only != catalog.AllOfSnapshot }):
		return r, fault.Invalid("folders", "must not have only without as_of, because that is a part of a snapshot.")
	case slices.ContainsFunc(r.Folders, func(f Folder) bool { return f.Only != catalog.AllOfSnapshot && partNames[f.Only] == "" }):
		return r, fault.Invalid("folders", "must have new, changed, deleted or replaced as only.")
	case !slices.Contains(storage.Conflicts, r.OnConflict):
		return r, fault.Invalid("on_conflict", "must be rename, skip or overwrite.")
	}
	return r, nil
}

// Plan is job.Description.Details: what the job would do at this moment.
type Plan struct {
	Title string
	// To is the folder, and Missing is how much of what was selected no tape has.
	To         string
	OnConflict storage.Conflict
	Missing    int
	// Amount is an estimate if About is true, as in collection.Selected.
	catalog.Amount
	About bool
	// Rest is what no tape that can be used has, but one that is marked as damaged. It is in Amount and
	// in Tapes only with AllowDamagedTapes.
	Rest collection.Rest
	// MissingRest is how many of Missing have a Rest.
	MissingRest int
	// Tapes are in the order in which the job asks for them. InDrive are the numbers of those
	// that are in a drive now.
	Tapes   []collection.OnTapes
	InDrive []string
	// CannotRead are the numbers of those that no drive here can read. What only they have does
	// not come back.
	CannotRead []string
	// Free is how much room there is. It is nil if the files go to several disks.
	Free *int64
	// Takes is an estimate, from the moment when the first tape is in the drive.
	Takes time.Duration
	// Own is the folder that a restore gets if nobody chooses another one. Original is the
	// storage folder, for a restore to where the files were.
	Own, Original string

	// The rest is only for a restore as of a time. AsOf is when its snapshot was taken.
	AsOf *time.Time
	// LeftOut are files that were there, but are not in the snapshot, and LeftOutFiles the
	// absolute paths of the first collection.MaxLeftOut of them. OnNoTape are in the snapshot,
	// and no tape that can be used has them any more.
	LeftOut      int64
	LeftOutFiles []string
	OnNoTape     int64
}

// Unreadable means that no drive here can read any of the tapes, so the restore is refused.
func (p *Plan) Unreadable() bool { return len(p.Tapes) > 0 && len(p.CannotRead) == len(p.Tapes) }

// changeTape is about how long a tape takes besides reading: to load, to mount, to wind and
// to eject it.
const changeTape = 2 * time.Minute

// Describe implements job.Kind.
func (k *Kind) Describe(ctx context.Context, raw json.RawMessage) (job.Description, error) {
	r, err := read(raw)
	if err != nil {
		return job.Description{}, err
	}
	p := &Plan{OnConflict: r.OnConflict, Own: Own(k.StorageDir, time.Now()), Original: k.StorageDir}
	var snapshot collection.SnapshotOf
	if r.AsOf != nil {
		if snapshot, err = k.Collections.SnapshotAt(ctx, r.Selection(), *r.AsOf); err != nil {
			return job.Description{}, err
		}
		p.Own, p.AsOf = OwnOf(k.StorageDir, snapshot), &snapshot.TakenAt
	}
	p.To = cmp.Or(r.To, p.Own)
	to, at, err := k.destination(ctx, p.To)
	if err != nil {
		return job.Description{}, aboutFolder(err)
	}
	p.To = path.Join(k.StorageDir, to)
	better, inside, err := k.first(ctx)
	if err != nil {
		return job.Description{}, err
	}
	var selected collection.Selected
	if p.AsOf == nil {
		selected, err = k.selected(ctx, r.Selection(), better)
	} else {
		var then collection.SelectedAsOf
		then, err = k.Collections.SelectedAsOf(ctx, asOf(r, snapshot.ID), k.never(), better)
		selected, p.LeftOut, p.LeftOutFiles, p.OnNoTape = then.Selected, then.LeftOut, then.LeftOutFiles, then.OnNoTape
	}
	if err != nil {
		return job.Description{}, err
	}
	if selected.Unknown > 0 {
		return job.Description{}, fault.New(fault.BadRequest, "The catalog does not have %s of what is selected.", count(selected.Unknown, "entry", "entries"))
	}
	p.Rest = selected.Rest
	if r.AllowDamagedTapes {
		selected.WithRest()
		p.OnNoTape = max(0, p.OnNoTape-p.Rest.Files)
	}
	p.Amount, p.About = selected.Amount, selected.About
	for _, e := range selected.Entries {
		if e.Files == 0 {
			p.Missing++
			if e.Rest.Files > 0 {
				p.MissingRest++
			}
		}
	}
	if p.Missing == len(selected.Entries) && p.Rest.Files > 0 {
		return job.Description{}, onlyDamaged(p.Rest.Damaged())
	} else if p.Missing == len(selected.Entries) && p.AsOf != nil && p.OnNoTape == 0 {
		return job.Description{}, notInSnapshot(p)
	} else if p.Missing == len(selected.Entries) {
		if i := slices.IndexFunc(selected.Entries, func(e collection.SelectedEntry) bool { return e.File != nil && e.File.NeverHere }); i >= 0 {
			f := selected.Entries[i].File
			return job.Description{}, fault.New(fault.Conflict, "“%s” was moved to “%s”, and no tape has anything under the old path. Select it there.", shown(f.Path), shown(f.MovedTo))
		}
		return job.Description{}, fault.New(fault.Conflict, "No tape that can be used has what is selected.")
	}
	p.estimate(selected.Tapes, k.never(), better, inside)
	if err := k.room(ctx, p, to, at, &selected); err != nil {
		return job.Description{}, aboutFolder(err)
	}
	p.Title = title(&selected, p.AsOf)
	d := job.Description{
		Title: p.Title, Access: job.ReadTape, Steps: []string{job.StepPlan, job.StepRead, job.StepVerify},
		Total: job.Amount{Bytes: p.Bytes, Files: p.Files}, TapeIndex: 1, TapeCount: len(p.Tapes), Details: p,
	}
	for _, t := range p.Tapes {
		d.Tapes = append(d.Tapes, t.Tape.ID)
	}
	// Only a job is refused. The dry run still says which tapes these are.
	if p.Unreadable() {
		d.Added = func(context.Context, *gen.Queries, int64) ([]string, func(), error) {
			return nil, nil, fault.New(fault.Conflict, "What is selected is only on tapes that no drive here can read: %s.", strings.Join(p.CannotRead, ", "))
		}
	}
	d.Collection = selected.Entries[0].Collection
	for _, e := range selected.Entries {
		if e.Collection != d.Collection {
			d.Collection = ""
		}
	}
	return d, nil
}

// Reading is what a restore reads of a selection at this moment.
type Reading struct {
	// Selected has its tapes in the order in which the job asks for them, also those of each entry.
	collection.Selected
	// InDrive and CannotRead are as in Plan.
	InDrive, CannotRead []string
}

// Reads says which tapes a restore of the last versions would read. It follows the rules of
// Describe, but asks no disk, and refuses nothing. So a page can say it long before anybody has
// decided where the files go.
func (k *Kind) Reads(ctx context.Context, selection collection.Selection) (*Reading, error) {
	better, inside, err := k.first(ctx)
	if err != nil {
		return nil, err
	}
	s, err := k.selected(ctx, selection, better)
	if err != nil {
		return nil, err
	}
	var p Plan
	p.estimate(s.Tapes, k.never(), better, inside)
	s.Tapes = p.Tapes
	for _, e := range s.Entries {
		slices.SortFunc(e.Tapes, func(a, b collection.OnTapes) int { return better(a.Tape, b.Tape) })
	}
	return &Reading{s, p.InDrive, p.CannotRead}, nil
}

// asOf returns what comes back if it is as in a snapshot.
func asOf(r Request, snapshot int64) collection.Selection {
	s := r.Selection()
	s.Snapshot = snapshot
	return s
}

// onlyDamaged is the fault for a selection of which only tapes have something that are marked as damaged.
func onlyDamaged(tapes []string) error {
	text := "Only %s has what is selected, and it is marked as damaged."
	if len(tapes) > 1 {
		text = "Only %s have what is selected, and they are marked as damaged."
	}
	f := fault.New(fault.Conflict, text+" Some files may not be readable. Each file is compared with its checksum, and nothing counts as archived again until it is archived anew. To read them all the same, say so with allow_damaged_tapes.", strings.Join(tapes, ", "))
	f.Details = map[string]any{"tapes": tapes}
	return f
}

// notInSnapshot is the fault for a selection of which the snapshot has nothing.
func notInSnapshot(p *Plan) error {
	at := p.AsOf.UTC().Format(time.RFC3339)
	f := fault.New(fault.Conflict, "Nothing of what is selected was there when the snapshot of %s was taken. Choose another one.", at)
	if p.LeftOut > 0 {
		f = fault.New(fault.Conflict, "The snapshot of %s does not have what is selected, because it could not be read or was changed at that moment. Choose another one.", at)
	}
	f.Details = map[string]any{"field": "as_of"}
	return f
}

// selected is collection.Selected, with the places that the job takes for a single file: it
// knows which tape is in the drive, and has a last resort.
func (k *Kind) selected(ctx context.Context, selection collection.Selection, better func(a, b library.Tape) int) (collection.Selected, error) {
	s, err := k.Collections.Selected(ctx, selection, better)
	if err != nil {
		return s, err
	}
	for i := range s.Entries {
		e := &s.Entries[i]
		if e.File == nil {
			continue
		}
		at := slices.IndexFunc(e.File.Versions, func(v collection.FileVersion) bool { return v.N == e.Version })
		v := e.File.Versions[at]
		from := places(v, nil, false, better)
		if v.SHA256 == nil || from == nil {
			continue
		}
		e.Amount, e.Tapes, e.Rest = catalog.Amount{Files: 1, Bytes: v.Size}, nil, collection.Rest{}
		for _, l := range from {
			e.Tapes = append(e.Tapes, collection.OnTapes{Tape: l.Tape, Amount: catalog.Amount{Files: 1, Bytes: l.Size}})
		}
	}
	s.Sum()
	return s, nil
}

// first returns the order in which the job reads the tapes, and the UUIDs of those that are
// in a drive.
func (k *Kind) first(ctx context.Context) (better func(a, b library.Tape) int, inside []string, err error) {
	for _, d := range k.Drives.List() {
		if d.Loaded != nil && d.Loaded.Cartridge.Volume.UUID != "" {
			inside = append(inside, d.Loaded.Cartridge.Volume.UUID)
		}
	}
	better, err = k.better(ctx, inside...)
	return better, inside, err
}

// estimate fills in the tapes and how long the job takes.
func (p *Plan) estimate(tapes []collection.OnTapes, never func(library.Tape) bool, better func(a, b library.Tape) int, inside []string) {
	p.Tapes = slices.SortedFunc(slices.Values(tapes), func(a, b collection.OnTapes) int { return better(a.Tape, b.Tape) })
	for _, t := range p.Tapes {
		if never(t.Tape) {
			p.CannotRead = append(p.CannotRead, t.Tape.ID)
			continue
		}
		p.Takes += changeTape
		if _, speed := t.Tape.Generation.Native(); speed > 0 {
			p.Takes += time.Duration(float64(t.Bytes) / float64(speed) * float64(time.Second))
		}
		if slices.Contains(inside, t.Tape.UUID) {
			p.InDrive = append(p.InDrive, t.Tape.ID)
		}
	}
}

// compareBool puts false before true.
func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case b:
		return -1
	}
	return 1
}

// never says which tapes no drive here can read.
func (k *Kind) never() func(library.Tape) bool {
	all := k.Drives.List()
	return func(t library.Tape) bool { return drives.NoneReads(all, t.Generation) }
}

// better returns the order in which tapes are read: those that a drive here can read, then those
// that nobody doubts, then those in a drive, by their UUIDs, then those at home. Tapes that are marked as
// damaged come after all others.
func (k *Kind) better(ctx context.Context, inDrive ...string) (func(a, b library.Tape) int, error) {
	var home string
	err := k.Store.ReadTx(ctx, func(q *gen.Queries) (err error) {
		home, err = library.Home(ctx, q)
		return err
	})
	nearer := collection.Nearer(home)
	never := k.never()
	in := func(t library.Tape) bool { return slices.Contains(inDrive, t.UUID) }
	return collection.DamagedLast(func(a, b library.Tape) int {
		return cmp.Or(compareBool(never(a), never(b)), compareBool(a.Suspect, b.Suspect), compareBool(in(b), in(a)), nearer(a, b))
	}), err
}

// places returns from where a version is read, or nil if that is not possible. failed are
// the files on tapes from which it could not be read. damaged means that a tape that is marked as damaged
// can have what no other place has.
func places(v collection.FileVersion, failed []int64, damaged bool, better func(a, b library.Tape) int) []collection.Location {
	counts := func(l collection.Location) bool { return l.Readable && !slices.Contains(failed, l.TapeFile) }
	if found := v.Reads(counts, better); found != nil {
		return found
	}
	left := func(l collection.Location) bool { return !slices.Contains(failed, l.TapeFile) }
	if found := v.Reads(func(l collection.Location) bool { return l.Tape.Condition == library.OK && left(l) }, better); found != nil || !damaged {
		return found
	}
	return v.ReadsDamaged(left, better)
}

// title is what the job is called. asOf is the time of a snapshot, or nil.
func title(s *collection.Selected, asOf *time.Time) string {
	if asOf != nil {
		return titleOf(s) + " as of " + asOf.Format(time.DateOnly)
	}
	return titleOf(s)
}

// partNames are the parts of a snapshot that can come back, as titles name them.
var partNames = map[catalog.Only]string{
	catalog.OnlyNew: "what was new in", catalog.OnlyChanged: "what was changed in",
	catalog.OnlyDeleted: "what was deleted from", catalog.OnlyReplaced: "what was replaced in",
}

func titleOf(s *collection.Selected) string {
	if len(s.Entries) == 1 && s.Entries[0].Photos == nil {
		if part := partNames[s.Entries[0].Only]; part != "" {
			return "Restore " + part + " " + shown(path.Base(s.Entries[0].Path))
		}
		return "Restore " + shown(path.Base(s.Entries[0].Path))
	}
	photos := slices.ContainsFunc(s.Entries, func(e collection.SelectedEntry) bool { return e.Photos != nil })
	switch {
	case photos && s.About:
		return "Restore about " + count(s.Files, "file", "files")
	case !photos && (s.Files == 1 || s.About):
		return "Restore " + count(len(s.Entries), "file or folder", "files and folders")
	}
	return "Restore " + count(s.Files, "file", "files")
}

// shown is a path for the user. It can have bytes that are no text.
func shown(file string) string { return strings.ToValidUTF8(file, "�") }

func count[N int | int64](n N, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// size is such as "96.4 GB".
func size(bytes int64) string {
	value, name := float64(bytes), "bytes"
	for _, next := range []string{"KB", "MB", "GB", "TB"} {
		if value < 1000 {
			break
		}
		value, name = value/1000, next
	}
	if name == "bytes" {
		return fmt.Sprintf("%d bytes", bytes)
	}
	return strings.Replace(fmt.Sprintf("%.1f %s", value, name), ".0 ", " ", 1)
}

// Look implements job.Kind. Any tape that the job still needs is right, whatever it has
// asked for.
func (k *Kind) Look(ctx context.Context, r job.Record, drive tape.DriveInfo, status tape.Status) (job.Sight, error) {
	if r.Wait.Reason != job.ReasonTape {
		return job.NotYet, nil
	}
	var c checkpoint
	if err := r.Load(&c); err != nil {
		return job.NotYet, err
	}
	// If it was lost meanwhile, or if the drive is another one now that cannot read it, Step
	// looks for another tape.
	all := k.Drives.List()
	if t, err := k.Library.Tape(ctx, r.Wait.Tape); err != nil || !c.usable(t) ||
		!drive.Generation.Reads(t.Generation) && (len(drives.ChosenOf(all)) < 2 || drives.NoneReads(all, t.Generation)) {
		return job.Right, err
	}
	if status.Tape == nil {
		return job.NotYet, nil
	}
	for _, t := range c.Tapes {
		if t.is(status.Tape) && (!t.Locked || status.Tape.WriteProtected) {
			return job.Right, nil
		}
	}
	return job.Wrong, nil // Step ejects it and says why
}

// Resume implements job.Kind. Every step begins with what an interruption has left.
func (k *Kind) Resume(context.Context, *job.Run) (job.Outcome, error) { return job.Continue(), nil }

// Cleanup implements job.Kind: it deletes the files that are not complete, and the list.
func (k *Kind) Cleanup(ctx context.Context, r job.Record) error {
	var c checkpoint
	if err := r.Load(&c); err != nil {
		return err
	}
	if c.Listed || c.Files > 0 {
		at, err := k.Folders.Places(ctx)
		if err != nil {
			return err
		}
		left, err := k.incomplete(ctx, r.ID, &c)
		if err != nil {
			return err
		}
		for _, f := range left {
			place, ok := storage.PlaceOf(at, f.Path)
			if !ok {
				continue
			}
			switch err := k.Folders.Remove(ctx, place, storage.Temporary(f.Path, r.ID, f.N)); {
			case ctx.Err() != nil:
				return ctx.Err()
			case storage.WhyNot(err) == storage.Hangs:
				return err // later
			case err != nil:
				k.Log.WarnContext(ctx, "cannot delete a file that has not come back completely", "job", r.ID, "file", shown(f.Path), "err", err)
			}
		}
	}
	return k.Store.WriteTx(ctx, func(q *gen.Queries) error { return q.DeleteRestoreFiles(ctx, r.ID) })
}

// incomplete returns the files that can have something under their temporary names.
func (k *Kind) incomplete(ctx context.Context, id int64, c *checkpoint) (files []gen.RestoreFile, err error) {
	q := k.Store.Read()
	hand := slices.Clone(c.Hand)
	for _, r := range c.Ready {
		hand = append(hand, r.N)
	}
	for _, n := range hand {
		f, err := q.GetRestoreFile(ctx, gen.GetRestoreFileParams{Job: id, N: n})
		if missing(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		files = append(files, f)
	}
	parts, err := q.ListRestoreParts(ctx, id)
	return append(files, parts...), err
}

// checkpoint is what a step needs from the ones before it. The list is in the database.
type checkpoint struct {
	// To is the folder, below the storage folder and "" for that itself. Mount and Identity
	// say what was mounted there when the job began. They are empty for the storage folder
	// itself: then the last scan knows what was mounted where each file was.
	To              string
	Started         bool
	Mount, Identity string
	// Snapshot is the number of the snapshot for a restore as of a time, and TakenAt its time.
	Snapshot int64     `json:",omitempty"`
	TakenAt  time.Time `json:",omitzero"`

	// At is how far the list is, and Listed means that it has everything.
	At     collection.SelectionCursor
	Listed bool
	// Files is the number of the last file in it.
	Files       int64
	Total, Done job.Amount

	// Tapes are those that the job still needs, in the order in which it asks for them, and
	// Read those that it is done with.
	Tapes []need
	Read  []string
	// Damaged are the tapes, by their numbers in the catalog, that are read although they are marked as damaged. All
	// that a tape has that counts was given to that one after the mark.
	Damaged []int64 `json:",omitempty"`
	// NoEnd are the numbers of the tapes of which the log says already that they are read without LTFS.
	NoEnd []string `json:",omitempty"`

	// Hand and Ready are described at the top of the package.
	Hand  []int64
	Ready []ready

	Result result
}

// usable says whether the job reads from a tape in its condition.
func (c *checkpoint) usable(t library.Tape) bool {
	return t.Condition == library.OK || t.Condition == library.Damaged && slices.Contains(c.Damaged, t.Row)
}

// ready is a file that is complete, under its temporary name.
type ready struct{ N, Size int64 }

// result is what came of the files.
type result struct {
	Restored job.Amount
	// Renamed are among Restored. Skipped were there already.
	Renamed, Skipped int64
	// NotOnTape are no versions on a tape that can be used, Unreadable could not be read
	// anywhere, and Refused could not be written.
	NotOnTape, Unreadable, Refused int64
	// OnlyDamaged are among NotOnTape: a tape that is marked as damaged has them, which the request does
	// not allow.
	OnlyDamaged int64 `json:",omitempty"`
	// Damaged are the numbers of the tapes marked as damaged from which something was read.
	Damaged []string `json:",omitempty"`
	// LeftOut were there, but are not in the snapshot.
	LeftOut int64 `json:",omitempty"`
	// Older came back as an older version, because no tape has the current one.
	Older int64
	// Fallen are among Older: the current version could not be read from a tape that is marked as damaged.
	Fallen int64 `json:",omitempty"`
	// Unverified came from a place that nobody had read back.
	Unverified int64
	// Without counts what the system did not allow to set, such as "owner".
	Without map[string]int64 `json:",omitempty"`
	// WithoutFolders is the same for the folders that the job has made.
	WithoutFolders map[string]int64 `json:",omitempty"`
}

// need is a tape that the job reads.
type need struct {
	ID              string
	Row             int64
	UUID, Cartridge string
	Generation      tape.Generation `json:",omitempty"`
	// Locked means that the tape must come with its write-protect tab closed.
	Locked bool `json:",omitempty"`
	// Damaged means that it is marked so. Then nothing about it makes the job stop.
	Damaged bool `json:",omitempty"`
	// NoEnd means that the tape has no end of data. Then the job needs no write-protect tab.
	NoEnd bool `json:",omitempty"`
}

// is says whether a tape in a drive is this one. Reading does no harm, and every file is
// compared, so one of both proofs is enough: the volume, or the cartridge if the drive cannot
// say which volume is on it.
func (n *need) is(t *tape.Tape) bool {
	if uuid := t.KnownUUID(); uuid != "" {
		return uuid == n.UUID
	}
	return n.Cartridge != "" && t.Cartridge == n.Cartridge && (t.Content == tape.ContentVolume || t.Content == tape.ContentUnknown)
}

// Step implements job.Kind.
func (k *Kind) Step(ctx context.Context, run *job.Run) (job.Outcome, error) {
	w := &work{Kind: k, run: run, drive: run.Drive()}
	var raw json.RawMessage
	if err := errors.Join(run.Load(&w.c), run.Params(&raw)); err != nil {
		return job.Outcome{}, err
	}
	var err error
	if w.r, err = read(raw); err != nil {
		return job.Outcome{}, err
	}
	step := map[string]func(context.Context) (job.Outcome, error){job.StepPlan: w.plan, job.StepRead: w.read, job.StepVerify: w.verify}[run.Step()]
	out, err := step(ctx)
	return w.explain(ctx, out, err)
}

// work is one call of Step.
type work struct {
	*Kind
	run   *job.Run
	drive tape.Drive
	r     Request
	c     checkpoint
}

// storeError is an error of the catalog.
type storeError struct{ error }

func (e storeError) Unwrap() error { return e.error }

// stopError means that the user has to do something, and then resume the job.
type stopError struct{ message string }

func (e stopError) Error() string { return e.message }

// follow says whether the files go to another folder than the one where they were. Then they and
// the new folders get their rights from there.
func (w *work) follow() bool { return w.c.To != "" }

// save stores the checkpoint, and what also does in the same transaction. also may be nil.
func (w *work) save(also func(context.Context, *gen.Queries) error) error {
	if err := w.run.Save(&w.c, also); err != nil {
		return storeError{err}
	}
	return nil
}

func (w *work) log(format string, args ...any) error {
	if err := w.run.Log(format, args...); err != nil {
		return storeError{err}
	}
	return nil
}

// maxTold is how many files of each kind of trouble get a line in the log, because that has
// not room for all.
const maxTold = 100

// tell writes a line about the nth file of one kind of trouble.
func (w *work) tell(n int64, format string, args ...any) error {
	switch {
	case n < maxTold:
		return w.log(format, args...)
	case n == maxTold:
		return w.log(format+" More files like this are only counted.", args...)
	}
	return nil
}

// explain turns an error into what the user needs to know.
func (w *work) explain(ctx context.Context, out job.Outcome, err error) (job.Outcome, error) {
	if err == nil {
		return out, nil
	}
	if ctx.Err() != nil {
		return job.Outcome{}, ctx.Err()
	}
	if stop, ok := errors.AsType[stopError](err); ok {
		return job.Stop(stop.message, 0), nil
	}
	if _, storing := errors.AsType[storeError](err); storing {
		w.Log.ErrorContext(ctx, "a restore cannot store how far it is", "job", w.run.ID, "err", err)
		return job.Stop("tapeshelf could not store how far the job is. Look whether the data folder is full. Then resume the job.", 0), nil
	}
	switch {
	case errors.Is(err, tape.ErrDriveGone):
		w.run.Detail("The drive was gone. The job goes on when it is back.")
	case len(w.c.Tapes) > 0 && (errors.Is(err, tape.ErrNoTape) || errors.Is(err, tape.ErrWrongTape)):
		return w.wait(ctx, w.c.Tapes[0], "The tape left the drive.", nil), w.name(&w.c.Tapes[0])
	}
	return job.Outcome{}, err
}
