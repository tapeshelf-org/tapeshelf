package setup

import (
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// slot is what is in a drive, seen from somebody who needs a blank tape. Whatever is not
// certainly blank counts as a tape with data.
type slot int

const (
	slotEmpty      slot = iota
	slotMoving          // the drive loads, ejects or has not answered yet
	slotGone            // there is no drive
	slotBlank           // can be written
	slotProtected       // blank, but write-protected
	slotGeneration      // of a generation that the drive cannot write
	slotUnreadable      // nobody can say what is on it
	slotUsed            // has data
)

func inspect(d drives.Drive) slot {
	l := d.Loaded
	switch {
	case d.State == drives.StateGone:
		return slotGone
	case l == nil && d.State == drives.StateBusy:
		return slotMoving
	case l == nil:
		return slotEmpty
	}
	switch t := l.Cartridge; {
	case l.Tape != "" || t.Content == tape.ContentVolume || t.Content == tape.ContentOther:
		return slotUsed
	case t.Cartridge == "" || t.Generation == 0:
		return slotUnreadable
	case !d.Generation.Writes(t.Generation):
		return slotGeneration
	case t.Content != tape.ContentBlank:
		return slotUnreadable
	case t.WriteProtected:
		return slotProtected
	}
	return slotBlank
}
