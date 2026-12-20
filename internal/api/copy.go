package api

import (
	"net/http"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection/copying"
)

// CopyPlan is what a job that copies a tape would do, in JSON.
type CopyPlan struct {
	Title         string  `json:"title"`
	Tape          string  `json:"tape"`
	Copy          int     `json:"copy"`
	Wanted        bool    `json:"wanted"`
	NewTape       string  `json:"new_tape"`
	Continues     bool    `json:"continues"`
	Place         string  `json:"place"`
	TwoDrives     bool    `json:"two_drives"`
	Files         int64   `json:"files"`
	Bytes         int64   `json:"bytes"`
	Staging       Staging `json:"staging"`
	ReadSeconds   int64   `json:"read_seconds"`
	WriteSeconds  int64   `json:"write_seconds"`
	VerifySeconds int64   `json:"verify_seconds"`
	BlankTapes    *int    `json:"blank_tapes"` // null if nobody has counted them
}

// Staging is the room that the files need on their way, in JSON.
type Staging struct {
	NeededBytes int64 `json:"needed_bytes"`
	FreeBytes   int64 `json:"free_bytes"`
}

func toCopyPlan(p *app.CopyPlan) CopyPlan {
	if p.Pair != nil {
		p.Needed = 0 // nothing goes through the folder
	}
	return CopyPlan{
		Title: p.Title, Tape: p.From.ID, Copy: p.Copy, Wanted: p.Wanted, NewTape: p.To, Continues: p.GoesOn, Place: p.Place, TwoDrives: p.Pair != nil,
		Files: p.Files, Bytes: p.Bytes, Staging: Staging{p.Needed, p.Free},
		ReadSeconds: int64(p.Read.Seconds()), WriteSeconds: int64(p.Write.Seconds()), VerifySeconds: int64(p.Verify.Seconds()), BlankTapes: p.Blank,
	}
}

func toDueCopy(c app.CopyDue) NotQueued {
	result := NotQueued{
		Kind: copying.Name, Collection: c.Collection, Tape: c.From.ID, Copy: &c.Copy, Reason: c.Reason, WaitingBytes: c.From.Usage.Used(), CanForce: c.CanQueue(),
	}
	if c.Job != 0 {
		result.Job = &c.Job
	}
	return result
}

func readCopy(r *http.Request) (copying.Request, error) {
	var body struct {
		Copy  int    `json:"copy"`
		Place string `json:"place"`
	}
	err := readBody(r, &body)
	return copying.Request{Tape: r.PathValue("id"), Copy: body.Copy, Place: body.Place}, err
}

func (a *API) copyTape(r *http.Request) (*response, error) {
	request, err := readCopy(r)
	if err != nil {
		return nil, err
	}
	return acceptedJob(a.app.CopyTape(r.Context(), request))
}

func (a *API) planCopy(r *http.Request) (*response, error) {
	request, err := readCopy(r)
	if err != nil {
		return nil, err
	}
	p, err := a.app.PlanCopy(r.Context(), request)
	if err != nil {
		return nil, err
	}
	return ok(toCopyPlan(p))
}
