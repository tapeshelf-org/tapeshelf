package checking

import (
	"slices"
	"strings"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// A check learns a file that only an interrupted session has written. No index of an unmount has it, so a power cut
// during the next session could take it, although it counts. So the tape gets no more files, and nothing mounts it for
// writing again. It makes no difference whether the tape comes with its tab open or closed.
func TestACheckClosesATapeThatWasNotUnmounted(t *testing.T) {
	t.Parallel()
	for _, arrives := range []string{"open", "closed"} {
		t.Run(arrives, func(t *testing.T) {
			with(t, func(t *testing.T, r *rig) {
				tp, number := r.tape(1, all)
				r.insert(nil)
				jobtest.NotUnmounted(t, r.shelf, tp, func(h *jobtest.Hand) {
					h.Put("late/file", r.known("a/1").ModTime, []byte("synced, and never unmounted"))
					r.must(h.Volume.Sync())
				})
				r.unlisted(number)
				closeTab := func() { r.must(tp.SetWriteProtected(true)) }
				if arrives == "closed" {
					closeTab()
				}
				r.insert(tp)
				id := r.queue(number)
				if arrives == "open" {
					r.until(id, job.Waiting)
					r.insert(nil)
					closeTab()
					r.insert(tp)
				}
				r.until(id, job.Done)
				r.wantPassed(number)

				one := r.tapeOf(number)
				if !one.Full || one.CanGetMore() || one.Unlisted || one.Suspect {
					t.Errorf("after the check, the tape is %+v", one)
				}
				if f := r.at("late/file")["late/file"]; len(f.Locations) != 1 || !f.Locations[0].Readable {
					t.Errorf("the file is %+v", f)
				}
				r.says(id, "Nothing shows that T001 was unmounted properly after the last write", "So T001 is closed: it gets no more files", "T001 was read back, 10 files. Nothing is wrong. T001 gets no more files, ")
				if n := strings.Count(r.lines(id), "So T001 is closed"); n != 1 {
					t.Errorf("the log says %d times that the tape is closed", n)
				}
				if files, err := tp.Files(); err != nil || !slices.ContainsFunc(files, func(f tape.File) bool { return f.Path == "late/file" }) {
					t.Errorf("the tape has %v, %v", files, err)
				}
			})
		})
	}
}
