package library

import (
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// This file is for the job that copies a tape.

// MaxCopies is how many copies a volume can have, the first one among them.
const MaxCopies = 3

// CopyHold says why no job is added by itself for a copy.
type CopyHold struct {
	Job    int64 // that did not make it. It can be gone
	Failed bool  // otherwise somebody has cancelled it
}

// CopyHolds returns the copies that are made only if somebody asks for them.
func (t *Tx) CopyHolds() (map[CopyOf]CopyHold, error) {
	rows, err := t.q.ListCopyHolds(t.ctx)
	if err != nil {
		return nil, err
	}
	holds := map[CopyOf]CopyHold{}
	for _, r := range rows {
		v := t.volume(&r.VolumeID)
		holds[CopyOf{t.slug(v.CollectionID), int(v.Number), int(r.Copy)}] = CopyHold{r.Job, r.Reason == holdFailed}
	}
	return holds, nil
}

const (
	holdFailed    = "failed"
	holdCancelled = "cancelled"
)

// CopyOf is one copy of a volume, which may not exist.
type CopyOf struct {
	Collection string // slug
	Volume     int
	Copy       int
}

// find returns the number of the volume in the table, or 0.
func (c CopyOf) find(t *Tx) int64 {
	for _, v := range t.volumes {
		if t.slug(v.CollectionID) == c.Collection && v.Number == int64(c.Volume) {
			return v.ID
		}
	}
	return 0
}

// HoldCopy remembers that a job has ended without the copy, so that no other one is added by
// itself. nil forgets that.
func (t *Tx) HoldCopy(c CopyOf, hold *CopyHold) error {
	volume := c.find(t)
	switch {
	case volume == 0:
		return nil // the collection is gone
	case hold == nil:
		return t.q.DeleteCopyHold(t.ctx, gen.DeleteCopyHoldParams{VolumeID: volume, Copy: int64(c.Copy)})
	}
	reason := holdCancelled
	if hold.Failed {
		reason = holdFailed
	}
	return t.q.SetCopyHold(t.ctx, gen.SetCopyHoldParams{VolumeID: volume, Copy: int64(c.Copy), Job: hold.Job, Reason: reason})
}

// Begun returns the tape that is going to be a copy and is not complete, or nil. Without a UUID it
// is only a number that a job has reserved. With one, a job writes it or has ended before it was
// done. Then the next job for the same copy goes on with it. If nobody can do that any more, the
// tape has to be marked as lost, damaged or destroyed first.
func (t *Tx) Begun(c CopyOf) (*Tape, error) {
	if err := t.prepare(); err != nil {
		return nil, err
	}
	volume := c.find(t)
	row := t.making(volume, int64(c.Copy))
	if row == nil {
		row = t.current(volume, int64(c.Copy))
	}
	if row == nil || t.complete(row) {
		return nil, nil
	}
	return new(t.view(row)), nil
}

// WithoutEnd returns the tape that was a copy until it lost its end of data, and that no other one is made in place
// of, or "".
func (t *Tx) WithoutEnd(c CopyOf) (string, error) {
	if err := t.prepare(); err != nil {
		return "", err
	}
	if row := t.missing(c.find(t), int64(c.Copy)); row != nil && row.NoEndAt != nil {
		return number(row), nil
	}
	return "", nil
}

// JobOf returns the job that needs a tape and has not ended, or 0.
func (t *Tx) JobOf(tape string) (int64, error) {
	err := t.prepare()
	return t.facts.inUse[tape].Job, err
}

// PlaceOfCopy returns the place in the settings of the collection for a copy, or "".
func (t *Tx) PlaceOfCopy(c CopyOf) (string, error) {
	of, err := t.collection(c.Collection)
	return t.placeOfCopy(of.ID, int64(c.Copy)), err
}

// PlaceOfTape returns the place where a copy belongs that a job makes or has begun, or "". Somebody
// can have chosen another one for it than the one in the settings.
func (t *Tx) PlaceOfTape(tape string) (string, error) {
	if err := t.prepare(); err != nil {
		return "", err
	}
	for _, row := range t.tapes {
		if row.VolumeID != nil && number(row) == tape {
			return t.keptAt(row), nil
		}
	}
	return "", nil
}

// HasPlace returns an error for the user unless there is a place with an id.
func (t *Tx) HasPlace(id string) error {
	if err := t.prepare(); err != nil {
		return err
	}
	if _, err := t.place(id); err != nil {
		return notAPlace("place", id)
	}
	return nil
}

// VolumeOf returns the volume of a tape, or a fault.NotFound.
func (t *Tx) VolumeOf(tape Tape) (Volume, error) {
	if err := t.prepare(); err != nil {
		return Volume{}, err
	}
	for _, v := range t.volumes {
		if t.slug(v.CollectionID) == tape.Collection && v.Number == int64(tape.Volume) {
			return t.volumeView(v), nil
		}
	}
	return Volume{}, fault.New(fault.NotFound, "There is no volume of %s.", tape.ID)
}
