package archiving

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/pipeline"
	"github.com/tapeshelf-org/tapeshelf/internal/plan"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// full says for each tape of a collection whether the registry has it as closed.
func (r *rig) full(slug string) string {
	r.t.Helper()
	var all []string
	for _, known := range r.tapes() {
		if known.Collection != slug {
			continue
		}
		text := known.ID + " open"
		if known.Full {
			text = known.ID + " full"
		}
		all = append(all, text)
	}
	return strings.Join(all, ", ")
}

// rules changes the rules of a collection.
func (r *rig) rules(slug string, set collection.ArchiveChanges) {
	r.t.Helper()
	c := must(r.collections.Get(r.t.Context(), slug))
	must(r.collections.Update(r.t.Context(), slug, c.Version, collection.Changes{Archive: &set}))
}

// wantAll fails the test unless everything is archived and nothing is wrong.
func (r *rig) wantAll(slug string, old ...string) map[string]onTape {
	r.t.Helper()
	if w := r.waiting(slug); len(w) > 0 {
		r.t.Errorf("%v wait", w)
	}
	found := r.compare(slug)
	r.described(slug, old...)
	r.wholeItems(slug, nil)
	return found
}

// One job writes as many tapes as it takes. It says at which one it is, and asks for the next
// one only when the one before is read back and described.
func TestSeveralVolumes(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.known()
		for n := range 9 {
			r.put(fmt.Sprintf("g/%d/a", n), 500_000)
		}
		g := r.collect("g")
		r.scan()
		id := r.queue(g)
		for n := 1; n <= 3; n++ {
			j := r.untilNext(id)
			var numbers []string
			for i := 1; i <= n; i++ {
				numbers = append(numbers, fmt.Sprintf("T%03d", i))
			}
			if j.TapeIndex != n || j.TapeCount != 3 || !slices.Equal(j.Tapes, numbers) || j.Title != fmt.Sprintf("g: 3 new items → Vol. %d", n) || j.Progress.Total.Bytes != 1_500_000 {
				t.Errorf("the job is %+v with %+v", j, j.Progress)
			}
			if w := r.waiting(g); len(w) != 9-3*(n-1) {
				t.Errorf("before tape %d, %v wait", n, w)
			}
			// Overview adds both up to say how many blank tapes it takes.
			tapes := r.tapesNow()
			tapes.Capacity = r.capacity
			if more, blank, err := r.collections.TapesForWaiting(t.Context(), tapes); err != nil || blank.Promised != 1 || more != 3-n {
				t.Errorf("before tape %d, the job was promised %d and %d more are needed, %v", n, blank.Promised, more, err)
			}
			r.described(g)
			r.compare(g)
			r.insert(r.blank())
			r.follow(id, func(j *job.Job) bool { return !asksForBlank(j) })
		}
		j := r.until(id, "done")
		if j.TapeIndex != 3 || j.TapeCount != 3 || len(j.Tapes) != 3 {
			t.Errorf("in the end, the job is %+v", j)
		}
		for number, found := range r.wantAll(g) {
			if found.claimed != 3 {
				t.Errorf("%s has %+v", number, found)
			}
		}
		if log := r.lines(id); !strings.Contains(log, "Archived 3 files, 1.5 MB, on T003.") {
			t.Errorf("the log is\n%s", log)
		}
	})
}

// A volume is closed when a write leaves no more than the threshold, and stays closed.
func TestClosing(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.put("g/0/a", 500_000)
		g := r.collect("g")
		keep, gaps := int64(1_100_000), true
		r.rules(g, collection.ArchiveChanges{KeepOpenAbove: &keep, FillGaps: &gaps})
		r.scan()
		first := r.blank()
		r.insert(first)
		r.until(r.queue(g), "done")
		if got := r.full(g); got != "T001 open" {
			t.Errorf("after the first job: %s", got)
		}
		r.put("g/1/a", 500_000)
		r.scan()
		r.until(r.queue(g), "done")
		if got := r.full(g); got != "T001 full" {
			t.Errorf("after the second job: %s", got)
		}
		if f := must(ontape.Open(t.Context(), shelved{first})); !f.Full {
			t.Error("the tape does not say that it is full")
		}

		// Another setting does not open it again.
		keep = 0
		r.rules(g, collection.ArchiveChanges{KeepOpenAbove: &keep})
		r.put("g/2/a", 10_000)
		r.scan()
		before := r.print(first)
		if j := r.finish(r.queue(g)); fmt.Sprint(j.Tapes) != "[T002]" || r.print(first) != before {
			t.Errorf("the job has used %v", j.Tapes)
		}
		r.wantAll(g)
	})
}

// The description takes room too. If that closes the volume, the tape says so as well.
func TestDescriptionClosesTheVolume(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.put("g/0/a", 500_000)
		r.put("other/0/a", 500_000)
		g, other := r.collect("g"), r.collect("other")
		r.scan()
		r.insert(r.blank())
		r.until(r.queue(g), "done")
		left := r.tapes()[0].Usage.Free
		keep := left + 1 // right before the description, there is more
		r.rules(other, collection.ArchiveChanges{KeepOpenAbove: &keep})
		tp := r.blank()
		r.insert(tp)
		r.until(r.queue(other), "done")
		if f := must(ontape.Open(t.Context(), shelved{tp})); !f.Full || r.full(other) != "T002 full" {
			t.Errorf("the tape says %t, and the registry %s", f.Full, r.full(other))
		}
		r.wantAll(other)
	})
}

// Without filling gaps, the older volume is closed when the next one begins, and not before.
func TestGaps(t *testing.T) {
	t.Parallel()
	for _, fill := range cases([]bool{true, false}, false) {
		t.Run(fmt.Sprint(fill), func(t *testing.T) {
			t.Parallel()
			with(t, 1000, func(t *testing.T, r *rig) {
				for n, size := range []int{900_000, 1_500_000, 600_000, 100_000} {
					r.put(fmt.Sprintf("g/%d/a", n), size)
				}
				g := r.collect("g")
				r.rules(g, collection.ArchiveChanges{FillGaps: &fill})
				r.scan()
				r.insert(r.blank())
				id := r.queue(g)
				r.untilNext(id)
				want, files := "T001 open", map[string]int{"T001": 3, "T002": 1}
				if got := r.full(g); got != want {
					t.Errorf("before the second tape: %s", got)
				}
				r.finish(id)
				if !fill {
					want, files = "T001 full, T002 full, T003 open", map[string]int{"T001": 1, "T002": 1, "T003": 2}
					if !strings.Contains(r.lines(id), "Nothing more is written to T001, because g Vol. 2 begins.") {
						t.Errorf("the log is\n%s", r.lines(id))
					}
				}
				if got := r.full(g); !strings.HasPrefix(got, want) {
					t.Errorf("after the job: %s", got)
				}
				for number, found := range r.wantAll(g) {
					if found.claimed != files[number] {
						t.Errorf("%s has %d files", number, found.claimed)
					}
				}
			})
		})
	}
}

// big has a collection with a file that takes two tapes and an item after it.
func (r *rig) big() (slug string, size int) {
	r.t.Helper()
	size = 2_400_000
	return r.bigOf(size), size
}

func (r *rig) bigOf(size int) (slug string) {
	r.t.Helper()
	r.put("g/big.iso", size)
	r.item("g/small")
	slug = r.collect("g")
	r.scan()
	return slug
}

// A file that is larger than a tape goes on as many as it takes, and other items follow its
// last part. Its parts, one after the other, are the file.
func TestLargeFile(t *testing.T) {
	t.Parallel()
	for _, known := range cases([]bool{true, false}, true) {
		t.Run(fmt.Sprint(known), func(t *testing.T) { t.Parallel(); largeFile(t, known) })
	}
}

func largeFile(t *testing.T, known bool) {
	with(t, 1000, func(t *testing.T, r *rig) {
		title, count := "g: 2 new items → Vol. 1", 1 // a real tape has room for all that
		if known {
			r.known()
			title, count = "g: 1 new item → Vol. 1", 3
		}
		size := 4_300_000
		g := r.bigOf(size)
		id := r.queue(g)
		if j := r.untilNext(id); j.Title != title || j.TapeCount != count {
			t.Errorf("the job is %+v", j)
		}
		r.insert(r.blank())
		r.until(id, "verify")
		if j := r.untilNext(id); j.TapeIndex != 2 || len(r.waiting(g)) != 1+4 {
			t.Errorf("after the first tape, the job is %+v, and %v wait", j, r.waiting(g))
		}
		j := r.finish(id)
		found := r.wantAll(g)
		if len(j.Tapes) != 3 || found["T001"].pieces < 40 || found["T003"].claimed-found["T003"].pieces != 2 {
			t.Errorf("the job has used %v, and they have %+v", j.Tapes, found)
		}
		if got := r.full(g); got != "T001 full, T002 full, T003 open" {
			t.Errorf("the registry has %s", got)
		}
		if log := r.lines(id); !strings.Contains(log, "T001 has 1.8 MB of a file that is larger than a tape now. That counts as archived when a tape has the rest.") ||
			!strings.Contains(log, "Archived 5 files") {
			t.Errorf("the log is\n%s", log)
		}
		// The names alone are enough to put it together.
		var whole []byte
		for _, tp := range r.shelf.Tapes() {
			for _, f := range must(tp.Files()) {
				if strings.HasPrefix(f.Path, "g/big.iso.part-") {
					if want := fmt.Sprintf("g/big.iso.part-%015d", len(whole)); f.Path != want {
						t.Fatalf("the next part is %s, want %s", f.Path, want)
					}
					whole = append(whole, must(tp.ReadFile(f.Path))...)
				}
			}
		}
		if len(whole) != size || sha256.Sum256(whole) != sha256.Sum256(must(os.ReadFile(r.path("g/big.iso")))) {
			t.Error("the parts are not the file")
		}
	})
}

// A file whose name a tape cannot hold is always in a pack, and a pack is never split. So such a
// file that is larger than a tape is reported, like a folder of that size: it is never written,
// does not count as waiting for the threshold, and everything else is written.
func TestUnstorableNameLargerThanATape(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.known()
		const odd = "g/a name\x01that LTFS refuses.iso" // a control character
		r.put(odd, 3*capacity)
		r.item("g/small")
		g := r.collect("g")
		r.setThreshold(g, 160_000) // the small item has 153,700 bytes
		r.scan()
		tapes := r.tapesNow()
		tapes.Capacity = capacity
		planned := func(when string, want string) {
			t.Helper()
			p := must(r.collections.Plan(t.Context(), g, tapes, false))
			var tooLarge []string
			for _, i := range p.TooLarge {
				tooLarge = append(tooLarge, strings.TrimPrefix(i.Path, r.nas+"/"))
			}
			if got := fmt.Sprintf("%s %d, too large %q", p.Plan.Reason, p.Plan.Waiting, tooLarge); got != want {
				t.Errorf("%s: the plan is %s, want %s", when, got, want)
			}
		}
		planned("before the job", fmt.Sprintf("too_little 153700, too large [%q]", odd))
		r.setThreshold(g, 150_000)
		planned("with a lower threshold", fmt.Sprintf("enough 153700, too large [%q]", odd))
		r.insert(r.blank()) // before the job, or it may ask for a tape already, and finish gives it another one
		id := r.queue(g)
		j := r.finish(id)
		if len(j.Tapes) != 1 || !strings.Contains(r.lines(id), "1 item of g cannot be written, because no tape has room for it as a whole.") {
			t.Errorf("the job has written %v:\n%s", j.Tapes, r.lines(id))
		}
		for _, tp := range r.shelf.Tapes() {
			for _, f := range must(tp.Files()) {
				if f.Size > capacity/2 {
					t.Errorf("%s is on the tape, with %d bytes", f.Path, f.Size)
				}
			}
		}
		if waiting := r.waiting(g); !slices.Equal(waiting, []string{odd}) {
			t.Errorf("after the job, %q wait", waiting)
		}
		planned("after the job", fmt.Sprintf("nothing 0, too large [%q]", odd))
		if _, err := r.engine.Queue(t.Context(), Spec(g, true)); err == nil || !strings.Contains(err.Error(), "larger than a tape") {
			t.Errorf("another job is added: %v", err)
		}
	})
}

// The large file changes at different moments. What was written of it before is worthless, so
// it begins again, and nothing claims to have it meanwhile.
func TestLargeFileChanges(t *testing.T) {
	t.Parallel()
	const file = "g/big.iso"
	for _, tt := range []struct {
		name  string
		step  string // of the second tape
		keep  bool   // its size and its time
		says  string
		tapes int
	}{
		// The job reads it again before it takes the next tape.
		{"between two tapes", "", false, "Reading “g/big.iso” once before it is written.", 1 + 2},
		// Nobody can see it before the last piece.
		{"between two tapes, with the same time", "", true, "Its content is not what the last scan has read, although its size and its time are the same.", 2},
		{"during the write", "write", false, "“g/big.iso” was not written to its end and goes on waiting. It was changed while it was read.", 2},
	} {
		if !thorough && tt.step != "" {
			continue
		}
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			with(t, 200, func(t *testing.T, r *rig) {
				g, size := r.big()
				r.insert(r.blank())
				id := r.queue(g)
				r.untilNext(id)
				switch {
				case tt.keep:
					r.replace(file, size, true)
				case tt.step == "":
					r.replace(file, size+1000, false)
				default:
					var once sync.Once
					r.source = func(name string, real pipeline.Source) pipeline.Source {
						if d, ok := real.(pipeline.Disk); ok && name == file && d.Offset > 2_000_000 {
							once.Do(func() { r.replace(file, size+1000, false) })
						}
						return real
					}
				}
				j := r.finish(id)
				if log := r.lines(id); !strings.Contains(log, tt.says) {
					t.Errorf("the log is\n%s", log)
				}
				r.compare(g)
				r.described(g)
				if !tt.keep && tt.step == "" {
					if len(j.Tapes) != tt.tapes {
						t.Errorf("the job has used %v", j.Tapes)
					}
					r.wantAll(g)
					return
				}
				if w := r.waiting(g); len(w) != 1 || w[0] != file {
					t.Errorf("after the job, %v wait", w)
				}
				// The next job reads it, also without a scan.
				r.finish(r.queue(g))
				r.wantAll(g)
			})
		})
	}
}

// Nobody has read the large file yet. The job does that first, without a tape, and a pause
// costs no more than a piece.
func TestHashOfALargeFile(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		r.known()
		r.tune = func(o *pipeline.Options) { o.Buffer, o.Block = 200_000, 10_000 }
		r.kind.tune = r.tune
		g, size := r.big()
		r.replace("g/big.iso", size+5000, false)
		var mu sync.Mutex
		var id int64
		opened := map[string]int{}
		r.source = func(file string, real pipeline.Source) pipeline.Source {
			return faulty{Source: real, open: func() error {
				mu.Lock()
				defer mu.Unlock()
				opened[file]++
				if opened[file] == 20 {
					must(r.engine.Pause(t.Context(), id))
					time.Sleep(5 * time.Second) // until the job knows that
				}
				return nil
			}}
		}
		blank := r.blank()
		r.insert(blank)
		mu.Lock()
		id = r.queue(g)
		mu.Unlock()
		j := r.until(id, "paused")
		if current(j).Name != job.StepPlan || j.Progress.Done.Bytes == 0 || j.Progress.Total.Bytes != int64(size+5000) || blank.State().Volume.UUID != "" {
			t.Errorf("the job is %s with %+v", summary(j), j.Progress)
		}
		must(r.engine.Resume(t.Context(), id))
		r.until(id, "format")
		mu.Lock()
		// One more time only to look at it, in each call.
		if n := opened["g/big.iso"]; n > 50+10 {
			t.Errorf("the file was opened %d times", n)
		}
		mu.Unlock()
		r.finish(id)
		r.wantAll(g)
	})
}

// The large file cannot be read. The job leaves it and writes the others.
func TestLargeFileThatCannotBeRead(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name    string
		from    int64 // the first piece that cannot be read
		changed bool
		says    string
		left    int // how many pieces of it the tapes have afterwards
	}{
		{"when its hash is made", 5, true, "“g/big.iso” goes on waiting. It could not be read.", 0},
		{"at the first piece", 0, false, "“g/big.iso” was not written to its end and goes on waiting. It could not be read.", 0},
		{"later", 6, false, "“g/big.iso” was not written to its end and goes on waiting. It could not be read.", 6},
		{"on the second tape", 50, false, "“g/big.iso” was not written to its end and goes on waiting. It could not be read.", 51},
	} {
		if !thorough && tt.name != "when its hash is made" && tt.name != "on the second tape" {
			continue
		}
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			with(t, 1000, func(t *testing.T, r *rig) {
				g, size := r.big()
				if tt.changed {
					r.replace("g/big.iso", size+5000, false)
				}
				r.known()
				r.source = func(file string, real pipeline.Source) pipeline.Source {
					if d := real.(pipeline.Disk); file != "g/big.iso" || d.Length == 1 || d.Offset < tt.from*plan.Piece(capacity) {
						return real
					}
					return faulty{Source: real, open: func() error { return errors.New("input/output error") }}
				}
				r.insert(r.blank())
				id := r.queue(g)
				r.finish(id)
				found := r.compare(g)
				if w := r.waiting(g); len(w) != 1 || w[0] != "g/big.iso" || !strings.Contains(r.lines(id), tt.says) {
					t.Errorf("%v wait, and the log is\n%s", w, r.lines(id))
				}
				pieces := 0
				for _, f := range found {
					pieces += f.pieces
					if len(f.unknown) > 0 {
						t.Errorf("the tapes have %+v", found)
					}
				}
				if pieces != tt.left {
					t.Errorf("the tapes have %d pieces, want %d", pieces, tt.left)
				}
				r.described(g)
				r.source = nil
				r.finish(r.queue(g))
				r.wantAll(g)
			})
		})
	}
}

// A tape ends in the middle of the large file. Only the piece in hand is lost.
func TestTapeEndsInALargeFile(t *testing.T) {
	t.Parallel()
	for _, what := range cases([]string{"full", "full without warning", "damaged"}, "full without warning", "damaged") {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			with(t, 1000, func(t *testing.T, r *rig) {
				g, _ := r.big()
				tp := r.blank()
				r.must(endings(tp)[what](1_000_000))
				r.insert(tp)
				id := r.queue(g)
				r.untilNext(id)
				found := r.compare(g)["T001"]
				// After damage, what came since the last sync is lost too.
				least := (1_000_000 - 200_000) / int(plan.Piece(capacity))
				if what == "damaged" {
					least -= capacity / 20 / int(plan.Piece(capacity))
				}
				if found.pieces < least || len(r.waiting(g)) != 5 {
					t.Errorf("the tape has %+v, want at least %d pieces, and %v wait", found, least, r.waiting(g))
				}
				if log := r.lines(id); !strings.Contains(log, "The rest of “g/big.iso” and everything after it waits for the next tape.") {
					t.Errorf("the log is\n%s", log)
				}
				r.finish(id)
				if w := r.waiting(g); len(w) > 0 {
					t.Errorf("%v wait", w)
				}
				r.compare(g)
			})
		})
	}
}

// A piece on the tape is not what was written. It does not count, and neither do those after
// it. The file goes on from there.
func TestWrongPiece(t *testing.T) {
	t.Parallel()
	with(t, 100, func(t *testing.T, r *rig) {
		g, _ := r.big()
		tp := r.blank()
		r.insert(tp)
		id := r.queue(g)
		r.until(id, "verify")
		names := []string{}
		for _, f := range must(tp.Files()) {
			if strings.HasPrefix(f.Path, "g/big") {
				names = append(names, f.Path)
			}
		}
		r.must(tp.Corrupt(names[len(names)-3], 10))
		r.untilNext(id)
		if found := r.compare(g)["T001"]; found.pieces != len(names)-3 || len(found.unknown) > 0 {
			t.Errorf("the tape has %+v of %d pieces", found, len(names))
		}
		r.described(g)
		r.finish(id)
		r.wantAll(g)
	})
}

// A job is cancelled at different steps while it is at the second tape. The next one goes on
// there, and nothing is written twice. A cancel in the last step waits until the tape describes
// what counts on it, because no other job may come back to it.
func TestCancelOnTheSecondTape(t *testing.T) {
	t.Parallel()
	for _, step := range cases([]string{"plan", "waiting", "format", "write", "verify", "finalize"}, "write", "finalize") {
		t.Run(step, func(t *testing.T) {
			t.Parallel()
			with(t, 100, func(t *testing.T, r *rig) {
				size := 4_300_000 // so a third tape follows
				g := r.bigOf(size)
				var mu sync.Mutex
				var read int64
				r.source = func(file string, real pipeline.Source) pipeline.Source {
					if file == "g/big.iso" {
						real = counted{real, func(n int) { mu.Lock(); defer mu.Unlock(); read += int64(n) }}
					}
					return real
				}
				r.insert(r.blank())
				id := r.queue(g)
				second := func(j *job.Job) bool { return j.TapeIndex == 2 }
				switch step {
				case "plan":
					r.until(id, "finalize")
					r.follow(id, func(j *job.Job) bool { return current(j).Name == "plan" })
				case "waiting":
					r.untilNext(id)
				default:
					r.untilNext(id)
					r.insert(r.blank())
					r.follow(id, func(j *job.Job) bool { return second(j) && j.State == job.Running && current(j).Name == step })
					if step == "write" {
						r.wait(20 * time.Second)
					}
				}
				must(r.engine.Cancel(t.Context(), id))
				r.until(id, "cancelled")
				r.compare(g)
				if w := r.waiting(g); !slices.Contains(w, "g/big.iso") {
					t.Errorf("%v wait", w)
				}
				r.finish(r.queue(g))
				r.wantAll(g)
				mu.Lock()
				defer mu.Unlock()
				// One piece was in hand, and what was read ahead of the tape.
				if most := int64(size) + 4_000_000 + 200_000; read > most {
					t.Errorf("%d bytes were read of a file with %d", read, size)
				}
			})
		})
	}
}

type counted struct {
	pipeline.Source
	tell func(int)
}

func (c counted) Open() (pipeline.Content, error) {
	content, err := c.Source.Open()
	return countedContent{content, c.tell}, err
}

type countedContent struct {
	pipeline.Content
	tell func(int)
}

func (c countedContent) Read(p []byte) (int, error) {
	n, err := c.Content.Read(p)
	c.tell(n)
	return n, err
}

// While the job waits for its second tape, a choice and a scan change what goes on it.
func TestChoiceBetweenTwoVolumes(t *testing.T) {
	t.Parallel()
	with(t, 1000, func(t *testing.T, r *rig) {
		for n := range 6 {
			r.put(fmt.Sprintf("g/%d/a", n), 500_000)
		}
		g := r.collect("g")
		r.scan()
		r.insert(r.blank())
		id := r.queue(g)
		r.untilNext(id)
		r.choose(g, collection.ItemsLater, "g/4")
		if j := r.get(id); j.Title != "g: 2 new items → Vol. 2" || fmt.Sprint(j.Tapes) != "[T001 T002]" || j.TapeIndex != 2 || j.TapeCount != 2 {
			t.Errorf("after the choice, the job is %+v", j)
		}
		r.must(os.RemoveAll(r.path("g/5")))
		r.scan()
		r.finish(id)
		r.wantStatuses(g, "0:on_tape 1:on_tape 2:on_tape 3:on_tape 4:later")
		r.compare(g)
		r.described(g)

		// Nothing is left for the second tape, so the job ends, and its number is free again.
		for n := range 4 {
			r.put(fmt.Sprintf("g/more%d/a", n), 500_000)
		}
		r.scan()
		id = r.queue(g)
		r.until(id, "waiting")
		r.insert(r.tapeOf("T002"))
		r.untilNext(id)
		r.choose(g, collection.ItemsLater, "g/more3", "g/more2")
		j := r.follow(id, func(j *job.Job) bool { return j.State.Finished() })
		if fmt.Sprint(must(r.library.NextNumbers(t.Context(), 1))) != "[T003]" || len(r.waiting(g)) != 0 {
			t.Errorf("the job is %s, and the next number %v", summary(j), must(r.library.NextNumbers(t.Context(), 1)))
		}
	})
}

// tapeOf returns the tape with a number.
func (r *rig) tapeOf(number string) *fake.Tape {
	r.t.Helper()
	for _, known := range r.tapes() {
		for _, tp := range r.shelf.Tapes() {
			if known.ID == number && tp.State().Volume.UUID == known.UUID {
				return tp
			}
		}
	}
	r.t.Fatalf("there is no tape %s", number)
	return nil
}

// After each tape, what is left has to be enough for the next one by itself, unless the user
// does not want to wait.
func TestEnoughForTheNextVolume(t *testing.T) {
	t.Parallel()
	for _, force := range []bool{false, true} {
		t.Run(fmt.Sprint(force), func(t *testing.T) {
			t.Parallel()
			with(t, 1000, func(t *testing.T, r *rig) {
				for n := range 4 {
					r.put(fmt.Sprintf("g/%d/a", n), 500_000)
				}
				g := r.collect("g")
				r.setThreshold(g, 1_000_000)
				r.scan()
				r.insert(r.blank())
				id := must(r.engine.Queue(t.Context(), Spec(g, force))).ID
				want := 1
				if force {
					want = 2
				}
				if j := r.finish(id); len(j.Tapes) != want || j.TapeCount != want {
					t.Errorf("the job has used %v", j.Tapes)
				}
			})
		})
	}
}

// noRoom finds the tapes of which a job says that they keep their old description.
var noRoom = regexp.MustCompile(`(T\d+) has no room for a new manifest\.`)

// Several volumes with the parts of a large file, interrupted at any operation of the drive.
// The tier scale has all of them.
func TestSeveralVolumesInterrupted(t *testing.T) { interruptVolumes(t, 250) }

func interruptVolumes(t *testing.T, every int) {
	t.Parallel()
	var total int
	run := func(t *testing.T, at int, how string) {
		with(t, 200, func(t *testing.T, r *rig) {
			r.put("g/big.iso", 2_300_000)
			r.item("g/small")
			r.put("g/more/a", 1_200_000)
			g := r.collect("g")
			r.scan()
			r.insert(r.blank())
			release := func() {}
			var moment <-chan struct{}
			switch {
			case at == 0:
			case isAfter(how):
				moment, release = r.watch.HoldAfter(at)
			default:
				moment = r.watch.Begins(at)
			}
			id := r.queue(g)
			if at > 0 {
				for there := false; !there; {
					select {
					case <-moment:
						there = true
					case <-time.After(10 * time.Second):
						if j := r.get(id); asksForBlank(j) {
							r.insert(r.blank())
						} else if j.State.Finished() {
							return // there are fewer operations than in the first run
						}
					}
				}
				if !isAfter(how) {
					r.wait(time.Millisecond)
				}
				r.strike(how, release, func() { r.compare(g) })
			}
			j := r.finish(id)
			// A power cut while a tape is described costs room, which a small tape of the tests does
			// not have twice. Then the tape keeps its old description, as the log says.
			var old []string
			for _, m := range noRoom.FindAllStringSubmatch(r.lines(id), -1) {
				old = append(old, m[1])
			}
			for number, found := range r.wantAll(g, old...) {
				if len(found.unknown) > 0 {
					t.Errorf("%s has %v twice", number, found.unknown)
				}
			}
			if at == 0 {
				total = len(r.watch.Operations())
			}
			if t.Failed() {
				t.Fatalf("%s at %d, %v: %s\n%s", how, at, r.watch.Operations()[max(0, at-5):min(at, len(r.watch.Operations()))], summary(j), r.lines(id))
			}
		})
	}
	run(t, 0, "")
	for offset, how := range []string{"drive gone", "server stops", "server killed", "power cut", "power cut afterwards"} {
		if !thorough && (how == "server stops" || how == "power cut") {
			continue // between the other ways
		}
		for at := 1 + offset*every/5; at <= total; at += every {
			t.Run(fmt.Sprintf("%s at %d", how, at), func(t *testing.T) { t.Parallel(); run(t, at, how) })
		}
	}
}

// The files of an item have changed since the last scan. Until the next one, the catalog does not know that the
// tape has what is on the NAS now. The job must not write them to one tape after the other.
func TestChangedSinceTheScan(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		file   string
		size   int
		others []int // sizes of files beside it
		cut    bool  // the power, when the tape is ahead of the catalog
		end    int64
		number string // of the tape that has it
	}{
		"own file":            {file: "g/0/+", size: capacity * 7 / 10, number: "T001"},
		"in a pack":           {file: "g/0/+", size: 20_000, others: slices.Repeat([]int{20_000}, 69), number: "T001"},
		"power cut":           {file: "g/0/+", size: capacity * 7 / 10, cut: true, number: "T001"},
		"item that comes off": {file: "g/0/+", size: 300_000, others: []int{1_000_000}, end: 1_000_000, number: "T002"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			with(t, 1000, func(t *testing.T, r *rig) {
				r.put("g/+first", 50_000)
				r.put(tt.file, tt.size)
				for n, size := range tt.others {
					r.put(fmt.Sprintf("g/0/%d", n), size)
				}
				r.put("g/1/a", capacity*7/10)
				r.put("g/2/a", capacity*7/10)
				g := r.collect("g")
				r.scan()
				r.replace(tt.file, tt.size+20, false)
				for n, size := range tt.others {
					r.replace(fmt.Sprintf("g/0/%d", n), size+20, false)
				}
				tp := r.blank()
				if tt.end > 0 {
					r.must(tp.EndAt(tt.end))
				}
				r.insert(tp)
				var id int64
				if tt.cut {
					var found *store.Store
					id, found = r.cutAtSync(2, g)
					r.start(found)
				} else {
					id = r.queue(g)
				}
				if j := r.finish(id); len(j.Tapes) > 4 {
					t.Errorf("the job has used %v", j.Tapes)
				}
				r.scan()
				if w := r.waiting(g); len(w) > 0 {
					t.Errorf("%v wait", w)
				}
				r.compare(g)
				r.wholeItems(g, nil)
				var on []string
				for _, known := range r.tapes() {
					for _, e := range r.entries(known.Row) {
						if e.File.Path == tt.file {
							on = append(on, known.ID)
						}
					}
				}
				if !slices.Equal(on, []string{tt.number}) {
					t.Errorf("%s is on %v, not on %s", tt.file, on, tt.number)
				}
			})
		})
	}
}
