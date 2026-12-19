package e2e

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/api"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

// report describes everything that can explain why a scenario failed: the jobs with
// their steps and logs, the drives, the tapes, and the end of the log of the server.
// It never fails, because it is called after a failure.
func (s *scenario) report() string {
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	line("the state at %s:", time.Now().UTC().Format(time.DateTime))

	jobs, err := ask[struct {
		Items []api.Job `json:"items"`
	}](s, "/api/v1/jobs?limit=20")
	if err != nil {
		line("\nthe application does not answer: %v", err)
	}
	for _, j := range jobs.Items {
		b.WriteString("\n" + describeJob(j))
		log, err := ask[[]api.JobLogLine](s, jobPath(j.ID)+"/log")
		if err != nil {
			line("  no log: %v", err)
		}
		for _, l := range log {
			line("  %s %s", l.At.Format(time.TimeOnly), l.Text)
		}
	}

	known, _ := ask[[]api.Drive](s, "/api/v1/drives") // the error is the same as for the jobs
	line("")
	for _, d := range s.drives {
		line("%s", describeDrive(d, known))
	}
	for _, t := range s.shelf.Tapes() {
		line("%s", describeTape(t))
	}
	line("\nthe log of the server:\n%s", &s.log)
	return b.String()
}

// ask is get without the end of the test.
func ask[T any](s *scenario, path string) (result T, err error) {
	answer, err := s.process.request(http.MethodGet, path, nil)
	if err != nil {
		return result, err
	}
	return decode[T](answer)
}

func describeJob(j api.Job) string {
	var b strings.Builder
	fmt.Fprintf(&b, "job %d, %s %q: %s", j.ID, j.Kind, j.Title, j.State)
	if j.Drive != "" {
		fmt.Fprintf(&b, " on %s", j.Drive)
	}
	if len(j.Tapes) > 0 {
		fmt.Fprintf(&b, " with %s", strings.Join(j.Tapes, ", "))
	}
	if j.Wait != nil {
		fmt.Fprintf(&b, ", waits for %s %s", j.Wait.Reason, j.Wait.Tape)
	}
	b.WriteString("\n")
	for _, step := range j.Steps {
		fmt.Fprintf(&b, "  step %s: %s %s\n", step.Name, step.State, step.Detail)
	}
	if p := j.Progress; p != nil {
		fmt.Fprintf(&b, "  progress: %d of %d bytes, %d of %d files\n", p.DoneBytes, p.TotalBytes, p.FilesDone, p.FilesTotal)
	}
	return b.String()
}

func describeDrive(d *drive, known []api.Drive) string {
	text := d.id + ": "
	if !d.PoweredOn() {
		text += "switched off, "
	}
	for _, k := range known {
		if k.ID != d.id {
			continue
		}
		text += "the application says " + string(k.State)
		if k.Job != nil {
			text += fmt.Sprintf(" with job %d", *k.Job)
		}
		if k.Loaded != nil {
			text += fmt.Sprintf(" and the tape %+v", *k.Loaded)
		}
		if len(k.TapeAlerts) > 0 {
			text += ", alerts: " + strings.Join(k.TapeAlerts, ", ")
		}
		return text
	}
	return text + "the application does not know it"
}

func describeTape(t *fake.Tape) string {
	state := t.State()
	text := fmt.Sprintf("%s: %s, %s", t.ID(), state.Generation, state.Content)
	if state.Volume.Name != "" {
		text += fmt.Sprintf(" %q", state.Volume.Name)
	}
	switch {
	case state.Ejected:
		text += ", ejected from " + state.Drive
	case state.Drive != "":
		text += ", in " + state.Drive
	}
	if state.Faulty {
		text += ", with a fault"
	}
	if state.Content != tape.ContentVolume {
		return text
	}
	files, err := t.Files()
	if err != nil {
		return text + ", " + err.Error()
	}
	text += fmt.Sprintf(", %d files", len(files))
	for i, f := range files {
		if i == 20 {
			return text + "\n  and so on"
		}
		text += fmt.Sprintf("\n  block %d: %s, %d bytes", f.Position.Block, f.Path, f.Size)
	}
	return text
}
