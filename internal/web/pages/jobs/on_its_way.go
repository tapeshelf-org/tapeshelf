package jobs

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// This file has the way of the files to a tape: design/screens/JobsBars.html. Everything about when the
// tape starts comes from job.Buffer, which has it from the rules by which it does.

// computerOf is the computer with the drive of a job, or "" if that is the server.
func computerOf(j job.Job, list []drives.Drive) string {
	if i := slices.IndexFunc(list, func(d drives.Drive) bool { return d.Serial == j.Drive }); i >= 0 {
		return list[i].Computer
	}
	return ""
}

// collects reports whether files are collected for a job, and the tape stands still until enough are there.
func collects(j job.Job) bool {
	return CurrentStep(j).Name == job.StepWrite && j.Buffer != nil && !j.Buffer.Runs && j.Progress != nil && j.Progress.Total.Bytes > 0 &&
		(j.State == job.Running || j.State == job.Pausing)
}

// again reports whether the tape has run already.
func again(j job.Job) bool { return j.Progress.Done.Bytes > 0 || j.Buffer.Stops > 0 }

// tapeStarts says when the tape starts, or that nobody knows.
func tapeStarts(j job.Job) string {
	if in, ok := j.Buffer.StartsIn(); ok {
		about := ""
		if in > 0 {
			about = format.About(in)
		}
		return copy.JobStartsIn(about, again(j))
	}
	if s := j.Buffer.Starts; s > 0 {
		return copy.JobStartsWith(format.Bytes(s), again(j))
	}
	return copy.JobCollectsFirst(again(j))
}

// startsAt is such as "about 21:17", or "" if nobody can say.
func startsAt(j job.Job, now time.Time) string {
	if in, ok := j.Buffer.StartsIn(); ok {
		return format.AboutAt(now.Add(in), now)
	}
	return ""
}

func waitsOnPurpose(j job.Job, now time.Time) string {
	if !j.Quiet.IsZero() {
		return copy.JobQuietFor(format.Duration(now.Sub(j.Quiet))) + "."
	}
	return copy.JobDriveWaitsFor(startsAt(j, now))
}

// fromNAS reports whether a job gets its files from the NAS. The others copy a tape.
func fromNAS(j job.Job) bool {
	return j.Kind == collection.WriteJob || j.Kind == collection.SnapshotJob || j.Kind == collection.SnapshotCopyJob
}

// onItsWay says what a job that writes a tape does next, and how far its files are. The jobs that write
// nothing, and those that wait for something else than files, keep the simple bar.
func (c *CardVM) onItsWay(j job.Job, left app.JobTime, computer string, now time.Time) {
	step := CurrentStep(j).Name
	if !slices.ContainsFunc(j.Steps, func(s job.Step) bool { return s.Name == job.StepWrite }) || step != job.StepWrite && step != job.StepVerify {
		return
	}
	if working(j) {
		c.State = stepWork(step)
	}
	if j.Cancelling || j.Progress == nil || j.Progress.Total.Bytes <= 0 {
		return
	}
	w := way{j: j, left: left, now: now, where: copy.JobInStaging, fill: ui.FillAccent}
	if computer != "" {
		w.where = copy.JobThere(computer)
	}
	if tapes := j.PresentTapes(); len(tapes) > 0 {
		w.tape = tapes[len(tapes)-1] // a copy reads the first one
	}
	switch {
	case j.State == job.Running, j.State == job.Pausing:
	case j.State == job.Waiting && j.Wait != nil && j.Wait.Reason == job.ReasonSource && !j.Wait.Since.IsZero() && step == job.StepWrite:
		// The instruction below says which folder it is, and that the job goes on by itself.
		w.fill, w.left = ui.FillGrey, app.JobTime{}
		c.Next, c.Meters = copy.JobQuietSince(format.At(j.Wait.Since, now)), []ui.MeterProps{w.onTape()}
	default:
		return
	}
	for i := range c.Steps {
		c.Steps[i].ShowBar = false // its bar is above
	}
	if j.State == job.Waiting {
		return
	}
	running := j.State == job.Running
	switch {
	case step == job.StepVerify:
		c.Next, c.Why, c.Meters = copy.JobCompared(w.percent(), w.remains(left.Verify)), copy.JobWhyCompare, []ui.MeterProps{w.compared()}
		return
	case !j.Quiet.IsZero():
		if running {
			c.State, c.Tone = copy.JobWaitsForFiles, ui.Warn
		}
		c.Next, c.Why = copy.JobQuietFor(format.Duration(now.Sub(j.Quiet))), copy.JobWhyQuiet
	case collects(j):
		if running {
			c.State = copy.JobCollecting
		}
		c.Next, c.Why = tapeStarts(j), w.why()
	default:
		c.Next, c.Why = copy.JobOnTapeNow(w.percent(), w.remains(left.Write)), w.writes()
	}
	if j.Buffer != nil {
		c.Meters = append(c.Meters, w.collected())
		if collects(j) {
			for i := range c.Steps {
				if c.Steps[i].State == ui.StepCurrent {
					c.Steps[i].Title = copy.JobCollectStep(w.tape)
				}
			}
		}
		if n := j.Buffer.Stops; n > 0 {
			c.Stops = copy.JobStops(n, format.CountOf(n, "time", "times"))
		}
	}
	c.Meters = append(c.Meters, w.onTape())
}

// way has what the bars of a job are made from.
type way struct {
	j           job.Job
	left        app.JobTime
	now         time.Time
	where, tape string
	fill        ui.Fill // of what is on the tape
}

func (w way) percent() string { return strconv.Itoa(w.done()) + "%" }

func (w way) done() int { return format.Percent(w.j.Progress.Done.Bytes, w.j.Progress.Total.Bytes) }

// remains is "about 6 min left", or "" if nobody knows.
func (w way) remains(t time.Duration) string {
	if t <= 0 {
		t = w.j.Progress.Remaining
	}
	if t <= 0 {
		return ""
	}
	return copy.JobLeft(format.About(t))
}

// why explains the wait for the tape.
func (w way) why() string {
	b, p := w.j.Buffer, w.j.Progress
	full := b.Starts > 0 && b.Starts >= b.Room
	text := copy.JobWhyCollect(fromNAS(w.j), b.Starts > 0 && p.Done.Bytes+b.Starts >= p.Total.Bytes, full)
	if again(w.j) {
		text = copy.JobWhyAgain(full)
	}
	if b.Starts == 0 {
		text += " " + copy.JobStartNotKnown
	}
	return text
}

// writes explains the tape that runs.
func (w way) writes() string {
	p, b := w.j.Progress, w.j.Buffer
	if p.Rate <= 0 {
		return ""
	}
	if b == nil {
		return w.arrives(p.Rate) + "."
	}
	text := copy.JobToTape(format.Rate(p.Rate))
	arrived, ok := b.ArrivedIn(p.Total.Bytes)
	switch needs := time.Duration(float64(p.Total.Bytes-p.Done.Bytes) / float64(p.Rate) * float64(time.Second)); {
	case !ok:
	case arrived <= needs:
		text += " " + copy.JobEnough(w.where)
	default:
		text += " " + copy.JobNotEnough
	}
	return text
}

// arrives is "62 MB/s from the NAS".
func (w way) arrives(rate int64) string {
	if fromNAS(w.j) {
		return copy.JobRateFromNAS(format.Rate(rate))
	}
	return format.Rate(rate)
}

// collected is what waits for the tape. If the job is larger than the buffer, the bar is the buffer, and
// otherwise the job.
func (w way) collected() ui.MeterProps {
	b, p := w.j.Buffer, w.j.Progress
	fill := ui.FillBlue
	if !w.j.Quiet.IsZero() {
		fill = ui.FillGrey
	}
	var m ui.MeterProps
	var amount []string
	before, all := int64(0), b.Room
	if p.Total.Bytes > b.Room {
		m.Name, amount = copy.JobBuffer(w.where), []string{copy.JobBufferFull(format.BytesOf(b.Waiting, b.Room))}
		m.Parts = []ui.MeterPart{{Pct: format.Percent(b.Waiting, b.Room), Fill: fill}}
	} else {
		m.Name, amount = copy.JobCollected(w.where), []string{format.BytesOf(b.Arrived, p.Total.Bytes)}
		before, all = p.Done.Bytes, p.Total.Bytes
		if p.Done.Bytes > 0 {
			m.Parts = append(m.Parts, ui.MeterPart{Pct: w.done(), Fill: ui.FillDim})
			if b.Waiting > 0 {
				amount = append(amount, copy.JobWaitForTape(format.Bytes(b.Waiting)))
			}
		}
		m.Parts = append(m.Parts, ui.MeterPart{Pct: max(0, format.Percent(b.Arrived, p.Total.Bytes)-w.done()), Fill: fill})
	}
	if b.Rate > 0 && b.Arrived < p.Total.Bytes {
		amount = append(amount, w.arrives(b.Rate))
	}
	m.Amount = strings.Join(amount, " · ")
	if b.Starts > 0 && !b.Runs {
		at := ""
		if w.j.Quiet.IsZero() { // otherwise nobody knows when
			at = startsAt(w.j, w.now)
		}
		m.Mark = &ui.MeterMark{Pct: format.Percent(before+b.Starts, all), Text: copy.JobMark(at, again(w.j))}
	}
	return m
}

func (w way) onTape() ui.MeterProps {
	p := w.j.Progress
	m := ui.MeterProps{Name: copy.JobOnTape(w.tape), Parts: []ui.MeterPart{{Pct: w.done(), Fill: w.fill}}}
	amount := []string{format.BytesOf(p.Done.Bytes, p.Total.Bytes)}
	if t := w.left.Write; t > 0 && w.j.Quiet.IsZero() && (w.j.Buffer == nil || w.j.Buffer.Runs || startsAt(w.j, w.now) != "") {
		amount = append(amount, copy.JobDoneAt(format.AboutAt(w.now.Add(t), w.now)))
	}
	m.Amount = strings.Join(amount, " · ")
	return m
}

func (w way) compared() ui.MeterProps {
	p := w.j.Progress
	m := ui.MeterProps{Name: copy.JobReadFrom(w.tape), Parts: []ui.MeterPart{{Pct: w.done(), Fill: ui.FillGreen}}}
	amount := []string{format.BytesOf(p.Done.Bytes, p.Total.Bytes)}
	if p.Rate > 0 {
		amount = append(amount, format.Rate(p.Rate))
	}
	m.Amount = strings.Join(amount, " · ")
	return m
}
