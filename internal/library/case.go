package library

import (
	"context"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/label"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
)

// Case is what somebody wants to know who has scanned the code on the case of a tape.
type Case struct {
	Number string
	Kind   CaseKind
	// Tape is set for CaseTape and CaseReserved. The fields below are only for these.
	Tape     Tape
	Original string // of which the tape is a copy, or ""
	Files    int64  // on the tape
	// Belongs is where the tape should be, or "" if nobody has an opinion.
	Belongs string
	Reason  Reason
	// Keep is the place that the settings have for a copy like this one, whatever may still keep
	// the tape elsewhere. It is "" for a first copy, and if there is none.
	Keep    string
	Trip    *Trip // the one on which the tape is now
	Job     int64 // the unfinished job that needs the tape, or 0
	InDrive bool  // as far as anybody knows
	Places  []Place
}

// CaseKind says what the number on a case is.
type CaseKind string

const (
	CaseTape CaseKind = "tape"
	// CaseReserved is a number for which a job is going to write a tape.
	CaseReserved CaseKind = "reserved"
	// CasePrinted is a label that was printed in advance.
	CasePrinted CaseKind = "printed"
	// CaseUnused is a number that nothing will ever have, because a format has failed.
	CaseUnused  CaseKind = "unused"
	CaseUnknown CaseKind = "unknown"
)

// Case returns what is known about the number on a case. An unknown number is not an
// error, because the person with the case needs an answer too.
func (t *Tx) Case(of string) (Case, error) {
	result := Case{Number: of, Kind: CaseUnknown}
	if t.Printed(of, label.Case) || t.Printed(of, label.Insert) || t.Printed(of, label.Cartridge) {
		result.Kind = CasePrinted
	}
	var row *gen.Tape
	for _, r := range t.tapes {
		if number(r) == of {
			row = r
		}
	}
	switch {
	case row == nil:
		return result, nil
	case row.VolumeID == nil:
		result.Kind = CaseUnused
		return result, nil
	case row.VolumeUuid == nil:
		result.Kind = CaseReserved
	default:
		result.Kind = CaseTape
	}
	if err := t.prepare(); err != nil {
		return Case{}, err
	}
	result.Tape, result.Places, result.InDrive, result.Job = t.view(row), t.Places(), t.inDrive(row), t.facts.inUse[of].Job
	result.Belongs, result.Reason = t.belongs(row, t.now)
	if row.Copy > 1 {
		result.Keep = t.keptAt(row)
	}
	result.Original = t.Original(result.Tape)
	files, err := catalog.In(t.ctx, t.q).FilesOnTapes()
	if err != nil {
		return Case{}, err
	}
	result.Files = files[row.ID]
	if trip := t.travelling(row); trip != nil {
		result.Trip = new(t.viewTrip(trip, false))
	}
	return result, nil
}

// Case returns what is known about the number on a case.
func (l *Library) Case(ctx context.Context, number string) (Case, error) {
	return query(ctx, l, func(t *Tx) (Case, error) { return t.Case(number) })
}
