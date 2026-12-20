package api

import (
	"cmp"
	"net/http"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
)

// RecoveryState says in JSON how far the recovery of the catalog from the tapes is.
type RecoveryState struct {
	Needed bool `json:"needed"`
	// Read is the newest copy of the catalog that was read, or null.
	Read    *CatalogCopy    `json:"read"`
	Found   *FoundCatalog   `json:"found"`
	Seen    []RecoveredTape `json:"tapes_seen"`
	Missing []RecoveredTape `json:"tapes_missing"`
	Job     *Job            `json:"job"`
	// Ready means that the catalog of the tapes is in use, so the setup can end.
	Ready bool `json:"ready"`
	// Match is how far the comparison with the NAS is. Matched, Waiting and NotFound are of use
	// when it is done.
	Match    app.MatchState `json:"match"`
	Matched  catalog.Amount `json:"matched"`
	Waiting  catalog.Amount `json:"waiting"`
	NotFound []string       `json:"folders_not_found"`
	Problem  string         `json:"problem"`
}

// CatalogCopy is a copy of the catalog on a tape, in JSON.
type CatalogCopy struct {
	Tape        string    `json:"tape"`
	Name        string    `json:"name"`
	WrittenAt   time.Time `json:"written_at"`
	Tapes       int       `json:"tapes"`
	Files       int64     `json:"files"`
	Collections int       `json:"collections"`
}

// FoundCatalog is the tape in the drive, in JSON.
type FoundCatalog struct {
	Kind      app.FoundKind `json:"kind"`
	Tape      string        `json:"tape"`
	Name      string        `json:"name"`
	Barcode   string        `json:"barcode"`
	WrittenAt *time.Time    `json:"written_at"`
}

// RecoveredTape is a tape that was read or that can have more than the catalog, in JSON.
type RecoveredTape struct {
	Tape      string             `json:"tape"`
	Name      string             `json:"name"`
	Place     string             `json:"place"`
	WrittenAt *time.Time         `json:"written_at"`
	State     app.RecoveredState `json:"state"`
}

func toRecoveryState(r app.CatalogRecovery) RecoveryState {
	s := RecoveryState{
		Needed: r.Needed, Problem: r.Problem, Seen: []RecoveredTape{}, Missing: []RecoveredTape{},
		Ready: r.Ready, Match: cmp.Or(r.Match, app.MatchWaits), Matched: r.Matched, Waiting: r.Waiting, NotFound: append([]string{}, r.NotFound...),
	}
	if c := r.Read; c != nil {
		s.Read = &CatalogCopy{Tape: c.Tape, Name: c.Name, WrittenAt: c.At, Tapes: c.Tapes, Files: c.Files, Collections: c.Collections}
	}
	if f := r.Found; f != nil {
		s.Found = &FoundCatalog{Kind: f.Kind, Tape: f.Tape, Name: f.Name, Barcode: f.Barcode, WrittenAt: f.WrittenAt}
	}
	if r.Job != nil {
		s.Job = new(toJob(*r.Job))
	}
	for _, t := range r.Tapes {
		one := RecoveredTape{Tape: t.ID, Name: t.Name, Place: t.Place, WrittenAt: t.WrittenAt, State: t.State}
		switch t.State {
		case app.RecoveredSource, app.RecoveredOlder:
			s.Seen = append(s.Seen, one)
		case app.RecoveredWanted, app.RecoveredSkipped, app.RecoveredDamaged:
			s.Missing = append(s.Missing, one)
		}
	}
	return s
}

func recoveryState(r app.CatalogRecovery, err error) (*response, error) {
	if err != nil {
		return nil, err
	}
	return ok(toRecoveryState(r))
}

func (a *API) getRecovery(r *http.Request) (*response, error) {
	return recoveryState(a.app.CatalogRecovery(r.Context()))
}

func (a *API) startCatalogRebuild(r *http.Request) (*response, error) {
	return acceptedJob(a.app.StartCatalogRebuild(r.Context()))
}

func (a *API) skipRecoveryTape(r *http.Request) (*response, error) {
	var body struct {
		Tape string `json:"tape"`
	}
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	return recoveryState(a.app.SkipRecoveryTape(r.Context(), body.Tape))
}

func (a *API) startFresh(r *http.Request) (*response, error) {
	var body struct {
		Confirm string `json:"confirm"`
	}
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	return recoveryState(a.app.StartFresh(r.Context(), body.Confirm))
}
