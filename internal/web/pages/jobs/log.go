package jobs

import (
	"net/http"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/format"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
)

// LogVM is the page with what a finished job has noted.
type LogVM struct {
	Shell layout.ShellVM
	Job   DoneRowVM
	Lines []LogLineVM
}

type LogLineVM struct{ At, Text string }

// Log does not change while somebody looks at it, because only finished jobs lead to it.
func (h *Handler) Log(w http.ResponseWriter, r *http.Request) {
	live := h.live.Page(r)
	j, err := h.app.Job(r.Context(), jobID(r))
	if err != nil {
		live.Fail(w, layout.Jobs, err)
		return
	}
	lines, err := h.app.JobLog(r.Context(), j.ID)
	if err != nil {
		live.Fail(w, layout.Jobs, err)
		return
	}
	late, err := h.app.JobSetbacks(r.Context(), []job.Job{*j})
	if err != nil {
		live.Fail(w, layout.Jobs, err)
		return
	}
	h.render.OK(w, r, Log(newLog(live.Shell(j.Title, layout.Jobs), *j, late[j.ID], lines, h.now())))
}

func newLog(shell layout.ShellVM, j job.Job, late []app.Setback, lines []job.LogLine, now time.Time) LogVM {
	vm := LogVM{Shell: shell, Job: newDoneRow(j, late, now)}
	for _, line := range lines {
		// The names of files from the disk can be in it.
		vm.Lines = append(vm.Lines, LogLineVM{At: format.DateTime(line.At, now), Text: format.Path(line.Text)})
	}
	return vm
}
