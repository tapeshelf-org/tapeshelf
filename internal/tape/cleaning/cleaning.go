// Package cleaning is the job kind clean: it keeps a drive free until somebody has cleaned
// it with a cleaning cartridge.
//
// A drive starts to clean itself as soon as the cartridge is inside, so the job has nothing
// to do with that. It can be done at any time without a job, also while another one waits
// for a tape. The job is for a drive that has a queue: it goes before the others, ejects the
// tape that is in the drive, asks for the cartridge, and notices when one is used up. It
// writes to no tape.
//
// The date is stored by the registry of the drives, which sees every cleaning.
//
// Watcher stores as a problem that a drive asks for cleaning.
package cleaning

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/fault"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/drives"
)

// Name is the name of the kind in the API.
const Name = "clean"

// Drives is what the kind needs from *drives.Registry.
type Drives interface {
	Get(serial string) (drives.Drive, error)
}

// Kind implements job.Kind.
type Kind struct{ drives Drives }

var _ job.Kind = (*Kind)(nil)

// New returns the kind. Register it as Name.
func New(d Drives) *Kind { return &Kind{d} }

type params struct {
	Drive string `json:"drive"` // serial number
}

// Spec describes the cleaning of the drive with a serial number, before everything that is
// in the queue.
func Spec(serial string) job.Spec {
	content, err := json.Marshal(params{serial})
	if err != nil {
		panic(err) // a string is always valid
	}
	return job.Spec{Kind: Name, Params: content, First: true}
}

// Describe implements job.Kind.
func (k *Kind) Describe(_ context.Context, raw json.RawMessage) (job.Description, error) {
	var p params
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&p); err != nil {
		return job.Description{}, fault.New(fault.BadRequest, "A cleaning has only the parameter drive, the serial number of the drive.")
	}
	if p.Drive == "" {
		return job.Description{}, fault.Invalid("drive", "must be the serial number of a drive.")
	}
	d, err := k.drives.Get(p.Drive)
	switch {
	case err != nil:
		return job.Description{}, err
	case d.State == drives.StateGone:
		return job.Description{}, tape.ErrDriveGone
	case d.Role == "":
		return job.Description{}, fault.New(fault.Conflict, "The drive %s gets no jobs. Choose it first, then clean it.", d.Serial)
	}
	return job.Description{
		Title:  strings.TrimSpace("Cleaning of the drive " + d.Vendor + " " + d.Model),
		Access: job.ReadTape,
		Drive:  d.Serial,
		Steps:  []string{job.StepClean},
		Refuse: func(unfinished []job.Job) error { return refuse(d.Serial, unfinished) },
	}, nil
}

// refuse returns an error if there is a cleaning of this drive already, and if a job keeps
// the drive that only the user can let go on: the cleaning would wait behind it, and nobody
// would know why, although the cartridge can simply be inserted.
func refuse(serial string, unfinished []job.Job) error {
	for _, j := range unfinished {
		var f *fault.Error
		switch {
		case j.Kind == Name && j.OnlyDrive == serial:
			f = fault.New(fault.Conflict, "Job %d cleans this drive already. Insert a cleaning cartridge when it asks for one.", j.ID)
		case j.HoldsDrive && j.Drive == serial && (j.State == job.Waiting || j.State == job.Paused):
			f = fault.New(fault.DriveBusy, "Job %d keeps the drive until somebody inserts a tape or resumes it. Insert the cleaning cartridge now: the drive cleans itself, and the job goes on after it.", j.ID)
		default:
			continue
		}
		f.Details = map[string]any{"job": j.ID}
		return f
	}
	return nil
}

// checkpoint is empty until the first call.
type checkpoint struct {
	// Since is when the job began to ask, in whole seconds, as the date of a cleaning is
	// stored.
	Since time.Time
	// Expired means that the user knows that the last cartridge was used up.
	Expired bool
}

// cleaned reports whether the drive was cleaned since the job has asked for it.
func (c *checkpoint) cleaned(d drives.Drive, s tape.Status) bool {
	return !c.Since.IsZero() && (!d.CleanedAt.Before(c.Since) || !s.CleanedAt.Before(c.Since))
}

func expired(s tape.Status) bool { return slices.Contains(s.Alerts, tape.AlertCleaningExpired) }

// Look implements job.Kind.
func (k *Kind) Look(_ context.Context, r job.Record, drive tape.DriveInfo, status tape.Status) (job.Sight, error) {
	var c checkpoint
	if err := r.Load(&c); err != nil {
		return job.NotYet, err
	}
	d, err := k.drives.Get(drive.Serial)
	switch {
	case err != nil:
		return job.NotYet, err
	case c.cleaned(d, status), status.State == tape.StateCleaning:
		return job.Right, nil
	case status.Tape != nil, expired(status) && !c.Expired:
		return job.Wrong, nil // Step ejects it, or says that it is used up
	}
	return job.NotYet, nil
}

// Resume implements job.Kind. Step finds out by itself what has happened.
func (k *Kind) Resume(context.Context, *job.Run) (job.Outcome, error) { return job.Continue(), nil }

// Cleanup implements job.Kind.
func (k *Kind) Cleanup(context.Context, job.Record) error { return nil }

// Step implements job.Kind.
func (k *Kind) Step(ctx context.Context, run *job.Run) (job.Outcome, error) {
	var c checkpoint
	if err := run.Load(&c); err != nil {
		return job.Outcome{}, err
	}
	if c.Since.IsZero() {
		c.Since = time.Now().Truncate(time.Second)
		if err := run.Save(c, nil); err != nil {
			return job.Outcome{}, err
		}
	}
	drive := run.Drive()
	status, err := drive.Status(ctx)
	if err != nil {
		return job.Outcome{}, err
	}
	if status.State == tape.StateCleaning {
		run.Detail("The drive is cleaning itself. That takes a few minutes, and then it ejects the cartridge.")
	}
	if status.State == tape.StateCleaning || status.State == tape.StateMoving {
		if err := drive.Load(ctx); err != nil && !errors.Is(err, tape.ErrNoTape) {
			return job.Outcome{}, err
		}
		if status, err = drive.Status(ctx); err != nil {
			return job.Outcome{}, err
		}
	}
	d, err := k.drives.Get(drive.Info().Serial)
	if err != nil {
		return job.Outcome{}, err
	}
	if c.cleaned(d, status) {
		return done(run, status)
	}

	ask := "Insert a cleaning cartridge. The drive cleans itself, and ejects it when it is done."
	wait := job.Wait{Reason: job.ReasonCleaning}
	if in := status.Tape; in != nil {
		wait.WrongTape = in.KnownAs()
		name := "“" + in.KnownAs() + "”"
		if l := d.Loaded; l != nil && l.Tape != "" && l.Cartridge.Volume.UUID == in.Volume.UUID {
			wait.WrongNumber, name = l.Tape, l.Tape+", "+name+","
		}
		run.Detail(fmt.Sprintf("The tape %s was in the drive, and was ejected. Nothing was written to it. %s", name, ask))
		return job.WaitFor(wait), drive.Eject()
	}
	if c.Expired != expired(status) {
		c.Expired = !c.Expired
		if err := run.Save(c, nil); err != nil {
			return job.Outcome{}, err
		}
		if c.Expired {
			if err := run.Log("The cleaning cartridge is used up, so the drive was not cleaned."); err != nil {
				return job.Outcome{}, err
			}
		}
	}
	if c.Expired {
		ask = "The last cleaning cartridge is used up. Throw it away, and insert another one."
	}
	run.Detail(ask)
	return job.WaitFor(wait), nil
}

func done(run *job.Run, status tape.Status) (job.Outcome, error) {
	line := "The drive was cleaned."
	if status.NeedsCleaning() {
		line += " It still asks for cleaning. Clean it once more. If it goes on asking, have it repaired."
	}
	run.Detail(line)
	return job.End(), run.Log("%s", line)
}
