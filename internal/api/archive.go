package api

import (
	"net/http"
	"slices"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library/checking"
)

// ArchivePlan is what a job for a collection would write, in JSON.
type ArchivePlan struct {
	Collection     string          `json:"collection"`
	Title          string          `json:"title"`
	Volume         ArchiveVolume   `json:"volume"`
	NextVolumes    []ArchiveVolume `json:"next_volumes"`
	WaitingVolumes []ArchiveVolume `json:"waiting_volumes"`
	Later          ItemAmount      `json:"later"`
	TooLarge       []TooLargeItem  `json:"too_large"`
	MoreTooLarge   int             `json:"more_too_large"`
	TapesNeeded    int             `json:"tapes_needed"`
	BlankTapes     *int            `json:"blank_tapes"` // null if nobody has counted them
}

// ArchiveVolume is a volume of an ArchivePlan in JSON.
type ArchiveVolume struct {
	Number        int     `json:"number"`
	FirstVolume   *int    `json:"first_volume"` // of several on its tape, up to number
	Tape          *string `json:"tape"`         // null if nobody can know it yet
	New           bool    `json:"new"`
	Items         int     `json:"items"`
	Bytes         int64   `json:"bytes"`
	SizeOnTape    int64   `json:"size_on_tape_bytes"`
	MissingBytes  int64   `json:"missing_bytes"`
	WriteSeconds  int64   `json:"write_seconds"`
	VerifySeconds int64   `json:"verify_seconds"`
	Closes        bool    `json:"closes"`
}

// NotQueued is something that waits without a job, in JSON.
type NotQueued struct {
	Kind         string            `json:"kind"` // of the job that is missing
	Collection   string            `json:"collection"`
	Tape         string            `json:"tape"` // to check or to copy, or empty
	Copy         *int              `json:"copy"` // the number of the missing one
	Reason       collection.WhyNot `json:"reason"`
	WaitingBytes int64             `json:"waiting_bytes"`
	MissingBytes int64             `json:"missing_bytes"`
	Later        ItemAmount        `json:"later"`
	Job          *int64            `json:"job"`
	CanForce     bool              `json:"can_force"`
	CannotRead   bool              `json:"cannot_read"` // no drive here can read the tape to check
}

func toArchivePlan(p *app.ArchivePlan) ArchivePlan {
	return ArchivePlan{
		Collection: p.Collection, Title: p.Title, Volume: toArchiveVolume(p.Volume),
		NextVolumes: each(p.Next, toArchiveVolume), WaitingVolumes: each(p.Waiting, toArchiveVolume),
		Later: ItemAmount(p.Later), TooLarge: each(p.TooLarge, toTooLarge), MoreTooLarge: p.MoreTooLarge,
		TapesNeeded: p.NewTapes, BlankTapes: p.Blank,
	}
}

func toArchiveVolume(v app.ArchiveVolume) ArchiveVolume {
	result := ArchiveVolume{
		Number: v.Number, New: v.New, Items: v.Items, Bytes: v.Bytes, SizeOnTape: v.Size, MissingBytes: v.Missing,
		WriteSeconds: int64(v.Write.Seconds()), VerifySeconds: int64(v.Read.Seconds()), Closes: v.Closes,
	}
	if v.First != 0 {
		result.FirstVolume = &v.First
	}
	if v.Tape != "" {
		result.Tape = &v.Tape
	}
	return result
}

func toNotQueued(n collection.NotQueued) NotQueued {
	result := NotQueued{
		Kind: collection.WriteJob, Collection: n.Collection, Reason: n.Reason, WaitingBytes: n.Waiting, MissingBytes: n.Missing,
		Later: ItemAmount(n.Later), CanForce: n.CanForce(),
	}
	if n.Job != 0 {
		result.Job = &n.Job
	}
	return result
}

// toDueChain is about the newest snapshot, which copy 2 or 3 does not have.
func toDueChain(d app.ChainDue) NotQueued {
	result := NotQueued{
		Kind: collection.SnapshotCopyJob, Collection: d.Collection, Tape: d.From.ID, Copy: &d.Copy, Reason: d.Reason, CanForce: d.CanQueue(),
	}
	if d.Job != 0 {
		result.Job = &d.Job
	}
	return result
}

// The reasons of a check.
const (
	checkDue collection.WhyNot = "check_due"
	suspect  collection.WhyNot = "suspect"
)

func toDueCheck(c app.CheckDue) NotQueued {
	result := NotQueued{Kind: checking.Name, Collection: c.Collection, Tape: c.ID, Reason: checkDue, CannotRead: c.CannotRead}
	if c.Suspect {
		result.Reason = suspect
	}
	return result
}

func readForce(r *http.Request) (force bool, err error) {
	var body struct {
		Force bool `json:"force"`
	}
	err = readBody(r, &body)
	return body.Force, err
}

func (a *API) archiveCollection(r *http.Request) (*response, error) {
	force, err := readForce(r)
	if err != nil {
		return nil, err
	}
	return acceptedJob(a.app.ArchiveCollection(r.Context(), r.PathValue("id"), force))
}

func (a *API) planArchive(r *http.Request) (*response, error) {
	force, err := readForce(r)
	if err != nil {
		return nil, err
	}
	p, err := a.app.PlanArchive(r.Context(), r.PathValue("id"), force)
	if err != nil {
		return nil, err
	}
	return ok(toArchivePlan(p))
}

func (a *API) listNotQueued(r *http.Request) (*response, error) {
	all, err := a.app.NotQueuedYet(r.Context())
	if err != nil {
		return nil, err
	}
	list := append(each(all.Collections, toNotQueued), each(all.Chains, toDueChain)...)
	return ok(append(list, slices.Concat(each(all.Copies, toDueCopy), each(all.Checks, toDueCheck))...))
}
