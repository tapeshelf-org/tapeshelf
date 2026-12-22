package library

import (
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// This file is for the recovery of the catalog: it takes over what a tape says about itself.

// ErrNotOurs means that a tape cannot be one of this library: another tape has its number, its
// volume belongs to something else, or what it says contradicts itself.
var ErrNotOurs = errors.New("the tape is from another library")

// Described is what a tape says about itself.
type Described struct {
	ID                     string // its number, such as "T007"
	Barcode                string
	Generation             tape.Generation
	Cartridge              string // "" if the drive cannot say it
	UUID                   string // of the volume that is really on the tape
	Collection             string // slug
	Volume, Copy           int
	FirstVolume            int  // see Tape.FirstVolume
	Incomplete             bool // files were still moving to it from older tapes
	Partly                 bool // the description is damaged, so more was on it than it says
	Full                   bool
	FormattedAt, WrittenAt time.Time
	Usage                  tape.Usage // zero if nobody knows
	OwnBytes               int64      // of the description itself; see Tape.OwnBytes
}

// Describe returns the tape with this description, and adds it if the registry does not have
// it. Then files can be added to it, until CloseDescribed, also if it was full. The error is ErrNotOurs
// if it does not fit to what the registry has. The order of the tapes does not matter, with one
// exception that is below.
func (t *Tx) Describe(d Described) (Tape, error) {
	if row := t.byUUID(d.UUID); row != nil {
		v := t.volume(row.VolumeID)
		if id(row.Prefix, row.Number, row.Digits) != d.ID || t.slug(v.CollectionID) != d.Collection || v.Number != int64(d.Volume) {
			return Tape{}, ErrNotOurs
		}
		if row.FullAt != nil && inUse(row) {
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
	var replaces *int64
	var m moved
	if several := d.FirstVolume > 0 && d.FirstVolume < d.Volume; several || d.Incomplete {
		// It takes the place of everything between, and not only of one tape. CloseDescribed does it.
		if m.by = new(int64(noJob)); several {
			m.first = new(int64(d.FirstVolume))
		}
	} else if old != nil {
		replaces = &old.ID
	}
	// A tape on Standby and the old one that it is going to replace are there together. The tapes may
	// come in any order, except here: each copy of a volume has one tape on Standby at most, so the tape
	// of a move that was not done has to come after those of the moves before it. internal/recovery adds
	// the oldest first.
	if other := t.making(volume.ID, int64(d.Copy)); other != nil && (Condition(other.Condition) == Standby) == (m.by != nil) {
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
	})
	if err != nil {
		return Tape{}, err
	}
	t.changed(row)
	return t.view(row), nil
}

// noJob stands for the job that has formatted a tape of which only the tape itself says
// something. No job has this number.
const noJob = -1

// CloseDescribed records what a tape says about its end, when the catalog has all its files: when it was
// written the last time, how much is on it, and whether it is full. A tape that was made in the
// place of another one takes that place now.
//
// The copy of the catalog on a tape is older than that, because it was made before the job was
// done that has written it.
func (t *Tx) CloseDescribed(d Described) error {
	row := t.byUUID(d.UUID)
	if row == nil {
		return fault.New(fault.NotFound, "There is no tape with the volume %s.", d.UUID)
	}
	if !inUse(row) {
		return nil // it was lost or replaced later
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
	t.recovering = true
	if err := t.prepare(); err != nil {
		return err
	}
	number := id(row.Prefix, row.Number, row.Digits)
	by := t.coveredBy(row)
	giveWay := func() error {
		row.Replaces = nil // Describe has seen only that the place is taken
		complete := map[int64]bool{row.ID: t.complete(row)}
		if row.Copy == 1 {
			return t.settle(by, []*gen.Tape{row}, nil, complete, false)
		}
		return t.settle(by, nil, []*gen.Tape{row}, complete, false)
	}
	if Condition(row.Condition) == Standby {
		if d.Incomplete || d.Partly && slices.ContainsFunc(first(t.covered(row)), func(old *gen.Tape) bool { return Condition(old.Condition) == OK }) {
			return nil // the old tapes are the ones that count
		}
		if by != nil {
			// The tape of a later move was described first, and has taken the place of this one and of
			// its old tapes already. This one takes the place of nothing then, and gives way at once.
			return t.inPlace(row, giveWay)
		}
		// Everything on it was read back before it has said that it is complete, so nothing is missing
		// for it to take its place. The job that would have asked is gone with the catalog.
		return t.TakePlace(number, false)
	}
	if by != nil && row.PartOf == nil {
		return giveWay()
	}
	return t.Complete(number)
}

func first(firsts, _ []*gen.Tape) []*gen.Tape { return firsts }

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
