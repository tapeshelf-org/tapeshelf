package jobs

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/remote"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

// inWorkshop is the drive of these tests.
var inWorkshop = drives.Drive{
	DriveInfo: tape.DriveInfo{Serial: "HU10427XJK", Vendor: "HP", Model: "Ultrium 3000", Generation: 5, Computer: "workshop"},
	State:     drives.StateBusy, Job: 57, Loaded: &drives.Loaded{Tape: "T008"},
}

// collecting is job 57 at the first state of design/screens/JobsBars.html.
func collecting(change func(*job.Job)) job.Job {
	j := job.Job{
		ID: 57, Kind: "write", Title: "PS5: 2 new items → Vol. 3", Collection: "ps5", State: job.Running, HoldsDrive: true, Drive: inWorkshop.Serial,
		Tapes: []string{"T008"}, TapeIndex: 1, Progress: &job.Progress{Total: job.Amount{Bytes: 96e9, Files: 2}},
		Buffer: &job.Buffer{Arrived: 28e9, Waiting: 28e9, Room: 200e9, Starts: 62e9, Rate: 62e6},
		Steps: []job.Step{
			{Name: job.StepPlan, State: job.StepDone, Detail: "2 new items, 96 GB"},
			{Name: job.StepWrite, State: job.StepRunning, Detail: "Item 1 of 2 is here, collecting the second"},
			{Name: job.StepVerify, State: job.StepPending}, {Name: job.StepFinalize, State: job.StepPending},
		},
	}
	if change != nil {
		change(&j)
	}
	return j
}

func writing(j *job.Job) {
	j.Progress.Done, j.Progress.Rate, j.Progress.Remaining = job.Amount{Bytes: 42e9}, 140e6, 386*time.Second
	j.Buffer = &job.Buffer{Arrived: 74e9, Waiting: 32e9, Room: 200e9, Rate: 62e6, Runs: true}
}

func readingBack(j *job.Job) {
	j.Steps[1].State, j.Steps[2].State, j.Buffer = job.StepDone, job.StepRunning, nil
	j.Progress.Done, j.Progress.Rate, j.Progress.Remaining = job.Amount{Bytes: 38e9}, 138e6, 420*time.Second
}

func larger(j *job.Job) { // than the buffer, which was empty
	j.Progress = &job.Progress{Done: job.Amount{Bytes: 412e9}, Total: job.Amount{Bytes: 630e9}}
	j.Buffer = &job.Buffer{Arrived: 446e9, Waiting: 34e9, Room: 200e9, Starts: 200e9, Rate: 62e6, Stops: 2}
}

func quiet(j *job.Job) {
	j.Quiet, j.Buffer.Rate = golden.Now.Add(-80*time.Second), 0
}

func cardOf(j job.Job, left app.JobTime) CardVM {
	return newRunningCard([]job.Job{j}, []drives.Drive{inWorkshop}, map[int64]app.JobTime{j.ID: left}, nil, golden.Now).Cards[0]
}

// The five states of design/screens/JobsBars.html. The largest text says what happens next and when.
func TestTheWayOfTheFiles(t *testing.T) {
	readBack := 11 * time.Minute
	for _, tt := range []struct {
		name              string
		j                 job.Job
		left              app.JobTime
		state, next, why  string
		bars              []string // name, amount and mark
		drive, driveNotes string
	}{
		{"collecting", collecting(nil), app.JobTime{Write: 1240 * time.Second, Verify: readBack}, "Collecting files", "The tape starts in about 9 min", "stands still on purpose",
			[]string{"Collected on workshop: 28 of 96 GB · 62 MB/s from the NAS | 64: tape starts, about 21:33", "On tape T008: 0 of 96 GB · done about 21:45"},
			"Waits on purpose", "Writes from about 21:33, when enough files are here."},
		{"writing", collecting(writing), app.JobTime{Write: 386 * time.Second, Verify: readBack}, "Writing", "43% on tape, about 6 min left", "What waits on workshop is enough to the end",
			[]string{"Collected on workshop: 74 of 96 GB · 32 GB wait for the tape · 62 MB/s from the NAS", "On tape T008: 42 of 96 GB · done about 21:30"}, "Writing", ""},
		{"reading-back", collecting(readingBack), app.JobTime{Verify: 420 * time.Second}, "Reading back", "39% compared, about 7 min left", "read from it again",
			[]string{"Read back from T008: 38 of 96 GB · 138 MB/s"}, "Reading back", ""},
		{"larger-than-the-buffer", collecting(larger), app.JobTime{Write: 4 * time.Hour, Verify: time.Hour}, "Collecting files", "The tape goes on in about 45 min", "The buffer was empty, so the drive waits until it is full again.",
			[]string{"Buffer on workshop: 34 of 200 GB full · 62 MB/s from the NAS | 100: tape goes on, about 22:09", "On tape T008: 412 of 630 GB · done about Dec 19, 01:25"},
			"Waits on purpose", "Writes from about 22:09, when enough files are here."},
		{"nothing-arrives", collecting(quiet), app.JobTime{Write: time.Hour, Verify: readBack}, "Waiting for files", "Nothing has arrived for 1 min", "The NAS does not answer.",
			[]string{"Collected on workshop: 28 of 96 GB | 64: tape starts here", "On tape T008: 0 of 96 GB"}, "Waits on purpose", "Nothing has arrived for 1 min."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c := cardOf(tt.j, tt.left)
			if c.State != tt.state || c.Next != tt.next || !strings.Contains(c.Why, tt.why) {
				t.Errorf("%q, %q, %q", c.State, c.Next, c.Why)
			}
			if got, want := strings.Join(bars(c), "\n"), strings.Join(tt.bars, "\n"); got != want {
				t.Errorf("the bars are\n%s\nwant\n%s", got, want)
			}
			d := NewDrives([]drives.Drive{inWorkshop}, remote.HubState{}, []job.Job{tt.j}, golden.Now, drivesID).Drives[0]
			if d.State != tt.drive || d.Note != tt.driveNotes {
				t.Errorf("the drive says %q, %q", d.State, d.Note)
			}
			golden.Check(t, "running-card-"+tt.name, RunningCard(RunningCardVM{Cards: []CardVM{c}}))
		})
	}
}

func bars(c CardVM) (all []string) {
	for _, m := range c.Meters {
		text := m.Name + ": " + m.Amount
		if m.Mark != nil {
			text += " | " + strconv.Itoa(m.Mark.Pct) + ": " + m.Mark.Text
		}
		all = append(all, text)
	}
	return all
}

// What nobody knows is not on the page: an older program on the other computer does not say when the
// tape starts, and in the first minute nobody does.
func TestWhatIsNotKnownYet(t *testing.T) {
	for _, tt := range []struct {
		name      string
		change    func(*job.Job)
		left      app.JobTime
		next, why string
		mark      string // "" for none
	}{
		{"nobody knows when", func(j *job.Job) { j.Buffer.Starts = 0 }, app.JobTime{Write: time.Hour}, "Files are collected before the tape starts", "When it does is not known yet.", ""},
		{"nobody knows how fast", func(j *job.Job) { j.Buffer.Rate = 0 }, app.JobTime{}, "The tape starts when 62 GB wait for it", "collects some first", "tape starts here"},
		{"now", func(j *job.Job) { j.Buffer.Waiting = 62e9 }, app.JobTime{}, "The tape starts in a moment", "collects some first", "tape starts, about 21:24"},
		{"everything first", func(j *job.Job) { j.Buffer.Starts = 96e9 }, app.JobTime{}, "The tape starts in about 20 min", "collects all of them first", "tape starts, about 21:42"},
		{"a copy", func(j *job.Job) { j.Kind = "copy" }, app.JobTime{}, "The tape starts in about 9 min", "Files come more slowly than it writes", "tape starts, about 21:33"},
	} {
		c := cardOf(collecting(tt.change), tt.left)
		if c.Next != tt.next || !strings.Contains(c.Why, tt.why) || len(c.Meters) != 2 {
			t.Errorf("%s: %q, %q, %+v", tt.name, c.Next, c.Why, c.Meters)
			continue
		}
		mark := ""
		if m := c.Meters[0].Mark; m != nil {
			mark = m.Text
		}
		if mark != tt.mark {
			t.Errorf("%s: the mark says %q, want %q", tt.name, mark, tt.mark)
		}
		if on := c.Meters[1].Amount; tt.mark == "" && on != "0 of 96 GB" {
			t.Errorf("%s: it says %q", tt.name, on)
		}
	}
	// Everything first has its mark at the end.
	if c := cardOf(collecting(func(j *job.Job) { j.Buffer.Starts = 96e9 }), app.JobTime{}); c.Meters[0].Mark.Pct != 100 {
		t.Errorf("the mark is at %d%%", c.Meters[0].Mark.Pct)
	}
	// Files that come more slowly than the tape takes them do not reach to the end.
	c := cardOf(collecting(func(j *job.Job) { writing(j); j.Buffer.Rate = 20e6 }), app.JobTime{Write: time.Hour})
	if !strings.Contains(c.Why, "When none wait any more, the tape stops") {
		t.Errorf("%q", c.Why)
	}
}

// Without a buffer, the files go to the tape directly, and there is one bar. A job that waits for the share says
// since when nothing has arrived. One that waits for something else, and one that writes nothing, are as before.
func TestCardsWithoutABuffer(t *testing.T) {
	direct := cardOf(collecting(func(j *job.Job) { writing(j); j.Buffer = nil }), app.JobTime{Write: 6 * time.Minute})
	if len(direct.Meters) != 1 || direct.Next != "43% on tape, about 6 min left" || direct.Why != "140 MB/s from the NAS." || direct.Steps[1].ShowBar {
		t.Errorf("%+v", direct)
	}
	waits := collecting(func(j *job.Job) {
		writing(j)
		j.Buffer, j.State, j.Wait = nil, job.Waiting, &job.Wait{Reason: job.ReasonSource, Since: golden.Now.Add(-10 * time.Minute)}
	})
	if c := cardOf(waits, app.JobTime{Write: time.Hour}); c.Next != "Nothing has arrived since 21:14" || len(c.Meters) != 1 || c.Meters[0].Amount != "42 of 96 GB" || c.Meters[0].Parts[0].Fill != ui.FillGrey {
		t.Errorf("%+v", c)
	}
	waits.Wait.Reason = job.ReasonDrive
	if c := cardOf(waits, app.JobTime{}); c.Next != "" || c.Meters != nil || !c.HasProgress {
		t.Errorf("%+v", c)
	}
	check := collecting(func(j *job.Job) {
		j.Kind, j.Buffer, j.Steps = "check", nil, []job.Step{{Name: job.StepVerify, State: job.StepRunning}}
	})
	if c := cardOf(check, app.JobTime{}); c.Next != "" || !c.HasProgress {
		t.Errorf("%+v", c)
	}
}

// Overview and Collections say in a few words that files are collected, and not how much of nothing is written.
func TestCollectingInAFewWords(t *testing.T) {
	j := collecting(nil)
	if state, _ := WorkDone(j); state != "Collecting files now" {
		t.Errorf("%q", state)
	}
	if left := Left(j); left != "the tape starts in about 9 min" {
		t.Errorf("%q", left)
	}
	j.SecondDrive = "reads"
	if state, _ := Work(j, "reads"); state != "Reading" {
		t.Errorf("the drive that reads says %q", state)
	}
}
