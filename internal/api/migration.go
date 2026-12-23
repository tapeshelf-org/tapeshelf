package api

import (
	"net/http"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/rebuilding"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// MigrationPlan says in JSON what another generation of tapes would change.
type MigrationPlan struct {
	Version     string     `json:"version"`
	Generation  *string    `json:"generation"`
	Generations []string   `json:"generations"`
	Connected   []string   `json:"connected"`
	KeepBoth    bool       `json:"keep_both"`
	Drive       *string    `json:"drive"`
	OldDrive    *string    `json:"old_drive"`
	AppliedAt   *time.Time `json:"applied_at"`

	TapeBytes    int64            `json:"tape_bytes"`
	OldTapes     []MigrationTapes `json:"old_tapes"`
	OnlyOldDrive []string         `json:"only_old_drive_reads"`

	TapesNeeded       int            `json:"tapes_needed"`
	TapesToBuy        int            `json:"tapes_to_buy"`
	CanMerge          bool           `json:"can_merge"`
	ToBuyIfMerged     int            `json:"tapes_to_buy_if_merged"`
	OldTapesNeeded    int            `json:"old_tapes_needed"`
	OldTapesToBuy     int            `json:"old_tapes_to_buy"`
	ImpossibleCopies  int            `json:"impossible_copies"`
	Blank             MigrationBlank `json:"blank_tapes"`
	SourceRate        *int64         `json:"source_bytes_per_second"`
	ThroughStaging    bool           `json:"through_staging"`
	CollectionChanges []Migrating    `json:"collections"`
}

// MigrationTapes are the tapes of one of the older generations in JSON.
type MigrationTapes struct {
	Generation string `json:"generation"`
	Tapes      int    `json:"tapes"`
	Readable   bool   `json:"readable"`
	Writable   bool   `json:"writable"`
}

// MigrationBlank are the blank tapes on the shelf in JSON.
type MigrationBlank struct {
	Count      *int    `json:"count"`
	Generation *string `json:"generation"`
	Freed      int     `json:"freed"`
	Useless    int     `json:"useless"`
}

// Migrating is what changes for a collection in JSON.
type Migrating struct {
	Collection   string                `json:"collection"`
	FullVolumes  int                   `json:"full_volumes"`
	OpenTape     *string               `json:"open_tape"`
	FreeBytes    int64                 `json:"free_bytes"`
	WaitingBytes int64                 `json:"waiting_bytes"`
	NextVolume   int                   `json:"next_volume"`
	StartAt      int64                 `json:"start_volume_at_bytes"`
	NextSnapshot *time.Time            `json:"next_snapshot_at"`
	Options      []app.MigrationChoice `json:"options"`
	Choice       *app.MigrationChoice  `json:"choice"`
	Stuck        bool                  `json:"stuck"`
	NewVolumes   int                   `json:"new_volumes"`
	NewCopies    int                   `json:"new_copies"`
}

func toMigrationPlan(p app.MigrationPlan) MigrationPlan {
	name := func(g tape.Generation) *string {
		if g == 0 {
			return nil
		}
		return new(g.String())
	}
	result := MigrationPlan{
		Version: p.Version, Generation: name(p.Request.Generation), Generations: each(p.Generations, tape.Generation.String),
		Connected: each(p.Connected, tape.Generation.String), KeepBoth: !p.Request.Replace, AppliedAt: utc(p.AppliedAt),
		TapeBytes: p.PerTape, OldTapes: each(p.Old, func(o app.OldGeneration) MigrationTapes {
			return MigrationTapes{o.Generation.String(), o.Tapes, o.Reads, o.Writes}
		}),
		OnlyOldDrive: append([]string{}, p.OnlyOldDrive...),
		TapesNeeded:  p.Needed, TapesToBuy: p.Buy, CanMerge: p.CanMerge, ToBuyIfMerged: p.IfMerged,
		OldTapesNeeded: p.OldNeeded, OldTapesToBuy: p.BuyOld, ImpossibleCopies: p.Uncopied,
		Blank: MigrationBlank{Generation: name(p.BlankOf), Freed: p.Freed, Useless: p.Useless}, SourceRate: orNull(p.Source), ThroughStaging: p.ThroughStaging,
		CollectionChanges: each(p.Collections, toMigrating),
	}
	if p.Drive != nil {
		result.Drive = &p.Drive.Serial
	}
	if p.OldDrive != nil {
		result.OldDrive = &p.OldDrive.Serial
	}
	if !p.NotCounted {
		result.Blank.Count = &p.Blank
	}
	return result
}

func toMigrating(m app.MigratingCollection) Migrating {
	result := Migrating{
		Collection: m.Collection, FullVolumes: m.Full, FreeBytes: m.Free, WaitingBytes: m.Waiting, NextVolume: m.Next, StartAt: m.StartAt,
		NextSnapshot: utc(m.Snapshot), Options: append([]app.MigrationChoice{}, m.Options...), Stuck: m.Stuck, NewVolumes: m.Begins, NewCopies: m.Copies,
	}
	if m.Open != nil {
		result.OpenTape = &m.Open.ID
	}
	if m.Choice != "" {
		result.Choice = &m.Choice
	}
	return result
}

// migrationBody is the body of both requests. Only the second one needs the version.
type migrationBody struct {
	Generation *string                        `json:"generation"`
	KeepBoth   *bool                          `json:"keep_both"`
	Choices    map[string]app.MigrationChoice `json:"choices"`
	Version    string                         `json:"version"`
}

func readMigration(r *http.Request) (asked app.MigrationRequest, version string, err error) {
	var body migrationBody
	if err := readBody(r, &body); err != nil {
		return asked, "", err
	}
	asked.Choices, asked.Replace = body.Choices, body.KeepBoth != nil && !*body.KeepBoth
	if body.Generation != nil {
		for _, g := range tape.Generations {
			if g.String() == *body.Generation {
				asked.Generation = g
			}
		}
		if asked.Generation == 0 {
			return asked, "", fault.Invalid("generation", "must be a generation that tapeshelf knows, such as lto7.")
		}
	}
	return asked, body.Version, nil
}

func (a *API) planMigration(r *http.Request) (*response, error) {
	asked, _, err := readMigration(r)
	if err != nil {
		return nil, err
	}
	return migrationPlan(a.app.MigrationPlan(r.Context(), asked))
}

func (a *API) applyMigration(r *http.Request) (*response, error) {
	asked, version, err := readMigration(r)
	if err != nil {
		return nil, err
	}
	return migrationPlan(a.app.ApplyMigration(r.Context(), asked, version))
}

func migrationPlan(p app.MigrationPlan, err error) (*response, error) {
	if err != nil {
		return nil, err
	}
	return ok(toMigrationPlan(p))
}

func (a *API) moveCollection(r *http.Request) (*response, error) {
	return acceptedJob(a.app.MoveCollection(r.Context(), r.PathValue("id")))
}

func (a *API) replaceTapes(r *http.Request) (*response, error) {
	id, err := readID(r, "id")
	if err != nil {
		return nil, err
	}
	var body struct {
		MissingFiles  int64 `json:"missing_files"`
		LeftBehind    int64 `json:"left_behind_files"`
		GiveUpUnknown bool  `json:"give_up_unknown_files"`
		KeepOld       *bool `json:"keep_old"`
	}
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	tapes, err := a.app.ReplaceTapes(r.Context(), id, rebuilding.Replacement{
		Missing: body.MissingFiles, KeepNone: body.KeepOld != nil && !*body.KeepOld, Left: body.LeftBehind, Unknown: body.GiveUpUnknown,
	})
	if err != nil {
		return nil, err
	}
	return ok(each(tapes, toTape))
}

func (a *API) retireTape(r *http.Request) (*response, error) {
	var body struct {
		Disposition   library.Disposition `json:"disposition"`
		MissingFiles  int64               `json:"missing_files"`
		GiveUpUnknown bool                `json:"give_up_unknown_files"`
		Version       int64               `json:"version"`
	}
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	t, err := a.app.RetireTape(r.Context(), r.PathValue("id"), body.Disposition, library.Discarded{Version: body.Version, Nowhere: body.MissingFiles, Unknown: body.GiveUpUnknown})
	if err != nil {
		return nil, err
	}
	return ok(toTape(t))
}
