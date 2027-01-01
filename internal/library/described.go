package library

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// This file is for the recovery of the catalog: it takes over what a tape says about itself.

// ErrNotOurs means that a tape cannot be added to this library: another tape has its number, its
// volume belongs to something else, or what it says contradicts itself. That does not prove that another
// tapeshelf has written it.
var ErrNotOurs = errors.New("the tape does not fit to this library")

// Described is what a tape says about itself.
type Described struct {
	ID           string // its number, such as "T007"
	Barcode      string
	Generation   tape.Generation
	Cartridge    string // "" if the drive cannot say it
	UUID         string // of the volume that is really on the tape
	Collection   string // slug
	Volume, Copy int
	// Before are the volumes of the tapes before it in its chain of snapshots, by UUID, the first one first.
	Before                 []string
	FirstVolume            int  // see Tape.FirstVolume
	Incomplete             bool // files were still moving to it from older tapes
	Full                   bool
	FormattedAt, WrittenAt time.Time
	Usage                  tape.Usage // zero if nobody knows
	OwnBytes               int64      // of the description itself; see Tape.OwnBytes
	// NoEnd means that the tape has no end of data. It is Damaged from the beginning then, and nothing on it
	// ever counts, so no other tape gives way to it.
	NoEnd bool
}

// Describe returns the tape with this description, and adds it if the registry does not have
// it. Then files can be added to it, until CloseDescribed, also if it was full. The error is ErrNotOurs
// if it does not fit to what the registry has. The order of the tapes does not matter.
func (t *Tx) Describe(d Described) (Tape, error) {
	if row := t.byUUID(d.UUID); row != nil {
		v := t.volume(row.VolumeID)
		if number(row) != d.ID || t.slug(v.CollectionID) != d.Collection || v.Number != int64(d.Volume) {
			return Tape{}, ErrNotOurs
		}
		if d.NoEnd {
			if err := t.describedNoEnd(row); err != nil {
				return Tape{}, err
			}
		}
		if row.FullAt != nil && (inUse(row) || damagedNoEnd(row)) {
			row.FullAt = nil
			if err := t.save(row); err != nil {
				return Tape{}, err
			}
		}
		return t.view(row), nil
	}
	c, err := t.collection(d.Collection)
	if err != nil {
		return Tape{}, err
	}
	l, ok := numberOf(d.ID, d.Barcode)
	if !ok || t.taken(l.prefix, l.number) != nil || d.UUID == "" || d.Volume < 1 || d.Copy < 1 || d.Copy > MaxCopies {
		return Tape{}, ErrNotOurs
	}
	volume, err := t.volumeNumber(c, int64(d.Volume))
	if err != nil {
		return Tape{}, err
	}
	// The cartridge was formatted again since, so what was on it is gone.
	if known := t.onCartridge(d.Cartridge); known != nil && exists(known) {
		if err := t.move(destroy, known); err != nil {
			return Tape{}, err
		}
	}
	old := t.current(volume.ID, int64(d.Copy))
	if old == nil {
		old = t.missing(volume.ID, int64(d.Copy))
	}
	// Until CloseDescribed, somebody else can have its place, whichever of them is newer.
	var replaces *int64
	var m moved
	if d.FirstVolume > 0 && d.FirstVolume < d.Volume {
		m.first = new(int64(d.FirstVolume))
	}
	if d.Incomplete {
		m.by = new(int64(noJob))
	} else if old != nil {
		replaces = &old.ID
	}
	// A tape on Standby and one that is made in the place of another are there together, but no two of a kind.
	if slices.ContainsFunc(t.tapes, func(other *gen.Tape) bool {
		standby := Condition(other.Condition) == Standby
		return isCopy(other, volume.ID, int64(d.Copy)) && standby == d.Incomplete && (standby || Condition(other.Condition) == OK && other.PartOf == nil && (other.VolumeUuid == nil || other.Replaces != nil))
	}) {
		return Tape{}, ErrNotOurs
	}
	if _, err := t.reserve(noJob, l, volume.ID, int64(d.Copy), replaces, "", m); err != nil {
		return Tape{}, err
	}
	row := t.ofJob(noJob)
	row.BegunAt, row.Cartridge, row.Generation, row.Barcode = new(d.FormattedAt.Unix()), d.Cartridge, int64(d.Generation), &d.Barcode
	err = t.q.BeginTape(t.ctx, gen.BeginTapeParams{
		ID: row.ID, BegunAt: row.BegunAt, Cartridge: row.Cartridge, Generation: row.Generation, Barcode: row.Barcode,
	})
	if err != nil {
		return Tape{}, err
	}
	row.Place, row.JobID, row.VolumeUuid, row.FormattedAt = t.home(), nil, &d.UUID, new(d.FormattedAt.Unix())
	row.CapacityBytes, row.UsedBytes = d.Usage.Capacity, d.Usage.Used()
	err = t.q.FormatTape(t.ctx, gen.FormatTapeParams{
		ID: row.ID, VolumeUuid: row.VolumeUuid, FormattedAt: row.FormattedAt, CapacityBytes: row.CapacityBytes, UsedBytes: row.UsedBytes,
		Chain: t.chainAfter(row, d.Before),
	})
	if err != nil {
		return Tape{}, err
	}
	t.changed(row)
	if d.NoEnd {
		if err := t.describedNoEnd(row); err != nil {
			return Tape{}, err
		}
	}
	return t.view(row), nil
}

// RecoveredNoEnd records that a tape has no end of data, of which a recovery has read the description but does
// not add it, because the catalog knows the tape already. It does nothing for a volume that no tape has.
func (t *Tx) RecoveredNoEnd(uuid string) error {
	if row := t.byUUID(uuid); row != nil {
		return t.describedNoEnd(row)
	}
	return nil
}

// describedNoEnd is noEnd for a tape of which a recovery has read what it says about itself. One that is in use
// is always Damaged then, and never Retired: what the catalog knows comes from before the tape was written the
// last time, or is not complete yet, so it cannot say that nothing on the tape has ever counted.
func (t *Tx) describedNoEnd(row *gen.Tape) error {
	if inUse(row) {
		row.Replaces = nil
		if err := t.move(damage, row); err != nil {
			return err
		}
		if row.MovedBy != nil { // only now, because another tape can have its place
			row.MovedBy = nil
			if err := t.q.SetTapeInPlace(t.ctx, gen.SetTapeInPlaceParams{ID: row.ID}); err != nil {
				return err
			}
		}
	}
	if row.NoEndAt != nil {
		return nil
	}
	row.NoEndAt = new(t.now.Unix())
	row.Version++
	return errors.Join(t.q.SetTapeNoEnd(t.ctx, gen.SetTapeNoEndParams{NoEndAt: row.NoEndAt, ID: row.ID}), t.save(row))
}

// damagedNoEnd says whether a recovery adds files to a tape although it does not count.
func damagedNoEnd(row *gen.Tape) bool {
	return Condition(row.Condition) == Damaged && row.NoEndAt != nil
}

// chainAfter returns the chain of snapshots with which a tape goes on, by what the tape says about those before
// it. It is nil if the registry has none of them that could be one, and then the tape begins a chain. So the
// oldest tape has to be added first.
func (t *Tx) chainAfter(row *gen.Tape, before []string) *int64 {
	own := t.volume(row.VolumeID)
	for _, uuid := range slices.Backward(before) {
		one := t.byUUID(uuid)
		if one == nil || one.Chain == nil || one.Copy != row.Copy {
			continue
		}
		if v := t.volume(one.VolumeID); v.CollectionID == own.CollectionID && v.Number < own.Number {
			return one.Chain
		}
	}
	return nil
}

// noJob stands for the job that has formatted a tape of which only the tape itself says
// something. No job has this number.
const noJob = -1

// NumberKeptFor returns the job that has a number for a tape to which it has written nothing yet, or 0. The number is
// free again when the job is cancelled. A tape that Describe refuses because of it is no wrong one.
func (l *Library) NumberKeptFor(ctx context.Context, number string) (job int64, err error) {
	err = l.read(ctx, func(t *Tx) error {
		for _, row := range t.tapes {
			if row.JobID != nil && row.BegunAt == nil && id(row.Prefix, row.Number, row.Digits) == number {
				job = *row.JobID
			}
		}
		return nil
	})
	return job, err
}

// CloseDescribed records what a tape says about its end, when the catalog has all its files: when it was
// written the last time, how much is on it, and whether it is full. Then it decides what the tape is, and
// the others with its volumes; see recovered.go. If a part of its list is missing, recovery_tapes must have
// it by then.
//
// The copy of the catalog on a tape is older than that, because it was made before the job was
// done that has written it.
func (t *Tx) CloseDescribed(d Described) error {
	row := t.byUUID(d.UUID)
	if row == nil {
		return fault.New(fault.NotFound, "There is no tape with the volume %s.", d.UUID)
	}
	if d.NoEnd {
		if err := t.describedNoEnd(row); err != nil {
			return err
		}
	}
	if !inUse(row) && !damagedNoEnd(row) { // it was lost or replaced later
		if d.Full {
			return t.FillUnlisted(d.ID)
		}
		return nil
	}
	written := d.WrittenAt.Unix()
	row.WrittenAt = &written
	if d.Usage.Capacity > 0 {
		row.CapacityBytes, row.UsedBytes = d.Usage.Capacity, d.Usage.Used()
	}
	if d.Full && row.FullAt == nil {
		row.FullAt = &written
	}
	if err := errors.Join(t.save(row), t.describes(row, d.OwnBytes)); err != nil {
		return err
	}
	if d.Incomplete && Condition(row.Condition) == Standby {
		return nil // the old tapes are the ones that count
	}
	if t.isChain(t.volume(row.VolumeID)) { // it has snapshots of its own, and no tape has several volumes
		if err := t.closeEarlier(row); err != nil {
			return err
		}
		if damagedNoEnd(row) {
			return nil // it takes nobody's place
		}
		return t.Complete(number(row))
	}
	return t.settleDescribed(row)
}

// closeEarlier closes the tapes of a chain before its last one. A chain only grows at its end, but what these
// tapes say about themselves can be from before they were full.
func (t *Tx) closeEarlier(of *gen.Tape) error {
	if of.Chain == nil {
		return nil
	}
	number := func(row *gen.Tape) int64 { return t.volume(row.VolumeID).Number }
	last := int64(0)
	for _, row := range t.tapes {
		if row.Chain != nil && *row.Chain == *of.Chain {
			last = max(last, number(row))
		}
	}
	for _, row := range t.tapes {
		if row.Chain == nil || *row.Chain != *of.Chain || number(row) == last || row.FullAt != nil || !inUse(row) {
			continue
		}
		if row.FullAt = row.WrittenAt; row.FullAt == nil {
			row.FullAt = new(t.now.Unix())
		}
		if err := t.save(row); err != nil {
			return err
		}
	}
	return nil
}

func (t *Tx) byUUID(uuid string) *gen.Tape {
	for _, row := range t.tapes {
		if uuid != "" && row.VolumeUuid != nil && *row.VolumeUuid == uuid {
			return row
		}
	}
	return nil
}

// volumeNumber is ensureVolume for a volume that exists, whatever comes before it.
func (t *Tx) volumeNumber(c collection, number int64) (gen.Volume, error) {
	for _, v := range t.volumes {
		if v.CollectionID == c.ID && v.Number == number {
			return v, nil
		}
	}
	v, err := t.q.AddVolume(t.ctx, gen.AddVolumeParams{CollectionID: c.ID, Number: number})
	if err == nil {
		t.volumes = append(t.volumes, v)
	}
	return v, err
}

// ValidLabel says whether a tape could have this number and this barcode.
func ValidLabel(number, barcode string) bool {
	_, ok := numberOf(number, barcode)
	return ok
}

// numberOf reads a number from a label, and compares it with the barcode, which says where the
// prefix ends.
func numberOf(text, code string) (tapeNumber, bool) {
	for length := 1; length <= 2 && length < len(text); length++ {
		prefix, digits := text[:length], text[length:]
		if last := prefix[length-1]; last < 'A' || last > 'Z' {
			break
		}
		number := int64(0)
		for _, c := range []byte(digits) {
			if c < '0' || c > '9' {
				number = -1
				break
			}
			number = number*10 + int64(c-'0')
		}
		l := tapeNumber{prefix, number, int64(len(digits))}
		if number > 0 && len(text) <= characters && l.String() == text && len(code) == characters+2 &&
			code[:characters] == id(prefix, number, int64(characters-length)) {
			return l, true
		}
	}
	return tapeNumber{}, false
}

// OwnVolume says whether a tape has a volume with the kind of name and barcode that tapeshelf
// gives to its tapes, of whatever library. That is no proof.
func OwnVolume(t *tape.Tape) bool {
	code, media := t.Volume.Barcode, t.MediaID()
	if t.Content != tape.ContentVolume || len(code) != characters+2 || media == "" || code[characters:] != media {
		return false
	}
	digits := strings.TrimLeft(code[:characters], "ABCDEFGHIJKLMNOPQRSTUVWXYZ")
	_, number, found := strings.Cut(t.Volume.Name, " Vol. ")
	if first, last, several := strings.Cut(number, "–"); several && first != "" && last != "" { // see MergedName
		number = first + last
	}
	return found && number != "" && strings.Trim(number, "0123456789") == "" &&
		len(digits) >= characters-2 && len(digits) < characters && strings.Trim(digits, "0123456789") == ""
}
