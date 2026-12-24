package library

import (
	"fmt"

	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// The numbers come in blocks of hundred: 1 to 100 are for new tapes, 101 to 200 and
// 201 to 300 for their copies 2 and 3, then 301 to 400 for new tapes again, and so
// on. So a copy can always be its original + 100, whatever was written since, and
// a number says whether it is such a copy.
//
// Whatever is no "original + 100" gets the next number of the blocks for new tapes:
// the first one that was never used. That is so also with the scheme next_free, or
// changing the scheme later would make two tapes want the same number.

const (
	block  = 100
	blocks = 3 // originals, copies 2, copies 3
)

// forNew says whether a number is in a block for new tapes.
func forNew(number int64) bool { return (number-1)/block%blocks == 0 }

// characters is how much of a barcode is for the prefix and the number. The other
// two are for the generation.
const characters = 6

// id returns the number of a tape as it is on its label. A number that needs more
// digits gets them: T999 is followed by T1000.
func id(prefix string, number, digits int64) string {
	return fmt.Sprintf("%s%0*d", prefix, int(digits), number)
}

// barcode returns the eight characters on a label for a library, such as
// "T00007L5". Every tape of one generation and prefix has another one, because the
// number is filled up with zeros to the same length. So T007 and T0007 cannot both
// exist.
func barcode(prefix string, number int64, g tape.Generation, v tape.Variant) (string, error) {
	media := tape.MediaID(g, v)
	if media == "" {
		return "", fault.New(fault.Conflict, "The generation of the tape in the drive is not known, so it cannot get a barcode.")
	}
	return id(prefix, number, int64(characters-len(prefix))) + media, nil
}

// tapeNumber is a number with everything that its text needs.
type tapeNumber struct {
	prefix         string
	number, digits int64
}

func (l tapeNumber) String() string { return id(l.prefix, l.number, l.digits) }

// taken returns the row that has the number, or nil.
func (t *Tx) taken(prefix string, number int64) *gen.Tape {
	for _, row := range t.tapes {
		if row.Prefix == prefix && row.Number == number {
			return row
		}
	}
	return nil
}

// firstCopy returns the tape that is copy 1 of a volume or was it, or nil.
func (t *Tx) firstCopy(volume int64) *gen.Tape {
	if row := t.current(volume, 1); row != nil {
		return row
	}
	return t.missing(volume, 1)
}

// following returns the first number for a new tape from a number on that free
// accepts.
func (t *Tx) following(from int64, free func(*gen.Tape) bool) (tapeNumber, error) {
	s := t.settings.Numbering
	l := tapeNumber{s.Prefix.Value, from, int64(s.Digits.Value)}
	for !forNew(l.number) || !free(t.taken(l.prefix, l.number)) {
		l.number++
	}
	if len(l.String()) > characters {
		return tapeNumber{}, fault.New(fault.Conflict, "All numbers with the prefix %s are used. Choose another prefix in Settings.", l.prefix)
	}
	return l, nil
}

// choose returns the number for a new tape that will be a copy of a volume.
func (t *Tx) choose(volume, copy int64) (tapeNumber, error) {
	if copy > 1 && t.settings.Numbering.CopyScheme.Value == config.CopyPlus100 {
		original := t.firstCopy(volume)
		// The copy looks like its original, also when the settings have changed since.
		if original != nil && forNew(original.Number) {
			l := tapeNumber{original.Prefix, original.Number + block*(copy-1), original.Digits}
			if t.taken(l.prefix, l.number) == nil && len(l.String()) <= characters {
				return l, nil
			}
		}
	}
	return t.following(1, func(row *gen.Tape) bool { return row == nil })
}

// NextNumbers is the method of Library in this transaction.
func (t *Tx) NextNumbers(n int) ([]string, error) {
	var ids []string
	for from := int64(1); len(ids) < n; {
		l, err := t.unused(from)
		if err != nil {
			return nil, err
		}
		ids = append(ids, l.String())
		from = l.number + 1
	}
	return ids, nil
}

// unused returns the first number from a number on that no tape has begun to use.
func (t *Tx) unused(from int64) (tapeNumber, error) {
	l, err := t.following(from, func(row *gen.Tape) bool { return row == nil || row.BegunAt == nil })
	if err != nil {
		return tapeNumber{}, err
	}
	// A reserved number keeps the digits that it was promised with.
	if row := t.taken(l.prefix, l.number); row != nil {
		l.digits = row.Digits
	}
	return l, nil
}

// Target says what a new tape is for.
type Target struct {
	Collection string // slug
	Volume     int    // 0 begins the next one
	Copy       int
	// Instead allows that the copy is on a tape that still counts, as when tapes move
	// to a new generation. The old one counts until Complete. A lost, damaged or
	// destroyed tape needs no permission.
	Instead bool
	// Place is the id of the place where the copy belongs, or "" for the one in the settings of
	// the collection. The job that goes on with a tape cannot change it.
	Place string
	// Moves means that the tape is on Standby until TakePlace. From is the first volume that it
	// gets, if that is not only Volume, and otherwise 0.
	Moves bool
	From  int
}

// Preview returns the number that Reserve would give, for a dialog.
func (t *Tx) Preview(target Target) (string, error) {
	l, err := t.preview(target)
	if err != nil {
		return "", err
	}
	return l.String(), nil
}

func (t *Tx) preview(target Target) (tapeNumber, error) {
	c, err := t.collection(target.Collection)
	if err != nil {
		return tapeNumber{}, err
	}
	var volume int64
	for _, v := range t.volumes {
		if v.CollectionID == c.ID && v.Number == int64(target.Volume) {
			volume = v.ID
		}
	}
	return t.choose(volume, int64(target.Copy))
}

// Reserve promises a number to a job that needs a new tape. A job has one such
// number at a time, until Formatted. The same target again returns the same
// number, and another one gives the first number back.
//
// It is refused when the copy exists, or when another job is making it.
func (t *Tx) Reserve(job int64, target Target) (Tape, error) {
	if job <= 0 || target.Copy < 1 || target.Copy > 3 || target.Volume < 0 {
		return Tape{}, fmt.Errorf("library: job %d cannot reserve a tape for %+v", job, target)
	}
	c, err := t.collection(target.Collection)
	if err != nil {
		return Tape{}, err
	}
	if row := t.ofJob(job); row != nil {
		v := t.volume(row.VolumeID)
		if v.CollectionID == c.ID && (v.Number == int64(target.Volume) || target.Volume == 0) && row.Copy == int64(target.Copy) {
			return t.view(row), nil
		}
		if err := t.Release(job); err != nil {
			return Tape{}, err
		}
	}
	v, err := t.ensureVolume(c, int64(target.Volume))
	if err != nil {
		return Tape{}, err
	}
	copy := int64(target.Copy)
	if row := t.making(v.ID, copy); row != nil {
		return Tape{}, fault.New(fault.Conflict, "%s is already being made as copy %d of %s.", id(row.Prefix, row.Number, row.Digits), copy, t.name(v))
	}
	old := t.current(v.ID, copy)
	if old != nil && !target.Instead {
		return Tape{}, fault.New(fault.Conflict, "%s is already copy %d of %s.", id(old.Prefix, old.Number, old.Digits), copy, t.name(v))
	}
	if old == nil {
		old = t.missing(v.ID, copy)
	}
	m := target.moved(job)
	var replaces *int64
	switch first := t.firstCopy(v.ID); {
	case target.Moves: // TakePlace finds the old ones
	case old != nil:
		replaces, m.first = &old.ID, old.FirstVolume
	case first != nil:
		m.first = first.FirstVolume
	}
	l, err := t.choose(v.ID, copy)
	if err != nil {
		return Tape{}, err
	}
	keptAt := target.Place
	if keptAt == "" && old != nil {
		keptAt = old.KeptAt // the new tape belongs where the old one did
	} else if _, err := t.place(keptAt); keptAt != "" && err != nil {
		return Tape{}, notAPlace("place", keptAt)
	}
	return t.reserve(job, l, v.ID, copy, replaces, keptAt, m)
}

func (t *Tx) reserve(job int64, l tapeNumber, volume, copy int64, replaces *int64, keptAt string, m moved) (Tape, error) {
	row, err := t.q.ReserveTape(t.ctx, gen.ReserveTapeParams{
		Prefix: l.prefix, Number: l.number, Digits: l.digits, VolumeID: &volume, Copy: copy, JobID: &job, Replaces: replaces, KeptAt: keptAt,
		MovedBy: m.by, FirstVolume: m.first,
	})
	if err != nil {
		return Tape{}, err
	}
	t.tapes = append(t.tapes, standby(&row))
	t.changed(&row)
	return t.view(&row), nil
}

// ofJob returns the number that a job has and no tape yet, or nil.
func (t *Tx) ofJob(job int64) *gen.Tape {
	for _, row := range t.tapes {
		if row.JobID != nil && *row.JobID == job {
			return row
		}
	}
	return nil
}

// Begin takes the number of a job for good and returns it with its barcode. Commit
// it before the tape is formatted: otherwise a crash could leave a tape with a
// number that a later one gets too.
//
// When the format of a cartridge has failed, Begin returns the same number for it
// again. Another cartridge gets another number, because the first one may already
// bear this one.
func (t *Tx) Begin(job int64, loaded tape.Tape) (Tape, error) {
	row := t.ofJob(job)
	if row == nil {
		return Tape{}, fmt.Errorf("library: job %d has not reserved a tape", job)
	}
	if row.BegunAt != nil {
		if row.Cartridge != "" && row.Cartridge == loaded.Cartridge {
			return t.view(row), nil
		}
		volume, copy, replaces, keptAt, m := *row.VolumeID, row.Copy, row.Replaces, row.KeptAt, moved{row.MovedBy, row.FirstVolume}
		if err := t.giveUp(job); err != nil {
			return Tape{}, err
		}
		l, err := t.choose(volume, copy)
		if err != nil {
			return Tape{}, err
		}
		if _, err := t.reserve(job, l, volume, copy, replaces, keptAt, m); err != nil {
			return Tape{}, err
		}
		row = t.ofJob(job)
	}
	// Somebody has erased a tape that the catalog still counts on.
	if known := t.onCartridge(loaded.Cartridge); known != nil && exists(known) {
		number := id(known.Prefix, known.Number, known.Digits)
		return Tape{}, fault.New(fault.Conflict, "This cartridge is %s, and the catalog still counts on it. If it was erased, mark %s as destroyed first.", number, number)
	}
	code, err := barcode(row.Prefix, row.Number, loaded.Generation, loaded.Variant)
	if err != nil {
		return Tape{}, err
	}
	row.BegunAt, row.Cartridge, row.Generation, row.Barcode = new(t.now.Unix()), loaded.Cartridge, int64(loaded.Generation), &code
	err = t.q.BeginTape(t.ctx, gen.BeginTapeParams{
		ID: row.ID, BegunAt: row.BegunAt, Cartridge: row.Cartridge, Generation: row.Generation, Barcode: row.Barcode,
	})
	if err != nil {
		return Tape{}, err
	}
	return t.view(row), nil
}

// onCartridge returns the last tape on a cartridge, or nil.
func (t *Tx) onCartridge(serial string) (last *gen.Tape) {
	for _, row := range t.tapes {
		if serial != "" && row.Cartridge == serial && row.VolumeUuid != nil && (last == nil || row.ID > last.ID) {
			last = row
		}
	}
	return last
}

// Formatted makes a tape of the number that the job has begun. From now on it
// is in the library, and the job may reserve the next number. There is one blank tape less.
func (t *Tx) Formatted(job int64, volume tape.VolumeInfo, usage tape.Usage) (Tape, error) {
	return t.FormattedAfter(job, volume, usage, 0)
}

// FormattedAfter is Formatted for a tape that goes on with a chain of snapshots. first is the first tape
// of that chain, by its number in the catalog. 0 means that the tape begins a chain, if it is for snapshots.
func (t *Tx) FormattedAfter(job int64, volume tape.VolumeInfo, usage tape.Usage, first int64) (Tape, error) {
	row := t.ofJob(job)
	if row == nil || row.BegunAt == nil {
		return Tape{}, fmt.Errorf("library: job %d has not begun a tape", job)
	}
	if volume.UUID == "" || volume.Barcode != *row.Barcode {
		return Tape{}, fmt.Errorf("library: the volume %q with the barcode %q is not the tape %s", volume.UUID, volume.Barcode, *row.Barcode)
	}
	// What was on the cartridge before is gone.
	if known := t.onCartridge(row.Cartridge); known != nil && Condition(known.Condition) != Destroyed {
		if err := t.move(destroy, known); err != nil {
			return Tape{}, err
		}
	}
	row.Place = t.home()
	row.JobID, row.VolumeUuid, row.FormattedAt = nil, &volume.UUID, new(t.now.Unix())
	row.CapacityBytes, row.UsedBytes = usage.Capacity, usage.Used()
	p := gen.FormatTapeParams{
		ID: row.ID, VolumeUuid: row.VolumeUuid, FormattedAt: row.FormattedAt, CapacityBytes: row.CapacityBytes, UsedBytes: row.UsedBytes,
	}
	if first != 0 {
		p.Chain = &first
	}
	err := t.q.FormatTape(t.ctx, p)
	if err != nil {
		return Tape{}, err
	}
	t.changed(row)
	return t.view(row), t.takeBlank()
}

// Release gives up the number of a job that ends. If the tape was not begun, the
// next job can get the number. Call it whenever a job ends, also one that was
// removed from the queue. Tapes that the job has formatted stay.
func (t *Tx) Release(job int64) error {
	if t.ofJob(job) == nil {
		return nil
	}
	if err := t.giveUp(job); err != nil {
		return err
	}
	if err := t.q.DeleteVolumesWithoutTape(t.ctx); err != nil {
		return err
	}
	var err error
	t.volumes, err = t.q.ListVolumes(t.ctx)
	return err
}

func (t *Tx) giveUp(job int64) error {
	row := t.ofJob(job)
	t.changed(row)
	if row.BegunAt != nil {
		row.JobID, row.VolumeID, row.Replaces, row.MovedBy, row.FirstVolume, row.Condition = nil, nil, nil, nil, nil, string(OK)
		return t.q.GiveUpBegunTapes(t.ctx, &job)
	}
	for i := range t.tapes {
		if t.tapes[i] == row {
			t.tapes = append(t.tapes[:i], t.tapes[i+1:]...)
			break
		}
	}
	return t.q.FreeReservedTapes(t.ctx, &job)
}

// VolumeName returns the name of a volume, such as "PS5 Vol. 3", as a tape can store it. label is
// the name of its collection on labels.
func VolumeName(label string, number int) string {
	return tape.FitVolumeName(fmt.Sprintf("%s Vol. %d", label, number))
}

// VolumeNameOf is VolumeName for all volumes that the tape of one has.
func VolumeNameOf(label string, v Volume) string { return MergedName(label, v.First, v.Number) }

// MergedName is VolumeName for a tape that has several volumes, such as "PS5 Vol. 1–3".
func MergedName(label string, first, last int) string {
	if first == 0 || first == last {
		return VolumeName(label, last)
	}
	return tape.FitVolumeName(label + " Vol. " + numbers(first, last))
}

// nameOf is MergedName for a tape.
func (t *Tx) nameOf(row *gen.Tape) string {
	v := t.volume(row.VolumeID)
	if row.FirstVolume != nil {
		return MergedName(t.labelName(v), int(*row.FirstVolume), int(v.Number))
	}
	return VolumeName(t.labelName(v), int(v.Number))
}

// name is the name of a volume, with the others on its tape.
func (t *Tx) name(v gen.Volume) string {
	if row := t.current(v.ID, 1); row != nil {
		return t.nameOf(row)
	}
	return VolumeName(t.labelName(v), int(v.Number))
}

func (t *Tx) labelName(v gen.Volume) string {
	for _, c := range t.collections {
		if c.ID == v.CollectionID {
			return c.LabelName
		}
	}
	return ""
}
