package api

import (
	"cmp"
	"net/http"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
)

// RecoveryPlan says in JSON where the files of a tape still exist.
type RecoveryPlan struct {
	Tape      Tape           `json:"tape"`
	InDrive   bool           `json:"in_drive"`
	Job       *int64         `json:"job"`
	ScannedAt *time.Time     `json:"scanned_at"`
	NotSeen   []string       `json:"not_seen"`
	Files     catalog.Amount `json:"files"`
	OnNAS     catalog.Amount `json:"on_nas"`
	OnTapes   catalog.Amount `json:"on_tapes"`
	Nowhere   catalog.Amount `json:"nowhere"`
	// Others are the tapes of OnTapes, and Folders those of Nowhere.
	Others      []OtherTape      `json:"other_tapes"`
	Folders     []RecoveryFolder `json:"nowhere_folders"`
	MoreFolders int              `json:"more_folders"`
	Damage      *TapeDamage      `json:"damage"`
	Successor   string           `json:"successor"`
	NextTape    string           `json:"next_tape"`
	RebuildJob  *int64           `json:"rebuild_job"`
	Refused     string           `json:"rebuild_refused"`
	// Reads are what a rebuild reads before it writes the new tape; see app.RecoveryPlan.
	Reads         []RebuildRead `json:"rebuild_reads"`
	WriteSeconds  int64         `json:"write_seconds"`
	VerifySeconds int64         `json:"verify_seconds"`
	// Snapshots is null for a tape without them.
	Snapshots *SnapshotsElsewhere `json:"snapshots"`
}

// RebuildRead is a source of a rebuild, in JSON.
type RebuildRead struct {
	Tape    string `json:"tape"` // empty for the NAS
	Bytes   int64  `json:"bytes"`
	Seconds int64  `json:"seconds"`
	Away    bool   `json:"away"`
}

// SnapshotsElsewhere says in JSON what the other tapes have of the snapshots on a tape, and when the
// next one comes.
type SnapshotsElsewhere struct {
	On          int            `json:"on_tape"`
	Also        int            `json:"also_elsewhere"`
	Tapes       []string       `json:"tapes"`
	Newest      []SnapshotTape `json:"newest_on"`
	BeginsAgain bool           `json:"begins_again"`
	NextAt      *time.Time     `json:"next_at"`
	Job         *int64         `json:"job"`
	Refused     string         `json:"refused"`
	// Chain is null for a chain that is only the tape itself.
	Chain *ChainWithout `json:"chain"`
}

// ChainWithout says in JSON what is left of a chain on several tapes without one of them.
type ChainWithout struct {
	Tapes     []string       `json:"tapes"`
	Place     int            `json:"place"`
	NeededBy  []string       `json:"needed_by"`
	Whole     int            `json:"whole"`
	Lacking   int            `json:"lacking"`
	Gone      int            `json:"gone"`
	Lacks     catalog.Amount `json:"lacks"`
	Elsewhere catalog.Amount `json:"lacks_elsewhere"`
}

// SnapshotTape is a tape with the last snapshot of a collection, in JSON.
type SnapshotTape struct {
	Tape  string `json:"tape"`
	Lacks int64  `json:"lacks"`
}

// TapeDamage says in JSON what a damaged tape still has. Each file on it is in one of the first
// three amounts, and each one that cannot be read there, or was not read, in one of the others.
type TapeDamage struct {
	ReadAt     time.Time      `json:"read_at"`
	Percent    int            `json:"percent"`
	Readable   catalog.Amount `json:"readable"`
	Unreadable catalog.Amount `json:"unreadable"`
	NotRead    catalog.Amount `json:"not_read"`
	OnNAS      catalog.Amount `json:"on_nas"`
	OnTapes    catalog.Amount `json:"on_tapes"`
	OnlyHere   catalog.Amount `json:"only_here"`
	Nowhere    catalog.Amount `json:"nowhere"`
	Others     []OtherTape    `json:"other_tapes"`
}

// OtherTape is a tape that has files which the NAS does not have, in JSON.
type OtherTape struct {
	Tape  string `json:"tape"`
	Place string `json:"place"`
	Away  bool   `json:"away"`
	catalog.Amount
}

// RecoveryFolder is a folder with files that exist nowhere else, in JSON.
type RecoveryFolder struct {
	Path string `json:"path"`
	catalog.Amount
}

// maxRecoveryFolders keeps the answer small. The page has a list of all files.
const maxRecoveryFolders = 100

func toRecoveryPlan(p app.RecoveryPlan) RecoveryPlan {
	shown := p.Folders[:min(len(p.Folders), maxRecoveryFolders)]
	result := RecoveryPlan{
		Tape: toTape(p.Tape), InDrive: p.InDrive, ScannedAt: utc(p.ScannedAt), NotSeen: each(p.NotSeen, same), Files: p.Files, OnNAS: p.OnNAS, OnTapes: p.OnTapes, Nowhere: p.Nowhere,
		Others:  each(p.Others, toOtherTape),
		Folders: each(shown, func(f catalog.ElsewhereFolder) RecoveryFolder { return RecoveryFolder(f) }), MoreFolders: len(p.Folders) - len(shown),
		Successor: p.Successor, NextTape: p.Next, Refused: p.Refused,
		Reads: each(p.Read, func(r app.RebuildRead) RebuildRead {
			return RebuildRead{Tape: r.Tape, Bytes: r.Bytes, Seconds: int64(r.Takes / time.Second), Away: r.Away}
		}),
		WriteSeconds: int64(p.Write / time.Second), VerifySeconds: int64(p.Check / time.Second),
	}
	if p.Job != 0 {
		result.Job = &p.Job
	}
	if p.Rebuild != nil {
		result.RebuildJob = &p.Rebuild.ID
	}
	if e := p.Snapshots; e != nil && p.Again != nil {
		result.Snapshots = &SnapshotsElsewhere{
			On: e.On, Also: e.Also, Tapes: each(e.Tapes, func(t library.Tape) string { return t.ID }),
			Newest:      each(e.Newest, func(n library.SnapshotTape) SnapshotTape { return SnapshotTape{n.Tape.ID, n.Lacks} }),
			BeginsAgain: e.Begins, Refused: p.Again.Refused,
		}
		if c := e.Chain; c != nil {
			id := func(t library.Tape) string { return t.ID }
			without := ChainWithout{Tapes: each(c.Tapes, id), Place: c.Place, NeededBy: each(c.NeededBy, id), Lacks: c.Lacks, Elsewhere: c.Elsewhere}
			without.Whole, without.Lacking, without.Gone = c.Count()
			result.Snapshots.Chain = &without
		}
		if !p.Again.At.IsZero() {
			result.Snapshots.NextAt = utc(&p.Again.At)
		}
		if p.Again.Job != nil {
			result.Snapshots.Job = &p.Again.Job.ID
		}
	}
	if d := p.Damage; d != nil {
		result.Damage = &TapeDamage{
			ReadAt: d.At.UTC(), Percent: d.Percent, Readable: d.Readable, Unreadable: d.Unreadable, NotRead: d.NotRead,
			OnNAS: d.OnNAS, OnTapes: d.OnTapes, OnlyHere: d.OnlyHere, Nowhere: d.Nowhere, Others: each(d.Others, toOtherTape),
		}
	}
	return result
}

func toOtherTape(o library.OtherTape) OtherTape {
	return OtherTape{o.Tape.ID, o.Tape.Place, o.Away, o.Amount}
}

func (a *API) recoveryPlan(r *http.Request) (*response, error) {
	p, err := a.app.RecoveryPlan(r.Context(), r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	return ok(toRecoveryPlan(p))
}

func (a *API) markTape(r *http.Request) (*response, error) {
	var body struct {
		Reason  library.Condition `json:"reason"`
		Version int64             `json:"version"`
	}
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	t, err := a.app.MarkTape(r.Context(), r.PathValue("id"), cmp.Or(body.Reason, library.Lost), body.Version)
	if err != nil {
		return nil, err
	}
	return ok(toTape(t))
}

func (a *API) findTape(r *http.Request) (*response, error) {
	var body struct {
		Version int64 `json:"version"`
	}
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	t, err := a.app.FindTape(r.Context(), r.PathValue("id"), body.Version)
	if err != nil {
		return nil, err
	}
	return ok(toTape(t))
}

func (a *API) keepReplaced(r *http.Request) (*response, error) {
	var body struct {
		Version int64 `json:"version"`
	}
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	t, err := a.app.KeepReplaced(r.Context(), r.PathValue("id"), body.Version)
	if err != nil {
		return nil, err
	}
	return ok(toTape(t))
}

func (a *API) rebuildTape(r *http.Request) (*response, error) {
	var body struct {
		WaitForCopy bool `json:"wait_for_copy"`
	}
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	return acceptedJob(a.app.RebuildTape(r.Context(), r.PathValue("id"), body.WaitForCopy))
}
