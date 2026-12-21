package jobs

import (
	"slices"
	"strconv"
	"strings"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/format"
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
