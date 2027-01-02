package tape

import (
	"cmp"
	"context"
	"errors"
	"fmt"
)

// This file is for jobs, which must treat every tape that they find in a drive in the
// same way.

// Unfit says why no job may format a tape, in a sentence for the user. It is "" for a tape
// that is certainly blank and that the drive can write. What the drive does not know
// counts against the tape.
func Unfit(t *Tape, drive DriveInfo) string {
	refusal := Refusal(drive, t)
	switch {
	case refusal != "" && (t.Generation != 0 || t.Variant != Ordinary): // it says more than the next one
		return refusal
	case t.Cartridge == "":
		return "The chip in the cartridge cannot be read, so tapeshelf cannot tell this tape from others."
	case refusal != "":
		return refusal
	case t.Content == ContentUnknown:
		return "The drive cannot read this tape, so it may hold data."
	case t.Content != ContentBlank:
		return fmt.Sprintf("The tape “%s” is not blank.", t.KnownAs())
	case t.WriteProtected:
		return "The tape is write-protected. Slide the red tab on the cartridge back and insert it again."
	}
	return ""
}

// KnownAs returns what the user may recognise the tape by.
func (t *Tape) KnownAs() string { return cmp.Or(t.Volume.Name, t.Label, t.Cartridge) }

// KnownUUID returns the UUID by which the catalog knows the tape, or "". The volume need not be readable; see
// LabelUUID. So it is for naming a tape and for keeping off it, and never a reason to mount or to write.
func (t *Tape) KnownUUID() string { return cmp.Or(t.Volume.UUID, t.LabelUUID) }

// MediaID is MediaID for this tape.
func (t *Tape) MediaID() string { return MediaID(t.Generation, t.Variant) }

// Inside returns the tape in a drive, or nil. It waits for one that the drive is loading,
// as after a power cut, also if the drive has to calibrate a new one first. It does not pull in
// a tape that was ejected.
func Inside(ctx context.Context, d Drive) (*Tape, error) {
	status, err := d.Status(ctx)
	if err == nil && (status.State == StateMoving || status.State == StateCleaning) {
		if err := d.Load(ctx); err != nil && !errors.Is(err, ErrNoTape) {
			return nil, err
		}
		status, err = d.Status(ctx)
	}
	return status.Tape, err
}
