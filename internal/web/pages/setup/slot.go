package setup

import (
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
)

// slot is what is in a drive, seen from somebody who needs a blank tape. Whatever is not
// certainly blank counts as a tape with data.
type slot int

const (
	slotEmpty       slot = iota
	slotMoving           // the drive loads, ejects or has not answered yet
	slotCalibrating      // the drive measures a new tape, see tape.Status.Calibrating
	slotGone             // there is no drive
	slotBlank            // can be written
	slotProtected        // blank, but write-protected
	slotRefused          // of a kind that cannot be used, see tape.Refusal
	slotUnreadable       // nobody can say what is on it
	slotUsed             // has data
)

func inspect(d drives.Drive) slot {
	l := d.Loaded
	switch {
	case d.State == drives.StateGone:
		return slotGone
	case !d.Calibrating.IsZero():
		return slotCalibrating
	case l == nil && d.State == drives.StateBusy:
		return slotMoving
	case l == nil:
		return slotEmpty
	}
	switch t := l.Cartridge; {
	case l.Tape != "" || t.Content == tape.ContentVolume || t.Content == tape.ContentOther || t.LabelUUID != "":
		return slotUsed
	case d.Refusal() != "" && (t.Generation != 0 || t.Variant != tape.Ordinary):
		return slotRefused
	case t.Cartridge == "" || t.Generation == 0:
		return slotUnreadable
	case t.Content != tape.ContentBlank:
		return slotUnreadable
	case t.WriteProtected:
		return slotProtected
	}
	return slotBlank
}
