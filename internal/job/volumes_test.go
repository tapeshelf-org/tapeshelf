package job_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job/jobtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

// volumes is a small but complete kind: it writes files to as many tapes as they
// need, and reads each tape back. The real kinds have more to decide, but the
// same shape.
type volumes struct{}

type volumesParams struct{ Files, Size int }

type volumesCheckpoint struct {
	// Tapes are the cartridges that the job has used. It adds one before it
	// changes the tape, so that it recognises it after a crash.
	Tapes []string
	Next  int // the first file that is not on a tape
}

func (volumes) Describe(_ context.Context, params json.RawMessage) (job.Description, error) {
	var p volumesParams
	if err := json.Unmarshal(params, &p); err != nil {
		return job.Description{}, err
	}
	return job.Description{
		Title:  fmt.Sprintf("Write %d files", p.Files),
		Access: job.WriteNewTape,
		Steps:  []string{job.StepFormat, job.StepWrite, job.StepVerify},
		Total:  job.Amount{Bytes: int64(p.Files * p.Size), Files: int64(p.Files)},
	}, nil
}

func (v volumes) Step(ctx context.Context, run *job.Run) (job.Outcome, error) {
	var p volumesParams
	var c volumesCheckpoint
	if err := errors.Join(run.Params(&p), run.Load(&c)); err != nil {
		return job.Outcome{}, err
	}
	switch run.Step() {
	case job.StepFormat:
		return v.format(ctx, run, c)
	case job.StepWrite:
		return v.write(ctx, run, p, c)
	default:
		return v.verify(ctx, run, p, c)
	}
}

func (volumes) format(ctx context.Context, run *job.Run, c volumesCheckpoint) (job.Outcome, error) {
	status, err := run.Drive().Status(ctx)
	if err != nil {
		return job.Outcome{}, err
	}
	wait := job.Wait{Reason: job.ReasonBlankTape, Generation: run.Drive().Info().Generation}
	if status.Tape == nil {
		return job.WaitFor(wait), nil
	}
	if status.Tape.Content != tape.ContentBlank {
		wait.WrongTape = status.Tape.Label
		return job.WaitFor(wait), run.Drive().Eject()
	}
	c.Tapes = append(c.Tapes, status.Tape.Cartridge)
	if err := run.Save(c, nil); err != nil {
		return job.Outcome{}, err
	}
	n := len(c.Tapes)
	err = run.Drive().Format(ctx, tape.FormatOptions{Name: fmt.Sprintf("Vol. %d", n), Barcode: fmt.Sprintf("T%05dL5", n)})
	if err != nil {
		return job.Outcome{}, err
	}
	return job.End(), nil
}

// mount returns nil and what to wait for if the last tape is not in the drive.
func (c volumesCheckpoint) mount(ctx context.Context, run *job.Run, mode tape.MountMode) (tape.Volume, job.Outcome, error) {
	status, err := run.Drive().Status(ctx)
	if err != nil {
		return nil, job.Outcome{}, err
	}
	if status.Tape == nil || status.Tape.Cartridge != c.Tapes[len(c.Tapes)-1] {
		if err := run.Drive().Eject(); err != nil {
			return nil, job.Outcome{}, err
		}
		return nil, job.WaitFor(job.Wait{Reason: job.ReasonTape, Tape: c.Tapes[len(c.Tapes)-1]}), nil
	}
	v, err := run.Drive().Mount(ctx, mode)
	return v, job.Outcome{}, err
}

func (volumes) write(ctx context.Context, run *job.Run, p volumesParams, c volumesCheckpoint) (out job.Outcome, err error) {
	v, wait, err := c.mount(ctx, run, tape.ReadWrite)
	if v == nil {
		return wait, err
	}
	// Whatever happens, the tape is free again when the step returns.
	defer func() { err = errors.Join(err, v.Unmount()) }()
	for ; c.Next < p.Files; c.Next++ {
		if run.PauseRequested() {
			return job.Pause(), nil
		}
		run.Detail(fmt.Sprintf("file %d of %d", c.Next+1, p.Files))
		err := writeFile(ctx, v, c.Next, p.Size)
		if errors.Is(err, tape.ErrNoSpace) {
			return job.End(), nil // the rest goes to the next tape
		}
		if err != nil {
			return job.Outcome{}, err
		}
		// Only Sync makes it true, and only Save makes the job remember it.
		next := c
		next.Next++
		if err := errors.Join(v.Sync(), ctx.Err()); err != nil {
			return job.Outcome{}, err
		}
		run.Progress(job.Amount{Files: int64(next.Next)}, job.Amount{Files: int64(p.Files)})
		if err := run.Save(next, nil); err != nil {
			return job.Outcome{}, err
		}
	}
	return job.End(), nil
}

func fileName(n int) string { return fmt.Sprintf("file-%d", n) }

func writeFile(ctx context.Context, v tape.Volume, n, size int) error {
	w, err := v.Create(ctx, fileName(n), time.Time{})
	if err != nil {
		return err
	}
	defer w.Abort()
	if _, err := w.Write(bytes.Repeat([]byte{byte(n)}, size)); err != nil {
		return err
	}
	return w.Close()
}

func (volumes) verify(ctx context.Context, run *job.Run, p volumesParams, c volumesCheckpoint) (out job.Outcome, err error) {
	v, wait, err := c.mount(ctx, run, tape.ReadOnly)
	if v == nil {
		return wait, err
	}
	defer func() { err = errors.Join(err, v.Unmount()) }()
	files, err := v.List(ctx)
	if err != nil {
		return job.Outcome{}, err
	}
	for _, f := range files {
		r, err := v.Open(ctx, f.Path, 0, tape.ToEnd)
		if err != nil {
			return job.Outcome{}, err
		}
		content, err := io.ReadAll(r)
		if err := errors.Join(err, r.Close()); err != nil {
			return job.Outcome{}, err
		}
		var n int
		if _, err := fmt.Sscanf(f.Path, "file-%d", &n); err != nil || !bytes.Equal(content, bytes.Repeat([]byte{byte(n)}, p.Size)) {
			return job.Outcome{}, fmt.Errorf("%s has the wrong content", f.Path)
		}
	}
	if c.Next < p.Files {
		return job.End(job.StepFormat, job.StepWrite, job.StepVerify), nil
	}
	return job.End(), nil
}

func (volumes) Resume(ctx context.Context, run *job.Run) (job.Outcome, error) {
	var p volumesParams
	var c volumesCheckpoint
	if err := errors.Join(run.Params(&p), run.Load(&c)); err != nil {
		return job.Outcome{}, err
	}
	switch run.Step() {
	case job.StepFormat:
		// The tape that was blank when the job began to format it.
		status, err := run.Drive().Status(ctx)
		if err != nil || status.Tape == nil || !slices.Contains(c.Tapes, status.Tape.Cartridge) || status.Tape.Cartridge != c.Tapes[len(c.Tapes)-1] {
			return job.Continue(), err
		}
		switch status.Tape.Content {
		case tape.ContentVolume:
			return job.End(), nil
		case tape.ContentOther:
			if err := run.Drive().Erase(ctx, status.Tape.Cartridge); err != nil {
				return job.Outcome{}, err
			}
		}
		c.Tapes = c.Tapes[:len(c.Tapes)-1]
		return job.Continue(), run.Save(c, nil)
	case job.StepWrite:
		v, wait, err := c.mount(ctx, run, tape.ReadWrite)
		if v == nil {
			return wait, err
		}
		// The tape can be ahead of the checkpoint by one file.
		if _, err := v.Stat(fileName(c.Next)); err == nil {
			c.Next++
		}
		run.Progress(job.Amount{Files: int64(c.Next)}, job.Amount{Files: int64(p.Files)})
		return job.Continue(), errors.Join(v.Unmount(), run.Save(c, nil))
	default:
		return job.Continue(), nil
	}
}

func (volumes) Look(_ context.Context, r job.Record, _ tape.DriveInfo, status tape.Status) (job.Sight, error) {
	switch {
	case status.Tape == nil:
		return job.NotYet, nil
	case r.Wait.Reason == job.ReasonBlankTape && status.Tape.Content == tape.ContentBlank, status.Tape.Cartridge == r.Wait.Tape:
		return job.Right, nil
	}
	return job.Wrong, nil
}

func (volumes) Cleanup(context.Context, job.Record) error { return nil }

// person inserts the tape that the job asks for.
type person struct {
	t      *testing.T
	shelf  *fake.Shelf
	drive  *fake.Drive
	blanks int
	tapes  map[string]*fake.Tape // by cartridge
}

func (p *person) help(j *job.Job) {
	p.t.Helper()
	status, err := p.drive.Status(p.t.Context())
	if j.State != job.Waiting || err != nil || status.State != tape.StateNoTape {
		return
	}
	switch j.Wait.Reason {
	case job.ReasonTape:
		insert(p.t, p.drive, p.tapes[j.Wait.Tape])
	case job.ReasonBlankTape:
		p.blanks++
		blank, err := p.shelf.AddTape(fake.TapeOptions{ID: fmt.Sprintf("tape-%d", p.blanks), Generation: 5, Capacity: 1_000_000})
		if err != nil {
			p.t.Fatal(err)
		}
		insert(p.t, p.drive, blank)
		if err := p.drive.Load(p.t.Context()); err != nil {
			p.t.Fatal(err)
		}
		if status, err = p.drive.Status(p.t.Context()); err != nil {
			p.t.Fatal(err)
		}
		p.tapes[status.Tape.Cartridge] = blank
	}
}

// finish helps until the job has ended.
func (p *person) finish(r *rig, id int64) *job.Job {
	p.t.Helper()
	for range 500 {
		jobtest.Settle()
		j := r.get(id)
		if j.State.Finished() {
			return j
		}
		p.help(j)
		if err := sleep(p.t.Context(), 5*time.Second); err != nil {
			p.t.Fatal(err)
		}
	}
	p.t.Fatalf("the job does not end: %+v\n%s", r.get(id), r.log)
	return nil
}

// wantEachFileOnce checks that the five files are on the tapes, each on one.
func (p *person) wantEachFileOnce() {
	p.t.Helper()
	var all []string
	for _, tp := range p.tapes {
		if err := errors.Join(p.drive.Eject(), p.drive.TakeOut(), p.drive.Insert(tp), p.drive.Load(p.t.Context())); err != nil {
			p.t.Fatal(err)
		}
		v, err := p.drive.Mount(p.t.Context(), tape.ReadOnly)
		if err != nil {
			p.t.Fatalf("mount %s: %v", tp.ID(), err)
		}
		files, err := v.List(p.t.Context())
		if err := errors.Join(err, v.Unmount()); err != nil {
			p.t.Fatal(err)
		}
		for _, f := range files {
			all = append(all, f.Path)
		}
	}
	slices.Sort(all)
	if got := strings.Join(all, " "); got != "file-0 file-1 file-2 file-3 file-4" {
		p.t.Errorf("the tapes have the files %s", got)
	}
}

func withVolumes(t *testing.T, f func(t *testing.T, r *rig, p *person, id int64)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		shelf := newShelf(t)
		drive, err := shelf.AddDrive(fake.DriveOptions{Serial: "HU1", Generation: 5, Speed: 100})
		if err != nil {
			t.Fatal(err)
		}
		r := start(t, storetest.New(t), one(volumes{}), drive)
		j, err := r.Queue(t.Context(), job.Spec{Kind: "test", Params: json.RawMessage(`{"Files": 5, "Size": 300000}`)})
		if err != nil {
			t.Fatal(err)
		}
		f(t, r, &person{t: t, shelf: shelf, drive: drive, tapes: map[string]*fake.Tape{}}, j.ID)
	})
}

func TestAJobOverTwoTapes(t *testing.T) {
	withVolumes(t, func(t *testing.T, r *rig, p *person, id int64) {
		// Pause after the second file, with another tape in the drive meanwhile.
		for r.get(id).State != job.Running || r.get(id).Progress.Done.Files < 1 {
			p.help(r.get(id))
			time.Sleep(3 * time.Second)
			jobtest.Settle()
		}
		r.must(r.Pause, id)
		time.Sleep(5 * time.Minute)
		if j := r.wantState(id, job.Paused); j.Progress.Done.Files != 2 {
			t.Errorf("paused after %d files", j.Progress.Done.Files)
		}
		if err := errors.Join(p.drive.Eject(), p.drive.TakeOut()); err != nil {
			t.Fatalf("the paused job has not left the drive: %v", err)
		}
		foreign := insertBlank(t, p.shelf, p.drive, "foreign")
		r.must(r.Resume, id)
		time.Sleep(time.Minute)
		if j := r.wantState(id, job.Waiting); j.Wait.Reason != job.ReasonTape {
			t.Errorf("the job waits for %+v", j.Wait)
		}

		j := p.finish(r, id)
		if want := "format:done write:done verify:done format:done write:done verify:done"; j.State != job.Done || stepStates(j) != want {
			t.Errorf("the job is %s with %s", j.State, stepStates(j))
		}
		if len(p.tapes) != 2 {
			t.Errorf("the job used %d tapes, want 2", len(p.tapes))
		}
		p.wantEachFileOnce()
		if err := errors.Join(p.drive.Eject(), p.drive.TakeOut(), p.drive.Insert(foreign), p.drive.Load(t.Context())); err != nil {
			t.Fatal(err)
		}
		if status, err := p.drive.Status(t.Context()); err != nil || status.Tape.Content != tape.ContentBlank {
			t.Errorf("the other tape is not blank any more: %+v, %v", status.Tape, err)
		}
	})
}

// Only the drive loses its power. The job waits for it and goes on, also if the
// user has paused it in the meantime.
func TestTheDriveIsGoneForAWhile(t *testing.T) {
	t.Parallel()
	for _, phase := range []fake.SyncPhase{fake.BeforeIndex, fake.AfterIndex} {
		for _, pause := range []bool{false, true} {
			t.Run(fmt.Sprint(phase, pause), func(t *testing.T) {
				t.Parallel()
				withVolumes(t, func(t *testing.T, r *rig, p *person, id int64) {
					p.drive.PowerOffAtSync(2, phase)
					for r.get(id).State != job.Waiting || r.get(id).Wait.Reason != job.ReasonDrive {
						p.help(r.get(id))
						time.Sleep(3 * time.Second)
						jobtest.Settle()
					}
					time.Sleep(10 * time.Minute)
					r.wantState(id, job.Waiting)
					if pause {
						r.must(r.Pause, id)
						r.must(r.Resume, id)
						r.wantState(id, job.Queued)
					}
					p.drive.PowerOn()
					if j := p.finish(r, id); j.State != job.Done {
						t.Errorf("the job is %s:\n%s", j.State, r.log)
					}
					p.wantEachFileOnce()
				})
			})
		}
	}
}

// The power goes out at every sync, for the drive and the server together, once
// just before the tape has the new index and once just after.
func TestAPowerCutAtEverySync(t *testing.T) {
	t.Parallel()
	for _, phase := range []fake.SyncPhase{fake.BeforeIndex, fake.AfterIndex} {
		for n := 1; n <= 5; n++ {
			t.Run(fmt.Sprint(phase, n), func(t *testing.T) {
				t.Parallel()
				withVolumes(t, func(t *testing.T, r *rig, p *person, id int64) {
					var found *store.Store
					p.drive.OnPowerOff(func() { found = storetest.AfterCrash(t, r.store) })
					p.drive.PowerOffAtSync(n, phase)
					for found == nil {
						p.help(r.get(id))
						time.Sleep(3 * time.Second)
						jobtest.Settle()
						if j := r.get(id); j.State.Finished() && found == nil {
							t.Fatalf("the power was not cut, and the job is %s", j.State)
						}
					}
					r.Stop()
					p.drive.PowerOn()

					r = start(t, found, one(volumes{}), p.drive)
					if j := p.finish(r, id); j.State != job.Done || j.Progress.Done.Files != 5 {
						t.Errorf("the job is %s after %+v:\n%s", j.State, j.Progress, r.log)
					}
					p.wantEachFileOnce()
				})
			})
		}
	}
}
