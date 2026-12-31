package scan

import (
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/storage"
)

// Places of the same disk share a reader; another disk makes progress independently.
func TestBackgroundReadsOneFilePerDisk(t *testing.T) {
	t.Parallel()
	test(t, func(r *rig) {
		t := r.t
		paths := []string{"a/one/x", "a/one/y", "a/two/x", "a/two/y", "a/other/x", "a/other/y"}
		r.mount("a/one", "shared", storage.Local)
		r.mount("a/two", "shared", storage.Network)
		r.mount("a/other", "other", storage.Network)
		gates := map[string]chan struct{}{}
		for i, path := range paths {
			r.write(fmt.Sprintf("%s=%s", path, strings.Repeat("x", i+1)))
			gates[path] = make(chan struct{})
		}
		defer func() {
			for _, gate := range gates {
				select {
				case <-gate:
				default:
					close(gate)
				}
			}
		}()
		r.nas.onOpen = func(path string) { <-gates[path] }
		_, err := r.Start(r.t.Context(), Options{})
		r.must(err)
		settle()
		if s := r.now(); s.State != Idle || s.Result != Complete || s.Unread.Files != int64(len(paths)) {
			t.Fatalf("background reading should follow a complete scan: %+v", s)
		}

		// Keep the other disk blocked while every file on the shared disk is read.
		// At each barrier, all runnable goroutines have reached their next open.
		released := map[string]bool{}
		for step := range 4 {
			r.nas.mu.Lock()
			var shared, other []string
			for path, count := range r.nas.opens {
				if count != 1 {
					t.Errorf("%s opened %d times", path, count)
				}
				if released[path] {
					continue
				}
				if strings.HasPrefix(path, "a/other/") {
					other = append(other, path)
				} else {
					shared = append(shared, path)
				}
			}
			r.nas.mu.Unlock()
			if len(shared) != 1 || len(other) != 1 {
				t.Fatalf("step %d: open files on shared disk %v, other disk %v; want one on each", step, shared, other)
			}
			released[shared[0]] = true
			close(gates[shared[0]])
			settle()
		}
		for _, path := range paths {
			if !released[path] {
				close(gates[path])
			}
		}
		settle()
		if s := r.now(); s.Unread.Files != 0 {
			t.Errorf("unread after release: %+v", s)
		}
		r.nas.mu.Lock()
		defer r.nas.mu.Unlock()
		if len(r.nas.opens) != len(paths) {
			t.Errorf("opened %v, want all %v", r.nas.opens, paths)
		}
	})
}

// An unfinished walk may have seen different folders, but cannot replace the last suggestions.
func TestUnfinishedScanKeepsSuggestions(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"cancel", "interrupt"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			test(t, func(r *rig) {
				t := r.t
				for i := range 12 {
					r.write(fmt.Sprintf("photos/%02d.jpg=%s", i, strings.Repeat("x", 600<<10)))
				}
				r.scan()
				before, err := r.collections.Suggestions(r.t.Context())
				r.must(err)
				if before.ScannedAt == nil || len(before.New) != 1 || before.New[0].Kind != "photos" {
					t.Fatalf("initial suggestions: %+v", before)
				}
				stats, err := r.Catalog.FolderStats(r.t.Context())
				r.must(err)
				r.remove("photos")
				r.write("replacement/one=changed", "z/end=stop here")
				time.Sleep(time.Second)
				release := sync.OnceFunc(r.hold("z"))
				defer release()
				_, err = r.Start(r.t.Context(), Options{})
				r.must(err)
				settle()
				if s := r.now(); s.State != Walking || s.Found.Files != 1 {
					t.Fatalf("the changed folders were not visited before the barrier: %+v", s)
				}
				state, want := Idle, Cancelled
				repeat := func() {}
				if how == "cancel" {
					_, err = r.Cancel(r.t.Context())
					r.must(err)
					release()
					settle()
				} else {
					ended, end := make(chan struct{}), r.end
					go func() { end(); close(ended) }()
					settle()
					release()
					<-ended
					// The repetition gets no further than the scan before.
					repeat = sync.OnceFunc(r.hold("z"))
					defer repeat()
					r.make()
					r.run()
					state, want = Walking, ""
				}
				if s := r.now(); s.State != state || s.Result != want {
					t.Fatalf("unfinished scan: %+v", s)
				}
				after, err := r.collections.Suggestions(r.t.Context())
				r.must(err)
				if !reflect.DeepEqual(after, before) {
					t.Errorf("suggestions changed from %+v to %+v", before, after)
				}
				got, err := r.Catalog.FolderStats(r.t.Context())
				r.must(err)
				if !reflect.DeepEqual(got, stats) {
					t.Errorf("unfinished scan replaced folder statistics: %+v", got)
				}
				repeat()
				settle()
				// Prove the change would affect suggestions once a scan actually ends.
				r.scan()
				after, err = r.collections.Suggestions(r.t.Context())
				r.must(err)
				if reflect.DeepEqual(after, before) || len(after.New) != 0 {
					t.Errorf("completed scan kept obsolete suggestions: %+v", after)
				}
			})
		})
	}
}
