// Package library knows the tapes that tapeshelf has written: their numbers, the
// volumes on them, which copy each one is, where it is, and what has happened to it.
// It owns the tables tapes, volumes, printed_labels, places, copy_places, trips,
// trip_tapes, blank_tapes and copy_holds. What files are on a tape is in the catalog.
//
// # Numbers
//
// A tape gets its number in three steps, and all of them are one row in tapes:
//
//   - Reserve, when a job is queued. The number is promised to the job, so the
//     user interface can say "it becomes T010", and another job gets the next one.
//     The promise holds also when the settings change. Release ends it, and then
//     the next job gets the number.
//   - Begin, right before the tape is formatted. From now on the number is used for
//     ever, because it may be on the tape or on its label. It stays used when the
//     format fails and when the job is cancelled.
//   - Formatted, when the tape has a volume. Only now is there a tape.
//
// numbers.go has the rule for which number comes next.
//
// # States
//
// Only facts are stored: since when a tape is full, and a Condition, which says
// whether it still counts. The State that the user sees follows from them and from
// the date of the next check. The states of volumes and copies follow from the
// tapes. So they can never contradict each other.
//
// Only a tape with the condition OK counts. With every change of the condition,
// the catalog learns in the same transaction whether the files on the tape count.
//
// That a tape has no end of data is a fact beside its condition, which stays for good; see noend.go.
//
// # Labels
//
// A label that was printed belongs to its number. So a label that was printed in
// advance counts as the one of the tape that gets the number later: somebody has
// put it on the cartridge, although it names no collection.
//
// # Places
//
// The place of a tape is where somebody has seen it: it changes only when the user
// confirms an arrival or edits the tape. So a tape on the way still has the place
// where its trip began, and its trip says that it is on the way. places.go has the
// rule for where a tape belongs, trips.go makes a proposal for the next trip from it,
// and exposure.go says how much would be lost with a place.
package library

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/label"
	"github.com/tapeshelf-org/tapeshelf/internal/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// Tape is a tape that tapeshelf has formatted, or is going to.
type Tape struct {
	ID string // its number, such as "T007"
	// Row is the number by which the catalog knows the tape.
	Row int64
	// Barcode, Generation and Cartridge are empty before Begin.
	Barcode    string // such as "T00007L5"
	Generation tape.Generation
	Cartridge  string // serial number in its chip; "" if it cannot be read
	// UUID is that of the LTFS volume, and the only safe way to recognise the tape.
	// It is empty before Formatted.
	UUID string

	Collection string // slug
	Volume     int
	Copy       int
	// Chain is the number of the tape with which its chain of snapshots begins, which can be this one. It is
	// empty for a tape without snapshots.
	Chain string
	// FirstVolume is set if the tape has several volumes, from this one to Volume.
	FirstVolume int
	// Name is the name of the volume, such as "PS5 Vol. 3". A tape keeps the one with
	// which it was formatted.
	Name string

	State     State
	Condition Condition
	Full      bool // nothing more is added
	// MovedBy is the job that makes a tape on Standby. Otherwise it is 0.
	MovedBy int64
	// InPlaceAt is when a tape that a move has made took the place of the old ones, or nil. A recovery of
	// the catalog does not know it.
	InPlaceAt *time.Time
	// Suspect means that the tape must be checked as a whole before anybody relies on it: a
	// drive could not write on it, or it had something else than what was written. What was
	// read back still counts. A restore takes another copy first if there is one.
	Suspect bool
	// WasDamaged means that a tape that is Replaced was marked as damaged before. If somebody keeps it, it is
	// Damaged again; see KeepReplaced.
	WasDamaged bool
	// NoEndAt is since when it is known that the tape has no end of data, as after a power cut while it was
	// written, or nil. Such a tape never counts again, and nothing is written to it; see noend.go.
	NoEndAt *time.Time
	// AddingAgreedAt is since when the owner has agreed that jobs add to the tape although it has files that exist
	// nowhere else, or nil. Nobody is asked about it again. See Tx.AgreeToAdd.
	AddingAgreedAt *time.Time
	// Leaving means that somebody has chosen that the tape gets nothing new any more, although it is
	// open. It is closed when the next volume begins. See Tx.Leave.
	Leaving bool
	// Place is the id of the place where the tape was seen the last time. It is empty
	// only for a destroyed tape whose place was deleted.
	Place string
	// PlacedAt is when somebody confirmed that. nil if nobody has since the format.
	PlacedAt *time.Time
	// Trip is the trip on which the tape is now, or 0. While it is on the way, Place is
	// where it was before.
	Trip  int64
	Usage tape.Usage
	// OwnBytes is how much of Usage the files have with which the tape describes itself, in
	// /_tapeshelf/. nil if nobody knows it yet. The descriptions before the last one take room too,
	// because nothing on a tape is overwritten; they are not in it.
	OwnBytes *int64

	FormattedAt time.Time
	WrittenAt   *time.Time // the last time; nil before the first
	CheckedAt   *time.Time // when the whole tape was read back the last time
	NextCheckAt *time.Time // nil for a tape that does not count
	// CheckFailedAt is when the last check began that has failed, if that was after CheckedAt.
	// Otherwise it is nil. See Tx.checkFailed.
	CheckFailedAt *time.Time

	// Missing is how many files the volume should have and the tape lacks, because it was rebuilt
	// without them. See catalog.Catalog.MissingFiles.
	Missing int64

	// Unlisted means that the catalog may lack files that are on the tape, and nobody knows which: its
	// list of files was damaged or was not read when the catalog was recovered, or the tape is newer than
	// the catalog. So nobody can say that everything on it is somewhere else. A check reads them; see
	// unlisted.go.
	Unlisted bool

	// LabelPrinted is about the label on the cartridge, not the one on the case.
	LabelPrinted bool
	// Replaces is the tape whose place this one takes when it is complete.
	Replaces   string
	ReplacedBy string
	// PartOf is set on an older copy: the newer tape in whose place it once was, or of which it was a
	// copy. After a move, that one has everything that this one has, and maybe more. After a recovery of
	// the catalog, or if somebody has kept a replaced tape, it may lack something. So nobody may leave this
	// one out who wants all files of a volume; see Beside and older.go.
	PartOf string
	// PartOfIs is the condition of that one.
	PartOfIs Condition
	// Mark is the note that says on an old tape what has become of it, or nil if it needs none.
	Mark    *Mark
	Note    string
	Version int64 // of Place, Note and Condition
}

// Kept says that a recovery of the catalog has kept an old first copy beside PartOf, because the catalog
// does not have every file of it on that one. No other older copy has this number; see recovered.go.
func (t Tape) Kept() bool { return t.PartOf != "" && t.Copy == 1 }

// Outlived says that PartOf does not count any more, so this tape is what is left of its volume, unless another
// copy of PartOf counts.
func (t Tape) Outlived() bool { return t.PartOf != "" && t.PartOfIs != "" && t.PartOfIs != OK }

// CanRebuildNewer says that a rebuild can make PartOf again. It takes files from this tape too.
func (t Tape) CanRebuildNewer() bool { return t.Outlived() && t.PartOfIs != Retired }

// GetsMore says whether jobs add files to the tape of a chain of snapshots, if it is the last one
// there. It is like Volume.GetsMore.
func (t Tape) GetsMore() bool { return t.CanGetMore() && !t.Leaving }

// CanGetMore is GetsMore, also for a tape that is Leaving. What a job has begun to write there is
// still completed.
func (t Tape) CanGetMore() bool { return t.Condition == OK && !t.Full && !t.Suspect }

// Volume is Vol. 1, 2 or 3 of a collection.
type Volume struct {
	Collection string // slug
	Number     int
	// First is set if the tape of the first copy has several volumes, from this one to Number.
	First int
	State VolumeState
	// Suspect and Leaving are those of the first copy that counts; see Tape.
	Suspect, Leaving bool
	// Usage is that of the first copy that counts.
	Usage tape.Usage
	// Row and Generation are those of the tape of that copy. They are 0 if no copy counts.
	Row        int64
	Generation tape.Generation
	// Copies has every copy that the collection wants, and every one that exists. With Chains, it has
	// only those that have or had a tape, so the first one need not be copy 1.
	Copies []Copy
	// Older are the tapes from before a move that have a part of what is on the first copy. They are
	// not among Copies. OlderSets is how many whole copies they make together.
	Older     []OlderCopy
	OlderSets int
	// OnlyOlder means that no newer tape with the volume counts, because it is lost or damaged. Older is all that
	// is left then, and Usage is that of the first one. Nobody knows whether they have everything, so
	// none of them is a copy of the volume, and GoodCopies is 0.
	OnlyOlder bool
	// Chains means that the tapes have snapshots. Then each copy is a chain of its own, which is
	// written from the NAS, and not a copy of copy 1. See chains.go.
	Chains bool
	// Holders are the tapes that count and have the newest snapshot of a volume with Chains, also
	// those that are copies of other volumes. A chain on several tapes has it on one of them, and only
	// if every other one that the snapshot needs counts too.
	Holders []Copy
	// Broken means that there are no Holders, although a tape of the volume with its newest snapshot counts:
	// another tape of the chain is missing.
	Broken bool
	// Continues is the first tape of the chain, if the tape of the first copy that counts is a later one.
	Continues string
}

// GetsMore says whether jobs add files to the volume. They add nothing to a suspect tape: it
// may be a good one, so it is not closed, but first a check has to read all of it. And they add
// nothing new to a tape that is Leaving.
func (v Volume) GetsMore() bool { return v.CanGetMore() && !v.Leaving }

// CanGetMore is like Tape.CanGetMore.
func (v Volume) CanGetMore() bool { return v.State == VolumeOpen && !v.Suspect }

// MissingCopies returns the copies that somebody has to make and that no job makes yet:
// those that were lost, and those that a full volume does not have so far. A volume without
// a single copy has none, because there is nothing to copy. Its files wait again and go on
// another volume. With Chains there is none either: what is missing there is a snapshot on a chain;
// see collection.Collections.ChainsDue.
func (v Volume) MissingCopies() []Copy {
	if v.Chains || !slices.ContainsFunc(v.Copies, func(c Copy) bool { return c.State == CopyWritten }) || v.State == VolumeReplaced {
		return nil
	}
	var missing []Copy
	for _, c := range v.Copies {
		if c.State == CopyLost || c.State == CopyPlanned && v.State == VolumeClosed {
			missing = append(missing, c)
		}
	}
	return missing
}

// Numbers returns the number of a volume, or such as "1–3" if its tape has several.
func (v Volume) Numbers() string { return numbers(v.First, v.Number) }

// Volumes is Volume.Numbers for a tape.
func (t Tape) Volumes() string { return numbers(t.FirstVolume, t.Volume) }

func numbers(first, last int) string {
	if first == 0 || first == last {
		return strconv.Itoa(last)
	}
	return fmt.Sprintf("%d–%d", first, last)
}

// OlderCopy is an old tape that has a part of a volume; see older.go.
type OlderCopy struct {
	Copy
	Name string // of the tape, such as "PS5 Vol. 1"
}

// Copy is one copy of a volume.
type Copy struct {
	Number int
	Tape   string // "" for a planned copy
	Place  string
	State  CopyState
	// Incomplete says of a tape that a job has formatted that not everything on it was read
	// back, or that it does not have everything yet. Empty says that nothing on it counts yet.
	Incomplete, Empty bool
	// Job is the unfinished job that needs the tape of an incomplete copy, or 0. Works says that
	// it runs. Else it waits for its turn or for somebody, is paused, or has stopped.
	Job   int64
	Works bool
}

// Complete says whether the copy has everything that it should have, and all of it was read back.
func (c Copy) Complete() bool { return c.State == CopyWritten && !c.Incomplete }

// Queued says whether a job is going to make the copy and has not begun. The state alone is also
// that of a copy that takes the place of a lost one and that somebody has cancelled halfway.
func (c Copy) Queued() bool { return c.State == CopyQueued && !c.Incomplete }

// Empty returns the copy that gets the first files of the volume, as long as nothing on a tape
// of the volume counts yet. It is nil for any other volume, also for one without a tape.
func (v Volume) Empty() *Copy {
	if v.OnlyOlder {
		return nil
	}
	var empty *Copy
	for i, c := range v.Copies {
		if c.State != CopyWritten {
			continue
		}
		if !c.Empty {
			return nil
		}
		empty = cmp.Or(empty, &v.Copies[i])
	}
	return empty
}

// Good returns the copies that protect the volume. A copy that is not complete protects nothing,
// except that the only one is better than none. With Chains, these are the Holders, if there are any.
// Older copies are never among them. Of a volume that is Broken there is one at most, since what its tapes
// still have is better than nothing.
func (v Volume) Good() []Copy {
	if v.OnlyOlder {
		return nil
	}
	if len(v.Holders) > 0 {
		return v.Holders
	}
	var good, begun []Copy
	for _, c := range v.Copies {
		switch {
		case c.State != CopyWritten || c.Empty:
		case v.Broken && good != nil:
		case c.Complete():
			good = append(good, c)
		case begun == nil:
			begun = []Copy{c}
		}
	}
	if len(good) == 0 {
		return begun
	}
	return good
}

// GoodCopies returns how many copies protect the volume: those of Good, and the older ones if they
// have everything together. Without a tape that counts, it is 0, and also while the first files are
// written. No page and no answer of the API may count more.
func (v Volume) GoodCopies() int {
	good := v.Good()
	if len(v.Holders) == 0 && len(good) > 0 && good[0].Complete() {
		return len(good) + v.OlderSets
	}
	return len(good)
}

// Unfinished returns copy 2 and 3 of a full volume that a job has begun and that no job goes on
// with. They count as little as the MissingCopies, but need no other tape: the next job goes on
// with the one they have.
func (v Volume) Unfinished() []Copy {
	if v.Chains || v.State != VolumeClosed {
		return nil
	}
	var begun []Copy
	for _, c := range v.Copies {
		if c.Number > 1 && c.Incomplete && c.Job == 0 {
			begun = append(begun, c)
		}
	}
	return begun
}

// Changes are what the user can change in a tape. A nil field stays as it is.
type Changes struct {
	Place *string
	Note  *string
}

// Library is the registry of tapes in a store. It is safe for concurrent use.
type Library struct {
	store    *store.Store
	bus      *events.Bus
	settings *settings.Service
	drives   func() []string
	alone    alone
}

// WatchDrives sets how the library finds out which volumes are in the drives, by
// UUID. Without it, no tape is in a drive. Call it before anything else.
func (l *Library) WatchDrives(volumes func() []string) { l.drives = volumes }

// New returns the registry of st.
func New(st *store.Store, bus *events.Bus, s *settings.Service) *Library {
	return &Library{store: st, bus: bus, settings: s}
}

// In returns the registry for the queries that store.WriteTx or ReadTx gives, so
// that a job can store what it has done together with its checkpoint. After the
// commit, pass it to Publish.
func (l *Library) In(ctx context.Context, q *gen.Queries) (*Tx, error) {
	current, err := l.settings.In(ctx, q)
	if err != nil {
		return nil, err
	}
	t, err := in(ctx, q, current)
	if err == nil {
		t.drives, t.alone = l.drives, &l.alone
	}
	return t, err
}

// Publish says what t has changed.
func (l *Library) Publish(t *Tx) {
	for _, id := range t.changedTapes {
		l.bus.Publish(events.TapeUpdated{Tape: id})
	}
	for _, slug := range t.changedCollections {
		l.bus.Publish(events.CollectionUpdated{Collection: slug})
	}
	for _, id := range t.changedTrips {
		l.bus.Publish(events.TripUpdated{Trip: id})
	}
	for _, id := range t.openedProblems {
		l.bus.Publish(events.ProblemOpened{Problem: id})
	}
	for _, id := range t.endedProblems {
		l.bus.Publish(events.ProblemResolved{Problem: id})
	}
	if t.changedPlaces {
		l.bus.Publish(events.PlacesChanged{})
	}
	if t.changedBlank {
		l.bus.Publish(events.BlankTapesChanged{})
	}
}

// Change carries out f in a transaction of its own and publishes what it changed.
func (l *Library) Change(ctx context.Context, f func(*Tx) error) error {
	var t *Tx
	err := l.store.WriteTx(ctx, func(q *gen.Queries) (err error) {
		if t, err = l.In(ctx, q); err != nil {
			return err
		}
		return f(t)
	})
	if err == nil {
		l.Publish(t)
	}
	return err
}

func (l *Library) read(ctx context.Context, f func(*Tx) error) error {
	return l.store.ReadTx(ctx, func(q *gen.Queries) error {
		t, err := l.In(ctx, q)
		if err != nil {
			return err
		}
		return f(t)
	})
}

// Tapes returns all tapes that were ever formatted, by number.
func (l *Library) Tapes(ctx context.Context) (all []Tape, err error) {
	err = l.read(ctx, func(t *Tx) error {
		all = t.Tapes()
		return nil
	})
	return all, err
}

// Tape returns one tape, or a fault.NotFound.
func (l *Library) Tape(ctx context.Context, id string) (one Tape, err error) {
	err = l.read(ctx, func(t *Tx) error {
		one, err = t.Tape(id)
		return err
	})
	return one, err
}

// Volumes returns the volumes of a collection, or a fault.NotFound. One that no
// job has begun or is going to is not among them.
func (l *Library) Volumes(ctx context.Context, collection string) (volumes []Volume, err error) {
	err = l.read(ctx, func(t *Tx) error {
		c, err := t.collection(collection)
		if err != nil {
			return err
		}
		if err := t.prepare(); err != nil {
			return err
		}
		volumes = t.volumesOf(c.ID)
		return nil
	})
	return volumes, err
}

// Volumes returns the volumes of all collections, in a transaction of somebody
// else.
func Volumes(ctx context.Context, q *gen.Queries) ([]Volume, error) {
	t, err := in(ctx, q, config.Settings{}) // volumes do not depend on them
	if err != nil {
		return nil, err
	}
	if err := t.prepare(); err != nil {
		return nil, err
	}
	return t.volumesOf(0), nil
}

// Tapes returns all tapes that were ever formatted, in a transaction of somebody
// else. State and NextCheckAt depend on the settings, so they are empty.
func Tapes(ctx context.Context, q *gen.Queries) ([]Tape, error) {
	t, err := in(ctx, q, config.Settings{})
	if err != nil {
		return nil, err
	}
	all := t.Tapes()
	for i := range all {
		all[i].State, all[i].NextCheckAt = "", nil
	}
	return all, nil
}

// NextNumbers returns the numbers that the next n new tapes get, for labels that
// are printed in advance. Those that wait for a job are among them, because their
// tapes need labels too.
func (l *Library) NextNumbers(ctx context.Context, n int) (ids []string, err error) {
	err = l.read(ctx, func(t *Tx) error {
		ids, err = t.NextNumbers(n)
		return err
	})
	return ids, err
}

// Preview returns the number that a job for a new tape would get now.
func (l *Library) Preview(ctx context.Context, target Target) (id string, err error) {
	err = l.read(ctx, func(t *Tx) error {
		id, err = t.Preview(target)
		return err
	})
	return id, err
}

// PreviewLabel returns the number that a job for a new tape would get now, and the barcode for
// an ordinary tape of a generation. Without a generation there is no barcode.
func (l *Library) PreviewLabel(ctx context.Context, target Target, g tape.Generation) (number, code string, err error) {
	err = l.read(ctx, func(t *Tx) error {
		next, err := t.preview(target)
		if err != nil {
			return err
		}
		number = next.String()
		if g != 0 {
			code, err = barcode(next.prefix, next.number, g, tape.Ordinary)
		}
		return err
	})
	return number, code, err
}

// Numbers returns the number of the tape for each UUID of a volume that is known.
// It also knows tapes that were replaced or count as lost.
func (l *Library) Numbers(ctx context.Context, uuids []string) (map[string]string, error) {
	numbers := map[string]string{}
	if len(uuids) == 0 {
		return numbers, nil
	}
	rows, err := l.store.Read().ListTapesByUUID(ctx, pointers(uuids))
	for _, r := range rows {
		numbers[*r.VolumeUuid] = id(r.Prefix, r.Number, r.Digits)
	}
	return numbers, err
}

func pointers(texts []string) []*string {
	result := make([]*string, len(texts))
	for i := range texts {
		result[i] = &texts[i]
	}
	return result
}

// Edit changes the place or the note of a tape. version is the one on which the
// changes are based.
func (l *Library) Edit(ctx context.Context, id string, version int64, set Changes) (result Tape, err error) {
	err = l.Change(ctx, func(t *Tx) error {
		row, err := t.tape(id)
		if err != nil {
			return err
		}
		if err := fault.CheckVersion(row.Version, version); err != nil {
			return err
		}
		moves := set.Place != nil && *set.Place != row.Place
		if set.Note != nil {
			note, err := cleanNote(*set.Note)
			if err != nil {
				return err
			}
			if note != row.Note {
				row.Note = note
				if !moves { // otherwise moveTo does it
					row.Version++
				}
				if err := t.save(row); err != nil {
					return err
				}
			}
		}
		if moves {
			if err := t.moveTo(row, *set.Place); err != nil {
				return err
			}
		}
		result = t.view(row)
		return nil
	})
	return result, err
}

const maxNote = 2000

func cleanNote(text string) (string, error) {
	note := strings.TrimSpace(text)
	if len(note) > maxNote || !utf8.ValidString(note) ||
		strings.ContainsFunc(note, func(r rune) bool { return !unicode.IsPrint(r) && r != '\n' }) {
		return "", fault.Invalid("note", "must be text with at most 2000 bytes.")
	}
	return note, nil
}

// Tx reads and changes the registry in one transaction. It reads everything at
// the start, because there are at most some hundred tapes.
type Tx struct {
	ctx         context.Context
	q           *gen.Queries
	settings    config.Settings
	now         time.Time
	collections []collection
	volumes     []gen.Volume
	tapes       []*gen.Tape
	printed     map[printedLabel]bool // whether the tape was full then
	places      []gen.Place
	copyPlaces  map[int64][]string // see CopyPlaces
	trips       []*trip
	drives      func() []string // can be nil
	alone       *alone          // can be nil
	files       map[int64]int64 // see filesOnTapes
	facts       facts
	lacks       map[int64]int64         // see Tape.Missing
	readings    map[int64]catalog.Began // see Tape.CheckFailedAt
	marks       map[int64]gen.TapeMark
	unlisted    map[string]bool // by the volume; see Tape.Unlisted

	changedTapes, changedCollections []string
	changedTrips                     []int64
	openedProblems, endedProblems    []int64
	changedPlaces, changedBlank      bool
}

func in(ctx context.Context, q *gen.Queries, current config.Settings) (*Tx, error) {
	t := &Tx{ctx: ctx, q: q, settings: current, now: time.Now()}
	if err := t.loadCollections(); err != nil {
		return nil, err
	}
	var err error
	if t.volumes, err = q.ListVolumes(ctx); err != nil {
		return nil, err
	}
	rows, err := q.ListTapes(ctx)
	if err != nil {
		return nil, err
	}
	for i := range rows {
		t.tapes = append(t.tapes, standby(&rows[i]))
	}
	labels, err := q.ListPrintedLabels(ctx)
	t.printed = map[printedLabel]bool{}
	for _, l := range labels {
		t.printed[printedLabel{l.Number, label.Kind(l.Kind)}] = l.Complete == 1
	}
	if err != nil {
		return nil, err
	}
	if t.places, err = q.ListPlaces(ctx); err != nil {
		return nil, err
	}
	if t.copyPlaces, err = CopyPlaces(ctx, q); err != nil {
		return nil, err
	}
	if t.lacks, err = catalog.In(ctx, q).CountMissing(); err != nil {
		return nil, err
	}
	if t.readings, err = catalog.In(ctx, q).Readings(); err != nil {
		return nil, err
	}
	if err := t.loadMarks(); err != nil {
		return nil, err
	}
	if err := t.loadUnlisted(); err != nil {
		return nil, err
	}
	return t, t.loadTrips()
}

// Tapes returns all tapes that were ever formatted, by number.
func (t *Tx) Tapes() []Tape {
	var all []Tape
	for _, row := range t.tapes {
		if row.VolumeUuid != nil {
			all = append(all, t.view(row))
		}
	}
	return all
}

// Tape returns one tape, or a fault.NotFound.
func (t *Tx) Tape(id string) (Tape, error) {
	row, err := t.tape(id)
	if err != nil {
		return Tape{}, err
	}
	return t.view(row), nil
}

// tape returns the row of a tape that was formatted.
func (t *Tx) tape(number string) (*gen.Tape, error) {
	for _, row := range t.tapes {
		if row.VolumeUuid != nil && id(row.Prefix, row.Number, row.Digits) == number {
			return row, nil
		}
	}
	return nil, fault.New(fault.NotFound, "There is no tape %s.", number)
}

func (t *Tx) row(id *int64) *gen.Tape {
	for _, row := range t.tapes {
		if id != nil && row.ID == *id {
			return row
		}
	}
	return nil
}

func (t *Tx) volume(id *int64) gen.Volume {
	for _, v := range t.volumes {
		if id != nil && v.ID == *id {
			return v
		}
	}
	return gen.Volume{}
}

// save stores a formatted tape.
func (t *Tx) save(row *gen.Tape) error {
	t.changed(row)
	condition := row.Condition
	if Condition(condition) == Standby {
		condition = string(OK) // see standby
	}
	return t.q.SetTape(t.ctx, gen.SetTapeParams{
		ID: row.ID, Copy: row.Copy, Replaces: row.Replaces, UsedBytes: row.UsedBytes, CapacityBytes: row.CapacityBytes,
		WrittenAt: row.WrittenAt, CheckedAt: row.CheckedAt, SuspectAt: row.SuspectAt, FullAt: row.FullAt, Condition: condition, ReplacedBy: row.ReplacedBy,
		PartOf: row.PartOf, PartAt: row.PartAt,
		Place: row.Place, Note: row.Note, Version: row.Version, WasDamaged: row.WasDamaged,
	})
}

// changed remembers what to publish. A number without a tape has no address in
// the API, so only its collection has changed.
func (t *Tx) changed(row *gen.Tape) {
	add := func(list *[]string, name string) {
		if name != "" && !slices.Contains(*list, name) {
			*list = append(*list, name)
		}
	}
	if row.VolumeUuid != nil {
		add(&t.changedTapes, number(row))
	}
	add(&t.changedCollections, t.slug(t.volume(row.VolumeID).CollectionID))
}

func (t *Tx) view(row *gen.Tape) Tape {
	v := t.volume(row.VolumeID)
	result := Tape{
		ID: number(row), Row: row.ID, Generation: tape.Generation(row.Generation), Cartridge: row.Cartridge,
		Collection: t.slug(v.CollectionID), Volume: int(v.Number), Copy: int(row.Copy), Name: t.nameOf(row),
		State: t.state(row), Condition: Condition(row.Condition), Full: row.FullAt != nil, Suspect: row.SuspectAt != nil, Leaving: row.Leaving == 1, WasDamaged: row.WasDamaged == 1,
		Place: t.at(row), PlacedAt: moment(row.PlacedAt),
		Usage:     tape.Usage{Capacity: row.CapacityBytes, Free: row.CapacityBytes - row.UsedBytes},
		OwnBytes:  row.OwnBytes,
		WrittenAt: moment(row.WrittenAt), CheckedAt: moment(row.CheckedAt), NextCheckAt: t.nextCheck(row), InPlaceAt: moment(row.InPlaceAt),
		CheckFailedAt: t.checkFailed(row),
		NoEndAt:       moment(row.NoEndAt), AddingAgreedAt: moment(row.AddingAgreedAt),
		Missing: t.lacks[row.ID],
		Note:    row.Note, Version: row.Version,
	}
	result.LabelPrinted = t.Printed(result.ID, label.Cartridge)
	if trip := t.travelling(row); trip != nil {
		result.Trip = trip.ID
	}
	if row.Barcode != nil {
		result.Barcode = *row.Barcode
	}
	if row.FirstVolume != nil {
		result.FirstVolume = int(*row.FirstVolume)
	}
	if row.MovedBy != nil && result.Condition == Standby {
		result.MovedBy = *row.MovedBy
	}
	if row.VolumeUuid != nil {
		result.UUID, result.FormattedAt, result.Unlisted = *row.VolumeUuid, *moment(row.FormattedAt), t.isUnlisted(row)
	}
	if first := t.row(row.Chain); first != nil {
		result.Chain = number(first)
	}
	if other := t.row(row.Replaces); other != nil {
		result.Replaces = number(other)
	}
	if other := t.row(row.ReplacedBy); other != nil {
		result.ReplacedBy = number(other)
	}
	if other := t.row(row.PartOf); other != nil {
		result.PartOf, result.PartOfIs = number(other), Condition(other.Condition)
	}
	result.Mark = t.viewMark(row)
	return result
}

func moment(seconds *int64) *time.Time {
	if seconds == nil {
		return nil
	}
	return new(time.Unix(*seconds, 0).UTC())
}
