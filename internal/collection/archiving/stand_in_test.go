package archiving

import (
	"fmt"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/pipeline"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// spoils are the ways in which a file cannot be read as the last scan has found it, with what the log says.
var spoils = map[string]struct {
	says string
	do   func(r *rig, file string, real pipeline.Source) pipeline.Source
}{
	"changed": {"It was changed while it was read", func(r *rig, file string, real pipeline.Source) pipeline.Source {
		r.rewrite(file, " has changed before it is read")
		return real
	}},
	"changing": {"It was changed while it was read", func(r *rig, file string, real pipeline.Source) pipeline.Source {
		return faulty{Source: real, read: func() error { r.rewrite(file, " has changed while it is read"); return nil }}
	}},
	"gone": {"It is not there any more", func(r *rig, file string, real pipeline.Source) pipeline.Source {
		if err := os.Remove(r.path(file)); err != nil && !os.IsNotExist(err) {
			r.t.Error(err)
		}
		return real
	}},
	"unreadable": {"It could not be read", func(_ *rig, _ string, real pipeline.Source) pipeline.Source {
		return faulty{Source: real, read: func() error { return pipeline.ErrUnreachable }}
	}},
	"forbidden": {"tapeshelf may not read it", func(_ *rig, _ string, real pipeline.Source) pipeline.Source {
		return faulty{Source: real, open: func() error { return fs.ErrPermission }}
	}},
}

// rewrite gives a file another content and another time. A goroutine of the pipeline can call it.
func (r *rig) rewrite(file, content string) {
	at := time.Now().Add(time.Second)
	if err := os.WriteFile(r.path(file), []byte(file+content), 0o600); err != nil {
		r.t.Error(err)
	}
	if err := os.Chtimes(r.path(file), at, at); err != nil {
		r.t.Error(err)
	}
}

// spoil spoils files at the moment when the job gets to them. kinds has a name of spoils for each.
func (r *rig) spoil(kinds map[string]string) {
	r.source = func(file string, real pipeline.Source) pipeline.Source {
		if s, ok := spoils[kinds[file]]; ok {
			return s.do(r, file, real)
		}
		return real
	}
}

// Of files with the same content, a snapshot job reads one. If that does not work, it reads another one,
// so that only files are left out of which nobody has the content any more.
func TestAnotherFileStandsIn(t *testing.T) {
	t.Parallel()
	for copy, says := range map[int]string{1: "is not in the snapshot", 2: "of the snapshot is not on T101"} {
		t.Run(fmt.Sprintf("copy %d", copy), func(t *testing.T) {
			with(t, 1000, func(t *testing.T, r *rig) { r.anotherStandsIn(copy, says) })
		})
	}
}

// anotherStandsIn writes a copy of a snapshot while files cannot be read. says is what the log has then.
func (r *rig) anotherStandsIn(copy int, missing string) {
	spoiled, lost := map[string]string{}, map[string]string{}
	for how := range spoils {
		// Files in a folder go into packs, and those beside the folders are written by themselves.
		for _, name := range []string{"docs/%s/" + how, "docs/%s-" + how} {
			first, second := fmt.Sprintf(name, "a"), fmt.Sprintf(name, "b")
			r.put(first, 20_000)
			same := must(os.ReadFile(r.path(first)))
			r.write(second, same)
			r.write(fmt.Sprintf(name, "c"), same)
			spoiled[first] = how
			if how != "unreadable" { // too many of these in a row are a broken disk
				spoiled[second] = how
			}
		}
		// Nothing has this content any more.
		r.put("docs/a/none-"+how, 901)
		r.write("docs/c/none-"+how, must(os.ReadFile(r.path("docs/a/none-"+how))))
		for _, name := range []string{"docs/a/none-" + how, "docs/c/none-" + how} {
			spoiled[name], lost[name] = how, spoils[how].says
		}
	}
	r.docs(collection.SnapshotChanges{})
	r.scan()
	r.wait(time.Minute)
	r.insert(r.blank())
	were := r.onNAS()
	var id int64
	if copy == 1 {
		r.spoil(spoiled)
		id = r.queueSnapshot()
		r.finish(id)
	} else {
		r.keeps(2)
		r.takes()
		r.spoil(spoiled)
		id = r.copies(r.blank())
		r.says(1, were)
	}
	r.says(copy, were, slices.Collect(maps.Keys(lost))...)
	log := r.lines(id)
	for name, says := range lost {
		if !strings.Contains(log, fmt.Sprintf("“%s” %s. %s.", name, missing, says)) {
			r.t.Errorf("the log does not say why %s is missing", name)
		}
	}
	if n := strings.Count(log, missing); n != len(lost) {
		r.t.Errorf("the log names %d files, want %d:\n%s", n, len(lost), log)
	}
	if copy > 1 {
		return
	}
	r.compare("docs")

	r.source = nil
	next := r.takes()
	r.says(1, next)
}

// The job is interrupted before it gets to the file that stands in, and while it writes that one. The next call
// has to know that the content is still missing, although it has dealt with the files around it.
func TestInterruptedWhileAnotherFileStandsIn(t *testing.T) {
	t.Parallel()
	type interruption struct {
		how, at string
		spool   int64
	}
	var all []interruption
	for _, how := range []string{"restart", "power cut", "cancel", "pause"} {
		for _, at := range []string{"docs/4", "docs/5"} {
			all = append(all, interruption{how, at, 0}, interruption{how, at, 5_000_000})
		}
	}
	for _, tt := range cases(all, all[2], all[4], all[7], all[10], all[13]) {
		how, at, spool := tt.how, tt.at, tt.spool
		t.Run(fmt.Sprintf("%s at %s with a spool of %d", how, at, spool), func(t *testing.T) {
			withSpool(t, 20, spool, func(t *testing.T, r *rig) {
				r.put("docs/1", 250_000)
				for _, name := range []string{"docs/2", "docs/3", "docs/4", "docs/6"} {
					r.put(name, 200_000)
				}
				r.write("docs/5", must(os.ReadFile(r.path("docs/1"))))
				r.docs(collection.SnapshotChanges{})
				r.scan()
				r.wait(time.Minute)
				r.insert(r.blank())
				were := r.onNAS()
				there := make(chan struct{}, 100)
				r.source = func(file string, real pipeline.Source) pipeline.Source {
					switch file {
					case "docs/1":
						return spoils["changed"].do(r, file, real)
					case at:
						return faulty{Source: real, open: func() error { there <- struct{}{}; return nil }}
					}
					return real
				}
				id := r.queueSnapshot()
				select {
				case <-there:
				case <-time.After(3 * time.Hour):
					t.Fatalf("the job never reads %s\n%s", at, r.lines(id))
				}
				r.wait(10 * time.Second)
				if s := r.get(id).State; s != job.Running {
					t.Fatalf("the job is %s", s)
				}
				switch how {
				case "restart":
					r.stop()
					r.start(r.store)
				case "power cut":
					r.start(r.cutPower())
					r.until(id, "stopped")
					r.answer(id, problem.Continue)
				case "cancel":
					must(r.engine.Cancel(t.Context(), id))
					r.until(id, "cancelled")
					were, id = r.onNAS(), r.queueSnapshot()
				case "pause":
					must(r.engine.Pause(t.Context(), id))
					r.until(id, "paused")
					must(r.engine.Resume(t.Context(), id))
				}
				r.finish(id)
				if how == "cancel" {
					// The new job has found the change of docs/1, and it changes once more.
					r.says(1, were, "docs/1")
				} else {
					r.says(1, were)
				}
				r.compare("docs")
			})
		})
	}
}

// The tape ends while a file is written that stands in for another one, or before that.
func TestTapeEndsWhileAnotherFileStandsIn(t *testing.T) {
	t.Parallel()
	type ending struct {
		how   string
		end   int64
		tapes int
	}
	var all []ending
	for how := range endings(nil) {
		for _, end := range []int64{500_000, 750_000} {
			all = append(all, ending{how, end, 1}, ending{how, end, 3})
		}
	}
	for _, tt := range cases(all, ending{"full", 750_000, 1}, ending{"full", 750_000, 3}, ending{"full without warning", 500_000, 3}, ending{"damaged", 750_000, 3}) {
		how, end, tapes := tt.how, tt.end, tt.tapes
		t.Run(fmt.Sprintf("%s at %d with %d tapes", how, end, tapes), func(t *testing.T) {
			with(t, 1000, func(t *testing.T, r *rig) {
				r.put("docs/0", 100)
				r.chained(tapes)
				tp := r.blank()
				r.insert(tp)
				r.takes()
				r.put("docs/1", 250_000)
				for _, name := range []string{"docs/2", "docs/3", "docs/5"} {
					r.put(name, 200_000)
				}
				r.write("docs/4", must(os.ReadFile(r.path("docs/1"))))
				r.scan()
				r.wait(time.Minute)
				were := r.onNAS()
				r.must(endings(tp)[how](end))
				r.spoil(map[string]string{"docs/1": "gone"})
				id := r.queueSnapshot()
				r.finish(id)
				r.says(1, were)
				if log := r.lines(id); strings.Contains(log, "is not in the snapshot") {
					t.Errorf("the log is\n%s", log)
				}
				if how != "damaged" && tapes > 1 { // then a full copy has some of it once more
					r.compare("docs")
				}
			})
		})
	}
}

// The tape turns out to have less room than the job has planned with, so the last files go on the next tape of the
// chain. Another file with the content of one that failed is among them, or it is not.
func TestLessRoomWhenAnotherFileStandsIn(t *testing.T) {
	t.Parallel()
	for _, twin := range []string{"docs/3", "docs/7"} {
		t.Run(twin, func(t *testing.T) {
			with(t, 20, func(t *testing.T, r *rig) {
				r.put("docs/0", 100)
				r.chained(3)
				tp := r.blank()
				r.insert(tp)
				r.takes()
				r.put("docs/1", 200_000)
				for _, name := range []string{"docs/2", "docs/4", "docs/5", "docs/6"} {
					r.put(name, 250_000)
				}
				r.write(twin, must(os.ReadFile(r.path("docs/1"))))
				r.scan()
				r.wait(time.Minute)
				were := r.onNAS()
				r.spoil(map[string]string{"docs/1": "forbidden"})
				id := r.queueSnapshot()
				r.until(id, job.StepWrite)
				r.wait(20 * time.Second)
				must(r.engine.Pause(t.Context(), id))
				r.until(id, "paused")
				r.stop()
				r.change(tp, func(v tape.Volume) error { return create(v, "something else", strings.Repeat("x", 900_000)) })
				r.insert(tp)
				r.start(r.store)
				must(r.engine.Resume(t.Context(), id))
				r.finish(id)
				r.says(1, were)
				log := r.lines(id)
				if strings.Contains(log, "is not in the snapshot") || !strings.Contains(log, "T001 has no room for all of the snapshot. What is there stays") {
					t.Errorf("the log is\n%s", log)
				}
				on := r.compare("docs")
				if want := map[string]int{"docs/3": 4, "docs/7": 3}[twin]; on["T001"].claimed != want {
					t.Errorf("T001 has %d files, want %d", on["T001"].claimed, want)
				}
			})
		})
	}
}

// A file has another content, but the same size and the same time. The snapshot has it like that, and the other
// file that had the same content as it was. If the tape has no room for both, the snapshot does not end there.
func TestContentChangesUnseenAndAnotherFileStandsIn(t *testing.T) {
	t.Parallel()
	for _, before := range []int{100_000, 1_080_000} {
		t.Run(fmt.Sprintf("%d before", before), func(t *testing.T) {
			with(t, 1000, func(t *testing.T, r *rig) {
				r.put("docs/0", before)
				r.chained(3)
				r.insert(r.blank())
				r.takes()
				r.put("docs/1", 350_000)
				r.write("docs/2", must(os.ReadFile(r.path("docs/1"))))
				r.scan()
				r.wait(time.Minute)
				r.replace("docs/1", 350_000, true)
				id := r.queueSnapshot()
				were := r.onNAS()
				r.finish(id)
				r.says(1, were)
				r.compare("docs")
				if n := len(r.tapes()); before == 100_000 && n != 1 || before > 100_000 && n != 2 {
					t.Errorf("there are %d tapes\n%s", n, r.lines(id))
				}
			})
		})
	}
}

// An archive has the same rule. There, a file that has changed is written as it is now, and the others with its old
// content are written too.
func TestAnotherFileStandsInForAnArchive(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		spoiled := map[string]string{}
		for how := range spoils {
			for _, name := range []string{"g/%s-" + how + "/small", "g/%s-" + how + "/large"} {
				first := fmt.Sprintf(name, "a")
				size := 900
				if strings.HasSuffix(name, "large") {
					size = 60_000
				}
				r.put(first, size)
				r.write(fmt.Sprintf(name, "b"), must(os.ReadFile(r.path(first))))
				spoiled[first] = how
			}
		}
		g := r.collect("g")
		r.scan()
		r.wait(time.Minute)
		r.insert(r.blank())
		r.spoil(spoiled)
		id := r.queue(g)
		r.finish(id)
		if w := r.waiting(g); len(w) > 0 {
			t.Errorf("%v wait\n%s", w, r.lines(id))
		}
		r.compare(g)
		r.described(g)
	})
}

// The tape of an archive ends before another file could stand in. The next tape gets that one, and
// the job does not try the file again that could not be read.
func TestTapeOfAnArchiveEndsBeforeAnotherFileStandsIn(t *testing.T) {
	t.Parallel()
	for how := range endings(nil) {
		t.Run(how, func(t *testing.T) {
			with(t, 1000, func(t *testing.T, r *rig) {
				r.put("g/1/large", 100_000)
				for _, name := range []string{"g/2/large", "g/3/large", "g/5/large"} {
					r.put(name, 200_000)
				}
				r.write("g/4/large", must(os.ReadFile(r.path("g/1/large"))))
				r.put("g/0/large", 90_000)
				r.write("g/6/large", must(os.ReadFile(r.path("g/0/large"))))
				g := r.collect("g")
				r.scan()
				r.wait(time.Minute)
				tp := r.blank()
				r.insert(tp)
				r.must(endings(tp)[how](450_000))
				r.spoil(map[string]string{"g/0/large": "forbidden", "g/1/large": "forbidden", "g/6/large": "gone"})
				id := r.queue(g)
				r.finish(id)
				if w := r.waiting(g); !slices.Equal(w, []string{"g/0/large", "g/6/large"}) {
					t.Errorf("%v wait", w)
				}
				r.compare(g)
				r.described(g, "T001")
				log := r.lines(id)
				for name, says := range map[string]string{"g/0/large": "tapeshelf may not read it.", "g/1/large": "tapeshelf may not read it.", "g/6/large": "It is not there any more."} {
					if strings.Count(log, "“"+name+"” was not written and goes on waiting. "+says) != 1 {
						t.Errorf("the log does not say once why %s waits", name)
					}
				}
				if len(r.tapes()) != 2 || t.Failed() {
					t.Errorf("there are %d tapes, and the log is\n%s", len(r.tapes()), log)
				}
			})
		})
	}
}
