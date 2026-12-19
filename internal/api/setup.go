package api

import (
	"net/http"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/setup"
)

// SetupState is how far the setup is in JSON.
type SetupState struct {
	Step      *setup.Step `json:"step"`
	Done      bool        `json:"done"`
	Checklist *Checklist  `json:"checklist"`
}

// Checklist is the list of the first day in JSON.
type Checklist struct {
	Hidden bool    `json:"hidden"`
	Items  []Check `json:"items"`
}

// Check is a line of a Checklist in JSON.
type Check struct {
	ID   app.CheckID `json:"id"`
	Done bool        `json:"done"`
}

func toSetupState(s app.SetupState) SetupState {
	result := SetupState{Done: s.Done}
	if s.Step != "" {
		result.Step = &s.Step
	}
	if c := s.Checklist; c != nil {
		result.Checklist = &Checklist{c.Hidden, each(c.Items, func(one app.Check) Check { return Check(one) })}
	}
	return result
}

func (a *API) getSetup(r *http.Request) (*response, error) {
	s, err := a.app.SetupState(r.Context())
	if err != nil {
		return nil, err
	}
	return ok(toSetupState(s))
}

func (a *API) completeSetup(r *http.Request) (*response, error) {
	var body struct {
		StartFirstTape *bool  `json:"start_first_tape"`
		Collection     string `json:"collection"`
	}
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	switch {
	case body.StartFirstTape == nil:
		return nil, fault.Invalid("start_first_tape", "is required. It is true or false.")
	case body.Collection != "" && !*body.StartFirstTape:
		return nil, fault.Invalid("collection", "is only for start_first_tape.")
	}
	j, err := a.app.CompleteSetup(r.Context(), *body.StartFirstTape, body.Collection)
	if err != nil {
		return nil, err
	}
	answer := struct {
		Job *Job `json:"job"`
	}{}
	if j != nil {
		answer.Job = new(toJob(*j))
	}
	return ok(answer)
}
