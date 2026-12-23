package jobs

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"github.com/tapeshelf-org/tapeshelf/internal/app"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/format"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/internal/web/ui"
)

// What Overview and Collections say about the job of a collection, next to its name.

// TitleIn is the title of a job on the row of its collection, which has the name already:
// "PS5: 2 new items → Vol. 3" is "2 new items → Vol. 3" there. A title that does not begin
// with the name, such as "Copy 2 of PS5 Vol. 2", stays as it is.
func TitleIn(title, collection string) string {
	rest, ok := strings.CutPrefix(title, collection)
	if !ok || collection == "" {
		return title
	}
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return ""
	}
	for _, separator := range []string{":", "·"} {
		if after, ok := strings.CutPrefix(rest, separator); ok {
			return strings.TrimSpace(after)
		}
	}
	return title // the name only begins like that of the collection, as "PS5" for "PS"
}

// Work says what a job that has begun is doing or what it waits for, in one or two words: StateOf,
// and while it runs a word for its step. Overview, Collections, What changed and the settings of
// the drives say this about a job. serial is the drive that the page is about, or "": one of two drives can only read.
func Work(j job.Job, serial string) (state string, tone ui.Tone) {
	state, tone = StateOf(j)
	if !working(j) {
		return state, tone
	}
	if OnlyReads(j, serial) {
		return copy.JobReading, tone
	}
	return cmp.Or(stepWork(CurrentStep(j).Name), state), tone
}

// stepWork is "" between two steps.
func stepWork(step string) string {
	switch step {
	case job.StepSummary:
		return copy.JobAsking
	case job.StepPrepare, job.StepPlan:
		return copy.JobPreparing
	case job.StepFormat:
		return copy.JobFormatting
	case job.StepRead:
		return copy.JobReading
	case job.StepWrite:
		return copy.JobWriting
	case job.StepVerify:
		return copy.JobReadingBack
	case job.StepFinalize:
		return copy.JobFinishing
	case job.StepClean:
		return copy.JobCleaning
	}
	return ""
}

// WorkNow is Work for the line of a collection: "Writing now".
func WorkNow(j job.Job) (state string, tone ui.Tone) {
	state, tone = Work(j, "")
	if working(j) {
		state = copy.JobNow(state)
	}
	return state, tone
}

// WorkDone is WorkNow with how much is done, if anybody can say: "Writing now · 62%".
func WorkDone(j job.Job) (state string, tone ui.Tone) {
	state, tone = WorkNow(j)
	if percent := DonePart(j); percent != "" {
		state = copy.JobAt(state, percent)
	}
	return state, tone
}

// LinkOf leads to a job from the line of its collection: to the page about the tape if it waits for
// one, or else to the page Jobs.
func LinkOf(j job.Job) ui.Link {
	if WaitsForTape(j) {
		return ui.Link{Label: copy.OverviewInsertTape, Href: routes.JobInsertTape(j.ID)}
	}
	return ui.Link{Label: copy.OverviewOpenJob, Href: routes.Jobs()}
}

// DonePart is how much of the current step a job has done, such as "62%", or "" if nobody can
// say. Between two steps, the progress is still that of the step before, so there is none.
// While a job asks the exporter, the bytes are those of the step after it.
func DonePart(j job.Job) string {
	p, step := j.Progress, CurrentStep(j).Name
	if p == nil || p.Total.Bytes <= 0 || step == "" || working(j) && step == job.StepSummary {
		return ""
	}
	return strconv.Itoa(format.Percent(p.Done.Bytes, p.Total.Bytes)) + "%"
}

// Left says how long a job that works still takes, such as "about 6 min left, then read-back",
// or "" if nobody can say.
func Left(j job.Job) string {
	p := j.Progress
	if !working(j) || DonePart(j) == "" || p.Remaining <= 0 {
		return ""
	}
	left := copy.JobLeft(format.About(p.Remaining))
	if slices.ContainsFunc(j.Steps, func(s job.Step) bool { return s.Name == job.StepVerify && s.State == job.StepPending }) {
		left += copy.OverviewThenReadBack
	}
	return left
}

// NeedsBlank says whether a copy of a volume is not made because there is no blank tape for it.
// due are the copies that no job makes, with the reason.
func NeedsBlank(due []app.CopyDue, collectionID string, v library.Volume, number int) bool {
	return slices.ContainsFunc(due, func(n app.CopyDue) bool {
		return n.Collection == collectionID && n.Copy == number && n.Reason == collection.NotBlank &&
			slices.ContainsFunc(v.Copies, func(c library.Copy) bool { return c.Tape != "" && c.Tape == n.From.ID })
	})
}

func working(j job.Job) bool { return j.State == job.Running && !j.Cancelling }
