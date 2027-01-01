package library

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// Condition says whether a tape counts, and if not, why.
type Condition string

const (
	OK        Condition = "ok"
	Lost      Condition = "lost"      // nobody knows where it is; it can be found
	Damaged   Condition = "damaged"   // it cannot be read completely
	Destroyed Condition = "destroyed" // it does not exist any more, or was erased
	Replaced  Condition = "replaced"  // another tape has everything; it can be kept as a copy
	Retired   Condition = "retired"   // nobody needs it; its cartridge can be used again
	// Standby is a tape to which a collection moves: it counts only when it takes the place of the
	// old ones, also after everything on it was read back. See moving.go.
	Standby Condition = "standby"
)

// State is what the user sees: the condition, or for a tape that counts, what to
// do with it.
type State string

const (
	StateOpen State = "open" // the next files of its volume go there
	StateFull State = "full"
	// StateCheckDue comes before open and full. Such a tape can still be open.
	StateCheckDue State = "check_due"
)

// VolumeState says whether a volume gets more files.
type VolumeState string

const (
	VolumePlanned VolumeState = "planned" // a job is going to write its first tape
	VolumeOpen    VolumeState = "open"
	VolumeClosed  VolumeState = "closed"
	// VolumeReplaced means that the files are in another volume, on newer tapes.
	VolumeReplaced VolumeState = "replaced"
)

// CopyState says whether a copy of a volume exists.
type CopyState string

const (
	CopyPlanned CopyState = "planned" // the collection wants it, and nobody makes it yet
	CopyQueued  CopyState = "queued"  // a job is making it or is going to
	CopyWritten CopyState = "written"
	CopyLost    CopyState = "lost" // its tape is lost, damaged or destroyed
)

// action is a change of the condition of a tape. This table has all of them.
type action struct {
	from []Condition
	to   Condition
	// refused ends a sentence that starts with the tape and its condition.
	refused string
}

var (
	lose    = action{[]Condition{OK}, Lost, "cannot be marked as lost"}
	find    = action{[]Condition{Lost}, OK, "cannot be marked as found"}
	damage  = action{[]Condition{OK, Standby, Lost}, Damaged, "cannot be marked as damaged"}
	repair  = action{[]Condition{Damaged}, OK, "cannot count as readable again"}
	destroy = action{[]Condition{OK, Standby, Lost, Damaged, Replaced, Retired}, Destroyed, "cannot be marked as destroyed"}
	replace = action{[]Condition{OK, Lost, Damaged}, Replaced, "cannot be replaced"}
	keep    = action{[]Condition{Replaced}, OK, "cannot be kept as a copy"}
	regain  = action{[]Condition{Replaced}, Damaged, "cannot be kept as a copy"} // see KeepReplaced
	retire  = action{[]Condition{OK, Standby, Damaged, Replaced}, Retired, "cannot be retired"}
)

// move carries out an action on a tape.
func (t *Tx) move(a action, row *gen.Tape) error {
	before := Condition(row.Condition)
	if !slices.Contains(a.from, before) {
		is := "is " + string(before)
		switch before {
		case OK:
			is = "still counts"
		case Standby:
			is = "has not taken the place of the old tapes yet"
		}
		number := number(row)
		refused := fault.New(fault.Conflict, "%s %s, so it %s.", number, is, a.refused)
		refused.Details = map[string]any{"state": string(t.state(row))}
		return refused
	}
	if a.to == OK {
		if row.NoEndAt != nil && before == Damaged {
			return fault.New(fault.Conflict, "%s has no end of data after a power cut, so it %s, whatever a check has read.", number(row), a.refused)
		}
		if row.MovedBy != nil {
			return fault.New(fault.Conflict, "%s never took the place of the old tapes of its collection, so it %s.", number(row), a.refused)
		}
		if other := t.inPlaceOf(row); other != nil {
			return fault.New(fault.Conflict, "%s is already copy %d of %s.", number(other), row.Copy, t.name(t.volume(row.VolumeID)))
		}
		if row.NoEndAt != nil {
			a.to = Damaged // somebody has found it or keeps it, but it never counts again
		}
	}
	if a.to == Destroyed || a.to == Retired || a.to == Replaced {
		row.Replaces = nil // it will never take the place of another one
	}
	// Whatever has damaged the tape may have come after its last reading. Only a check that has
	// failed is how somebody has found out, so it still says what can be read.
	// One that was replaced meanwhile was damaged before that already.
	if a.to == Damaged && before != Replaced && (before != OK || row.SuspectAt == nil) {
		if err := catalog.In(t.ctx, t.q).ForgetReading(row.ID); err != nil {
			return err
		}
	}
	if before == Standby {
		// Nobody completes it any more, so it does not matter what it lacks.
		if err := catalog.In(t.ctx, t.q).DropMissing(row.ID); err != nil {
			return err
		}
		delete(t.lacks, row.ID)
	}
	if row.Condition, row.WasDamaged = string(a.to), 0; a.to == Replaced && before == Damaged {
		row.WasDamaged = 1 // see KeepReplaced
	}
	row.Version++ // who looks at a page from before must not change it again
	if err := t.save(row); err != nil {
		return err
	}
	if a.to == Destroyed {
		if err := t.dropMark(row); err != nil {
			return err
		}
	}
	if a.to != OK && a.to != Damaged {
		// Whoever has lost a tape or does not need it any more cannot do anything about what
		// its check has found, or about its missing end.
		if err := errors.Join(t.endProblem(number(row)), t.endNoEnd(number(row))); err != nil {
			return err
		}
	}
	if a.to == Damaged && row.NoEndAt != nil {
		if err := t.openNoEnd(row, problem.NoEndFacts{}); err != nil {
			return err
		}
	}
	if (before == OK) == (a.to == OK) {
		return nil
	}
	return catalog.In(t.ctx, t.q).SetReadable(row.ID, a.to == OK)
}

// endProblem closes the problem that a tape has failed its check, if it is open.
func (t *Tx) endProblem(number string) error { return t.endProblemOf(problem.TapeCheck, number) }

func (t *Tx) endProblemOf(kind problem.Kind, number string) error {
	p, err := problem.OfTape(t.ctx, t.q, kind, number)
	if err != nil || p == nil {
		return err
	}
	t.endedProblems = append(t.endedProblems, p.ID)
	return problem.Resolve(t.ctx, t.q, p.ID, "", t.now)
}

func (t *Tx) moveTape(a action, id string) error {
	row, err := t.tape(id)
	if err != nil {
		return err
	}
	return t.move(a, row)
}

// Lose marks a tape that nobody can find. Find undoes it, and everything is as it
// was.
func (t *Tx) Lose(id string) error { return t.moveTape(lose, id) }

// Find marks a lost tape as found. One without an end of data is damaged then.
func (t *Tx) Find(id string) error { return t.moveTape(find, id) }

// Damage marks a tape that cannot be read completely. None of its files count as
// archived then, also those that can still be read.
func (t *Tx) Damage(id string) error { return t.moveTape(damage, id) }

// Repair marks a damaged tape that could be read completely after all.
func (t *Tx) Repair(id string) error { return t.moveTape(repair, id) }

// Destroy marks a tape that does not exist any more. This is final.
func (t *Tx) Destroy(id string) error { return t.moveTape(destroy, id) }

// Retire marks a tape that nobody needs any more.
func (t *Tx) Retire(id string) error { return t.moveTape(retire, id) }

// Replace records that another tape has everything that a tape has. The other one
// can have several old tapes, also of other volumes of the collection.
func (t *Tx) Replace(id, by string) error {
	row, err := t.tape(id)
	if err != nil {
		return err
	}
	other, err := t.tape(by)
	if err != nil {
		return err
	}
	if other == row || Condition(other.Condition) != OK {
		return fault.New(fault.Conflict, "%s cannot take the place of %s.", by, id)
	}
	if t.volume(other.VolumeID).CollectionID != t.volume(row.VolumeID).CollectionID {
		return fault.New(fault.Conflict, "%s cannot take the place of %s, because it has another collection.", by, id)
	}
	before := *row
	// KeepReplaced needs to know whether the other one gets more files from now on.
	row.ReplacedBy, row.PartOf, row.PartAt = &other.ID, nil, other.WrittenAt
	if Condition(row.Condition) == Destroyed {
		return t.save(row) // it stays destroyed, but nobody misses it any more
	}
	if err := t.move(replace, row); err != nil {
		*row = before
		return err
	}
	return t.follow(row, other)
}

// Complete says that a tape has everything that it was made for. If it was made in
// place of another one, it takes that place now, except for one on Standby, which waits for
// TakePlace. Call it in the transaction that records the last files as read back.
func (t *Tx) Complete(number string) error {
	row, err := t.tape(number)
	if err != nil || row.Replaces == nil || Condition(row.Condition) == Standby {
		return err
	}
	old := t.row(row.Replaces)
	if err := t.Replace(id(old.Prefix, old.Number, old.Digits), number); err != nil {
		return err
	}
	row.Replaces = nil
	return t.save(row)
}

// Keep makes a replaced tape count again, as a copy of its volume. One without an end of data is damaged then.
func (t *Tx) Keep(id string, copy int) error {
	row, err := t.tape(id)
	if err != nil {
		return err
	}
	if copy < 1 || copy > 3 {
		return fmt.Errorf("library: there is no copy %d", copy)
	}
	before := *row
	row.Copy, row.ReplacedBy = int64(copy), nil
	if err := t.move(keep, row); err != nil {
		*row = before
		return err
	}
	return nil
}

// inPlaceOf returns the tape that has taken the place of one that does not count
// now, or nil.
func (t *Tx) inPlaceOf(row *gen.Tape) *gen.Tape {
	if row.PartOf != nil {
		return nil // an older copy is in nobody's way
	}
	if old := t.row(row.Replaces); old != nil { // it was lost before it was complete
		if other := t.row(old.ReplacedBy); other != nil {
			return other
		}
		return t.making(*row.VolumeID, row.Copy)
	}
	if other := t.current(*row.VolumeID, row.Copy); other != nil {
		return other
	}
	if other := t.making(*row.VolumeID, row.Copy); other != nil && other.Replaces == nil {
		return other
	}
	return nil
}

// counting returns a tape that counts or is on Standby, for a change that a job has made to it.
func (t *Tx) counting(id string) (*gen.Tape, error) {
	row, err := t.tape(id)
	if err == nil && !inUse(row) {
		return nil, fault.New(fault.Conflict, "%s is %s.", id, row.Condition)
	}
	return row, err
}

// Written records that files were added to a tape, and how much space is left.
func (t *Tx) Written(id string, usage tape.Usage) error {
	row, err := t.counting(id)
	if err != nil {
		return err
	}
	if row.FullAt != nil {
		return fault.New(fault.Conflict, "%s is full.", id)
	}
	row.WrittenAt, row.CapacityBytes, row.UsedBytes = new(t.now.Unix()), usage.Capacity, usage.Used()
	return t.save(row)
}

// Measured records how much room a tape has that was only formatted. Nothing counts on it yet.
func (t *Tx) Measured(id string, usage tape.Usage) error {
	row, err := t.counting(id)
	if err != nil {
		return err
	}
	row.CapacityBytes, row.UsedBytes = usage.Capacity, usage.Used()
	return t.save(row)
}

// Describes records how many bytes the description of a tape has, from ontape.Info.OwnBytes.
func (t *Tx) Describes(id string, bytes int64) error {
	row, err := t.tape(id)
	if err != nil {
		return err
	}
	return t.describes(row, bytes)
}

func (t *Tx) describes(row *gen.Tape, bytes int64) error {
	if row.OwnBytes != nil && *row.OwnBytes == bytes {
		return nil
	}
	row.OwnBytes = &bytes
	t.changed(row)
	return t.q.SetTapeOwnBytes(t.ctx, gen.SetTapeOwnBytesParams{OwnBytes: row.OwnBytes, ID: row.ID})
}

// Fill records that nothing more is added to a tape. A volume is closed when its
// first copy is full.
func (t *Tx) Fill(id string) error {
	row, err := t.counting(id)
	if err != nil || row.FullAt != nil {
		return err
	}
	row.FullAt = new(t.now.Unix())
	return t.save(row)
}

// AgreeToAdd records that the owner has agreed that jobs add to a tape although it has files that exist nowhere
// else, which a power cut could take away as a copy. The first time counts, and it is never taken back.
func (t *Tx) AgreeToAdd(id string) error {
	row, err := t.tape(id)
	if err != nil || row.AddingAgreedAt != nil {
		return err
	}
	row.AddingAgreedAt = new(t.now.Unix())
	t.changed(row)
	return t.q.SetTapeAddingAgreed(t.ctx, gen.SetTapeAddingAgreedParams{AddingAgreedAt: row.AddingAgreedAt, ID: row.ID})
}

// FillUnlisted is Fill for a tape that can have files of which the catalog does not know, whatever has
// become of it: nothing is written behind them. One that is lost or damaged can count again. One that does
// not exist or was replaced or retired gets no more files in any case.
func (t *Tx) FillUnlisted(id string) error {
	row, err := t.tape(id)
	if err != nil || row.FullAt != nil || !exists(row) {
		return err
	}
	row.FullAt = new(t.now.Unix())
	return t.save(row)
}

// Reopened carries out f, which records files on a full tape. Nothing else may add to one: this is
// for a tape that lacks some of what its volume has. It stays full.
func (t *Tx) Reopened(id string, f func() error) error {
	row, err := t.counting(id)
	if err != nil {
		return err
	}
	return t.reopened(row, f)
}

func (t *Tx) reopened(row *gen.Tape, f func() error) error {
	full := row.FullAt
	row.FullAt = nil
	if err := t.save(row); err != nil {
		return err
	}
	if err := f(); err != nil {
		return err
	}
	row.FullAt = full
	return t.save(row)
}

// Suspect records that a tape must be checked as a whole before anybody relies on it, because
// something is wrong that came after its last check. See Tape.Suspect.
func (t *Tx) Suspect(id string) error {
	row, err := t.counting(id)
	if err != nil {
		return err
	}
	return errors.Join(catalog.In(t.ctx, t.q).ForgetReading(row.ID), t.suspect(row))
}

func (t *Tx) suspect(row *gen.Tape) error {
	if row.SuspectAt != nil {
		return nil
	}
	row.SuspectAt = new(t.now.Unix())
	return t.save(row)
}

// Checked records that a whole tape was read back without an error. So it is not suspect any
// more.
func (t *Tx) Checked(id string) error {
	row, err := t.counting(id)
	if err != nil {
		return err
	}
	if m, marked := t.marks[row.ID]; marked && row.SuspectAt != nil && MarkState(m.State) == MarkPartly {
		// Nothing was written to the tape as long as nobody knew whether it is good.
		if err := t.setMark(row, MarkWaiting, "", ""); err != nil {
			return err
		}
	}
	row.CheckedAt, row.SuspectAt = new(t.now.Unix()), nil
	return t.save(row)
}

// CheckPassed records that a check of a whole tape has found nothing wrong, which ends the
// problem that an earlier one has found. A tape that was marked as damaged counts again, unless
// another one has taken its place; then counts is false, and it stays damaged. Copies that could
// not be made because of the tape are tried again.
//
// One to which a collection was moving when it was marked never counts, because it has not taken the
// place of the old tapes. The collection is moved again. One without an end of data never counts again either.
func (t *Tx) CheckPassed(id string) (counts bool, err error) {
	row, err := t.tape(id)
	if err != nil {
		return false, err
	}
	if Condition(row.Condition) == Damaged {
		if row.NoEndAt != nil || t.inPlaceOf(row) != nil || row.MovedBy != nil {
			return false, errors.Join(t.countUnreadable(row), t.endProblem(id))
		}
		if err := t.move(repair, row); err != nil {
			return false, err
		}
	}
	return true, errors.Join(t.Checked(id), t.countUnreadable(row), t.endProblem(id), t.q.DeleteFailedCopyHolds(t.ctx, *row.VolumeID))
}

// CheckFailed records that a check has found something on a tape that cannot be read. Nothing
// more is written to it, and it is suspect. What the check could not read must be stored in
// the same transaction; see catalog.Tx.Checked and ReadUpTo. A tape that does not count stays as it is.
func (t *Tx) CheckFailed(id string) error {
	row, err := t.tape(id)
	if err != nil {
		return err
	}
	if err := t.countUnreadable(row); err != nil || Condition(row.Condition) != OK {
		if row.NoEndAt != nil { // it never counts again, so nobody has to decide anything about it
			err = errors.Join(err, t.endProblem(id))
		}
		return err
	}
	return errors.Join(t.Fill(id), t.suspect(row))
}

// countUnreadable corrects what the snapshots on later tapes of a chain can still have from a tape, after
// a check of it.
func (t *Tx) countUnreadable(row *gen.Tape) error {
	if !t.isChain(t.volume(row.VolumeID)) {
		return nil
	}
	t.facts.loaded = false
	return catalog.In(t.ctx, t.q).CountUnreadable(row.ID)
}

func (t *Tx) state(row *gen.Tape) State {
	switch next := t.nextCheck(row); {
	case Condition(row.Condition) != OK:
		return State(row.Condition)
	case next != nil && !next.After(t.now):
		return StateCheckDue
	case row.FullAt != nil:
		return StateFull
	}
	return StateOpen
}

// nextCheck counts from the last check of the whole tape, or from its format.
// Files that were added later were read back too, but not the older ones.
func (t *Tx) nextCheck(row *gen.Tape) *time.Time {
	if row.VolumeUuid == nil || Condition(row.Condition) != OK {
		return nil
	}
	if row.SuspectAt != nil {
		return moment(row.SuspectAt) // at once
	}
	last := moment(row.CheckedAt)
	if last == nil {
		last = moment(row.FormattedAt)
	}
	return new(last.AddDate(0, t.settings.Checks.EveryMonths.Value, 0))
}

// checkFailed returns when the last check of a tape began, if it has failed and came after the
// last one that passed. The reading of the tape says when it began. It has failed if a file in
// front of the place up to which it has read cannot be read, or if the tape became suspect
// while it read: CheckFailed, as when only the description of the tape cannot be read. Nothing
// else makes a tape suspect without forgetting its reading first, except a keep or a giveWay;
// after a check that has passed, the comparison with CheckedAt leaves those out.
//
// A check that cannot read only the description of a tape that was suspect before it began is
// not told here, because nothing of that is stored but its problem.
func (t *Tx) checkFailed(row *gen.Tape) *time.Time {
	r, ok := t.readings[row.ID]
	if !ok {
		return nil
	}
	if checked := moment(row.CheckedAt); checked != nil && !r.At.After(*checked) {
		return nil // it has passed, or a later one has
	}
	if r.Unreadable || row.SuspectAt != nil && *row.SuspectAt >= r.At.Unix() {
		return &r.At
	}
	return nil // it reads now, or was stopped before it found anything
}

// exists says whether there can still be files on the cartridge that somebody
// needs.
func exists(row *gen.Tape) bool {
	return slices.Contains([]Condition{OK, Standby, Lost, Damaged}, Condition(row.Condition))
}

// inUse says whether a tape counts, or is on Standby and will.
func inUse(row *gen.Tape) bool {
	return Condition(row.Condition) == OK || Condition(row.Condition) == Standby
}

func isCopy(row *gen.Tape, volume, copy int64) bool {
	return row.VolumeID != nil && *row.VolumeID == volume && row.Copy == copy
}

// current returns the tape that counts as a copy of a volume, or nil.
func (t *Tx) current(volume, copy int64) *gen.Tape {
	for _, row := range t.tapes {
		if isCopy(row, volume, copy) && row.PartOf == nil && row.VolumeUuid != nil && Condition(row.Condition) == OK && row.Replaces == nil {
			return row
		}
	}
	return nil
}

// making returns the tape that is going to be a copy of a volume, or nil.
func (t *Tx) making(volume, copy int64) *gen.Tape {
	for _, row := range t.tapes {
		if isCopy(row, volume, copy) && row.PartOf == nil && inUse(row) && (row.VolumeUuid == nil || row.Replaces != nil || Condition(row.Condition) == Standby) {
			return row
		}
	}
	return nil
}

// missing returns the tape that was a copy of a volume until it was lost, damaged
// or destroyed, or nil. One that could still come back goes before a destroyed one.
func (t *Tx) missing(volume, copy int64) (found *gen.Tape) {
	for _, row := range t.tapes {
		if !isCopy(row, volume, copy) || row.ReplacedBy != nil || row.Replaces != nil || row.PartOf != nil {
			continue
		}
		switch Condition(row.Condition) {
		case Lost, Damaged:
			return row
		case Destroyed:
			if found == nil || row.ID > found.ID {
				found = row
			}
		}
	}
	return found
}

// collection is what the library needs to know about a collection.
type collection struct {
	ID              int64
	Slug, LabelName string
	Copies          int64
	Chains          bool // each copy has a chain of snapshots of its own; see chains.go
}

func (t *Tx) loadCollections() error {
	all, err := catalog.In(t.ctx, t.q).Collections()
	for _, c := range all {
		t.collections = append(t.collections, collection{c.ID, c.Slug, c.LabelName, int64(c.Copies), c.Kind == "snapshot"})
	}
	return err
}

func (t *Tx) collection(slug string) (collection, error) {
	for _, c := range t.collections {
		if c.Slug == slug {
			return c, nil
		}
	}
	return collection{}, fault.New(fault.NotFound, "There is no collection %s.", slug)
}

func (t *Tx) slug(collection int64) string {
	for _, c := range t.collections {
		if c.ID == collection {
			return c.Slug
		}
	}
	return ""
}

// ensureVolume returns a volume, and adds it if it is the next one. Every chain of snapshots
// counts its volumes by itself, so there the caller knows the next one.
func (t *Tx) ensureVolume(c collection, number int64) (gen.Volume, error) {
	if c.Chains && number != 0 {
		return t.volumeNumber(c, number)
	}
	used := map[int64]bool{}
	for _, v := range t.volumes {
		if v.CollectionID == c.ID {
			if v.Number == number {
				return v, nil
			}
			used[v.Number] = true
		}
	}
	// There can be a gap, when a job for Vol. 4 was cancelled and one for Vol. 5 was not.
	next := int64(1)
	for used[next] {
		next++
	}
	if number != 0 && number != next {
		return gen.Volume{}, fmt.Errorf("library: the next volume of %s is %d, not %d", c.Slug, next, number)
	}
	v, err := t.q.AddVolume(t.ctx, gen.AddVolumeParams{CollectionID: c.ID, Number: next})
	if err != nil {
		return gen.Volume{}, err
	}
	t.volumes = append(t.volumes, v)
	return v, nil
}

// volumesOf returns the volumes of a collection, or of all for 0. Call prepare first.
func (t *Tx) volumesOf(collection int64) []Volume {
	var all []Volume
	for _, v := range t.volumes {
		if collection == 0 || v.CollectionID == collection {
			all = append(all, t.volumeView(v))
		}
	}
	return all
}

func (t *Tx) volumeView(v gen.Volume) Volume {
	result := Volume{Collection: t.slug(v.CollectionID), Number: int(v.Number), Chains: t.isChain(v)}
	copies := int64(1)
	for _, c := range t.collections {
		if c.ID == v.CollectionID {
			copies = c.Copies
		}
	}
	formatted := false
	var first, last, replaced *gen.Tape
	for _, row := range t.tapes {
		if row.VolumeID == nil || *row.VolumeID != v.ID {
			continue
		}
		if row.VolumeUuid != nil {
			formatted, last = true, row
		}
		if row.Copy == 1 && Condition(row.Condition) == Replaced || row.PartOf != nil {
			replaced = row
		}
		if exists(row) && row.PartOf == nil {
			copies = max(copies, row.Copy)
		}
	}
	if result.Chains {
		copies = MaxCopies // and only those with a tape are there
		p := t.protects(v.ID)
		result.Broken = p.broken
		for _, h := range p.holders {
			row := h.row
			result.Holders = append(result.Holders, Copy{Number: int(row.Copy), Tape: number(row), Place: t.at(row), State: CopyWritten})
		}
	}
	for n := int64(1); n <= copies; n++ {
		one := Copy{Number: int(n), State: CopyPlanned}
		row := t.current(v.ID, n)
		switch {
		case row != nil:
			one.State = CopyWritten
			if first == nil {
				first = row
			}
		case t.making(v.ID, n) != nil:
			row, one.State = t.making(v.ID, n), CopyQueued
		case t.missing(v.ID, n) != nil:
			row, one.State = t.missing(v.ID, n), CopyLost
		}
		if row == nil && result.Chains {
			continue // no tape of this volume is ever made for it later
		}
		if row != nil {
			one.Tape, one.Place = number(row), t.at(row)
		}
		if one.State != CopyLost && row != nil && row.VolumeUuid != nil && !t.complete(row) {
			use := t.facts.inUse[one.Tape]
			one.Incomplete, one.Empty, one.Job, one.Works = true, row.WrittenAt == nil, use.Job, use.Works
		}
		result.Copies = append(result.Copies, one)
	}
	addOlder := func(rows ...*gen.Tape) {
		for _, row := range rows {
			one := Copy{Number: int(row.Copy), Tape: number(row), Place: t.at(row), State: CopyWritten, Incomplete: !t.complete(row)}
			result.Older = append(result.Older, OlderCopy{one, t.nameOf(row)})
		}
	}
	var left *gen.Tape
	if one := t.current(v.ID, 1); one != nil && !result.Chains {
		addOlder(t.older(one)...)
		result.OlderSets = t.olderSets(one)
		// So many copies need not be made.
		for range result.OlderSets {
			if last := len(result.Copies) - 1; last > 0 && result.Copies[last].State == CopyPlanned {
				result.Copies = result.Copies[:last]
			}
		}
	} else if left = t.left(v.ID); left != nil {
		first = nil // else it is a further copy that nobody has finished
		result.OnlyOlder = true
		addOlder(left)
		addOlder(t.oldBeside(left)...)
		// It was on the newer tape, also if that belongs to a later volume.
		if by := t.row(left.PartOf); by != nil && result.Copies[0].State == CopyPlanned && slices.Contains([]Condition{Lost, Damaged, Destroyed}, Condition(by.Condition)) {
			result.Copies[0] = Copy{Number: 1, Tape: number(by), Place: t.at(by), State: CopyLost}
		}
	} else if first != nil && !result.Chains {
		addOlder(t.oldBeside(first)...)
	}
	if first != nil && first.Chain != nil && *first.Chain != first.ID {
		result.Continues = number(t.row(first.Chain))
	}
	if len(result.Copies) == 0 { // every volume has one, whatever has become of its tape
		result.Copies = []Copy{{Number: 1, State: CopyPlanned}}
	}
	switch {
	case !formatted:
		result.State = VolumePlanned
		return result
	case t.current(v.ID, 1) == nil && t.missing(v.ID, 1) == nil && replaced != nil && first == nil && left == nil:
		result.State = VolumeReplaced
	case first == nil || first.FullAt != nil:
		result.State = VolumeClosed
	default:
		result.State = VolumeOpen
	}
	if first != nil {
		result.Row, result.Generation = first.ID, tape.Generation(first.Generation)
		if first.FirstVolume != nil {
			result.First = int(*first.FirstVolume)
		}
		result.Suspect, result.Leaving = first.SuspectAt != nil, first.Leaving == 1
	} else if first = last; left != nil {
		if first = left; left.FirstVolume != nil {
			result.First = int(*left.FirstVolume)
		}
	}
	result.Usage = tape.Usage{Capacity: first.CapacityBytes, Free: first.CapacityBytes - first.UsedBytes}
	return result
}
