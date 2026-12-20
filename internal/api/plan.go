package api

import (
	"net/http"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
)

// Plan is the plan for the first archive in JSON.
type Plan struct {
	Order          []PlanRow `json:"order"`
	Later          []string  `json:"later"`
	Suggested      bool      `json:"suggested"`
	TapesNeeded    int       `json:"tapes_needed"`
	TapeGeneration *string   `json:"tape_generation"`
	BegunTapes     int       `json:"begun_tapes"`
	BlankTapes     int       `json:"blank_tapes"`
	TapesToBuy     int       `json:"tapes_to_buy"`
	TotalBytes     int64     `json:"total_bytes"`
	WriteSeconds   int64     `json:"write_seconds"`
	Version        string    `json:"version"`
}

// PlanRow is a collection of a Plan in JSON.
type PlanRow struct {
	Collection   string `json:"collection"`
	SizeBytes    int64  `json:"size_bytes"`
	FirstTape    int    `json:"first_tape"`
	LastTape     int    `json:"last_tape"`
	MissingBytes int64  `json:"missing_bytes"`
}

// BlankTapes is the number of blank tapes in JSON.
type BlankTapes struct {
	Count int `json:"count"`
}

func toPlan(p app.FirstPlan) Plan {
	result := Plan{
		Order: []PlanRow{}, Later: each(p.Later, func(r app.FirstPlanRow) string { return r.Collection }), Suggested: p.Suggested,
		TapesNeeded: p.Needed(), BegunTapes: p.Begun, BlankTapes: p.Blank, TapesToBuy: p.ToBuy(),
		TotalBytes: p.Bytes(), WriteSeconds: int64(p.Time().Seconds()), Version: p.Version,
	}
	if p.Generation != 0 {
		result.TapeGeneration = new(p.Generation.String())
	}
	for i, r := range p.Order {
		first, last := p.Tapes(i)
		result.Order = append(result.Order, PlanRow{Collection: r.Collection, SizeBytes: r.Bytes, FirstTape: first, LastTape: last, MissingBytes: r.Missing})
	}
	return result
}

func firstPlan(p app.FirstPlan, err error) (*response, error) {
	if err != nil {
		return nil, err
	}
	return ok(toPlan(p))
}

func (a *API) getPlan(r *http.Request) (*response, error) {
	return firstPlan(a.app.FirstPlan(r.Context()))
}

func (a *API) changePlan(r *http.Request) (*response, error) {
	var body struct {
		Version string    `json:"version"`
		Order   *[]string `json:"order"`
		Later   *[]string `json:"later"`
	}
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	// A collection that somebody has forgotten must not be kept for later by itself.
	switch {
	case body.Order == nil:
		return nil, fault.Invalid("order", "is required.")
	case body.Later == nil:
		return nil, fault.Invalid("later", "is required. It can be empty.")
	}
	return firstPlan(a.app.ChangePlan(r.Context(), body.Version, *body.Order, body.Later))
}

func (a *API) resetPlan(r *http.Request) (*response, error) {
	return firstPlan(a.app.ResetPlan(r.Context()))
}

func (a *API) hideChecklist(r *http.Request) (*response, error) {
	if err := a.app.HideChecklist(r.Context()); err != nil {
		return nil, err
	}
	return done()
}

func (a *API) getBlankTapes(r *http.Request) (*response, error) {
	n, err := a.app.BlankTapes(r.Context())
	if err != nil {
		return nil, err
	}
	return ok(BlankTapes{n})
}

func (a *API) setBlankTapes(r *http.Request) (*response, error) {
	var body struct {
		Count *int `json:"count"`
	}
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	if body.Count == nil {
		return nil, fault.Invalid("count", "is required.")
	}
	n, err := a.app.SetBlankTapes(r.Context(), *body.Count)
	if err != nil {
		return nil, err
	}
	return ok(BlankTapes{n})
}
