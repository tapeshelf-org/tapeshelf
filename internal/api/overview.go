package api

import (
	"net/http"
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
)

// Overview is the state of the library in JSON. It has no list of jobs, because GET /jobs is
// that.
type Overview struct {
	FirstDay      bool            `json:"first_day"`
	Collections   int             `json:"collections"`
	OnTape        OverviewOnTape  `json:"on_tape"`
	Waiting       Waiting         `json:"waiting"`
	LaterBytes    int64           `json:"later_bytes"`
	NotScanned    int             `json:"collections_not_scanned"`
	OneCopy       OneCopy         `json:"one_copy"`
	OnePlace      OnePlace        `json:"one_place"`
	BlankTapes    OverviewBlank   `json:"blank_tapes"`
	MissingCopies []MissingCopy   `json:"missing_copies"`
	TapeChanges   []TapeChange    `json:"tape_changes"`
	Undecided     OverviewFolders `json:"not_in_collection"`
}

// OverviewOnTape is what the tapes have that count.
type OverviewOnTape struct {
	Bytes   int64 `json:"bytes"`
	Volumes int   `json:"volumes"`
	Copies  int   `json:"copies"`
}

// Waiting is what is going on tape.
type Waiting struct {
	Bytes       int64 `json:"bytes"`
	Collections int   `json:"collections"`
	Volumes     int   `json:"volumes"`
}

// OneCopy counts the volumes with a single tape.
type OneCopy struct {
	Volumes int `json:"volumes"`
	TooFew  int `json:"too_few"`
}

// OnePlace is what has every copy in one place.
type OnePlace struct {
	Volumes int   `json:"volumes"`
	Bytes   int64 `json:"bytes"`
}

// OverviewBlank says whether there are enough blank tapes.
type OverviewBlank struct {
	Count      *int `json:"count"`
	ForJobs    int  `json:"for_jobs"`
	ForWaiting int  `json:"for_waiting"`
	ForCopies  int  `json:"for_copies"`
	ToBuy      *int `json:"to_buy"`
	Spare      int  `json:"spare"`
}

// MissingCopy is a copy that nobody makes yet.
type MissingCopy struct {
	Volume string `json:"volume"`
	Copy   int    `json:"copy"`
	From   string `json:"from"`
}

// TapeChange is one time that somebody has to insert a tape.
type TapeChange struct {
	Job       int64   `json:"job"`
	Due       bool    `json:"due"`
	InSeconds *int64  `json:"in_seconds"`
	Tape      *string `json:"tape"`
	Blank     bool    `json:"blank"`
	Volume    *string `json:"volume"`
	Copy      *int    `json:"copy"`
	Trip      *string `json:"trip"`
}

// OverviewFolders is what belongs to no collection.
type OverviewFolders struct {
	Folders int   `json:"folders"`
	Files   int64 `json:"files"`
	Bytes   int64 `json:"bytes"`
}

func (a *API) overview(r *http.Request) (*response, error) {
	o, err := a.app.Overview(r.Context())
	if err != nil {
		return nil, err
	}
	return ok(toOverview(o))
}

func toOverview(o app.Overview) Overview {
	result := Overview{
		FirstDay: o.FirstDay != nil, Collections: o.Collections,
		OnTape:     OverviewOnTape{o.OnTape, o.Volumes, o.Copies},
		Waiting:    Waiting{o.Waiting, o.WaitingIn, o.NewVolumes},
		LaterBytes: o.Later,
		NotScanned: o.Unscanned,
		OneCopy:    OneCopy{o.OneCopy, o.ShouldHaveMore},
		OnePlace:   OnePlace{o.OnlyAtHomeVolumes, o.OnlyAtHome},
		BlankTapes: OverviewBlank{ForJobs: o.Planned, ForWaiting: o.ForWaiting, ForCopies: o.ForCopies, Spare: o.Spare},
		MissingCopies: each(slices.Concat(o.MissingCopies, o.Unfinished), func(c app.MissingCopy) MissingCopy {
			return MissingCopy{c.Name, c.Copy, c.From}
		}),
		TapeChanges: each(o.TapeChanges, toTapeChange),
		Undecided:   OverviewFolders{len(o.Undecided.Folders) + o.Undecided.More, o.Undecided.Files, o.Undecided.Bytes},
	}
	if !o.NotCounted {
		result.BlankTapes.Count, result.BlankTapes.ToBuy = &o.Blank, &o.ToBuy
	}
	return result
}

func toTapeChange(c app.TapeChange) TapeChange {
	result := TapeChange{Job: c.Job, Due: c.Due, Blank: c.Blank, InSeconds: orNull(int64(c.In.Seconds()))}
	if c.Tape != "" {
		result.Tape, result.Volume, result.Copy = &c.Tape, &c.Name, orNull(c.Copy)
	}
	if c.Trip != nil {
		result.Trip = new(c.Trip.Format(time.DateOnly))
	}
	return result
}
