package library

import (
	"context"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// Upcoming says what the settings of the numbers mean for the tapes that come next.
type Upcoming struct {
	// Tape is the number of the next new tape. A job in the queue may have it already.
	Tape    string
	Barcode string // empty without a drive that writes
	// Copy is the number that the first missing copy would get, and CopyOf the volume,
	// such as "PS4 Vol. 2". Both are empty if no closed volume lacks a copy.
	Copy, CopyOf string
}

// Upcoming returns the next numbers. g is the generation of the tapes that are written
// now, or 0. The error is a fault.Conflict when all numbers are used.
func (l *Library) Upcoming(ctx context.Context, g tape.Generation) (u Upcoming, err error) {
	err = l.read(ctx, func(t *Tx) (err error) {
		u, err = t.upcoming(g)
		return err
	})
	return u, err
}

func (t *Tx) upcoming(g tape.Generation) (Upcoming, error) {
	next, err := t.unused(1)
	if err != nil {
		return Upcoming{}, err
	}
	u := Upcoming{Tape: next.String()}
	if g != 0 {
		if u.Barcode, err = barcode(next.prefix, next.number, g, tape.Ordinary); err != nil {
			return Upcoming{}, err
		}
	}
	for _, row := range t.volumes {
		v := t.volumeView(row)
		if v.State != VolumeClosed {
			continue
		}
		for _, one := range v.Copies {
			if one.State != CopyPlanned {
				continue
			}
			number, err := t.choose(row.ID, int64(one.Number))
			if err != nil {
				return Upcoming{}, err
			}
			u.Copy, u.CopyOf = number.String(), t.name(row)
			return u, nil
		}
	}
	return u, nil
}
