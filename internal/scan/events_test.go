package scan

import (
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/events"
)

// Each collection in which a scan has found something new gets one event, before the one that
// says that the scan is done. One that stayed the same gets none.
func TestEventsAboutCollections(t *testing.T) {
	test(t, func(r *rig) {
		r.mkdir("b", "c")
		r.source("second", "b")
		r.source("third", "c")
		sub := r.Bus.Subscribe()
		defer sub.Close()
		for _, step := range []struct {
			name   string
			change func()
			want   []string
		}{
			{"new files", func() { r.write("a/x=one", "a/y=two", "a/1/z=three", "b/x=four", "c/x=five") }, []string{"all", "second", "third"}},
			{"nothing", func() {}, nil},
			{"another content", func() { r.write("a/y=another") }, []string{"all"}},
			{"a file is gone", func() { r.remove("a/y") }, []string{"all"}},
			{"a file has moved to another collection", func() { r.rename("a/x", "b/moved") }, []string{"all", "second"}},
			{"only the time is another one", func() { r.touch("b/x", old.Add(time.Hour)) }, nil},
			{"a share is gone", func() { r.fault("c", syscall.EIO) }, nil},
			{"a new file, and the user cancels the scan later", func() {
				r.fault("c", nil)
				r.write("c/new=six")
				r.touch("b/x", old.Add(2*time.Hour))
				r.nas.onOpen = func(string) {
					r.nas.onOpen = nil
					_, err := r.Cancel(r.t.Context())
					r.must(err)
				}
			}, []string{"third"}},
		} {
			step.change()
			r.scan()
			settle()
			var got []string
			for more := true; more; {
				select {
				case m := <-sub.C:
					switch e := m.Event.(type) {
					case events.CollectionUpdated:
						got = append(got, e.Collection)
					case events.ScanDone:
						got = append(got, "done")
					}
				default:
					more = false
				}
			}
			if want := append(step.want, "done"); !slices.Equal(got, want) {
				t.Errorf("%s: the events are %q, want %q", step.name, got, want)
			}
		}
	})
}
