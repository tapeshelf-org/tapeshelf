package e2e

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/api"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/catalog/catalogtest"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/ontape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/paging"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/problem"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

// archive queues the job that writes what waits in a collection now, however little that
// is.
func (s *scenario) archive(collection string) int64 {
	s.t.Helper()
	return s.queue("write", object{"collection": collection, "force": true})
}

// wantArchived checks that a collection has nothing on the NAS that is not on tape, that
// the tapes and the catalog agree, and that the tapes say so themselves.
func (s *scenario) wantArchived(slug string) {
	s.t.Helper()
	s.wantWaiting(slug, 0)
	s.checkTapes()
	s.checkDescribed()
}

// wantWaiting checks how many files of a collection count as not archived.
func (s *scenario) wantWaiting(slug string, files int64) {
	s.t.Helper()
	if got := s.waiting(slug); int64(len(got)) != files {
		s.t.Errorf("%d files of %s wait for a tape, want %d: %q", len(got), slug, files, got)
	}
}

func (s *scenario) waiting(slug string) (paths []string) {
	s.t.Helper()
	for _, f := range s.files(slug) {
		if f.NAS == catalog.Present && catalog.Copies(f.Size, f.Locations) == 0 {
			paths = append(paths, f.Path)
		}
	}
	return paths
}

// files returns everything that the catalog has of a collection.
func (s *scenario) files(slug string) []catalog.File {
	s.t.Helper()
	c, ctx := catalog.New(s.process.store), s.t.Context()
	var all []catalog.Collection
	s.must(s.process.store.ReadTx(ctx, func(q *gen.Queries) (err error) {
		all, err = catalog.In(ctx, q).Collections()
		return err
	}))
	i := slices.IndexFunc(all, func(c catalog.Collection) bool { return c.Slug == slug })
	root, err := c.Folder(ctx, all[i].ID, "")
	s.must(err)
	return catalogtest.All(s.t, 1000, func(p paging.Request) (paging.Page[catalog.File], error) { return c.PresentFiles(ctx, root.ID, p) })
}

// onTape lets ontape read a tape from the shelf without a drive.
type onTape struct{ *fake.Tape }

func (t onTape) Stat(name string) (tape.File, error) {
	files, err := t.Files()
	if i := slices.IndexFunc(files, func(f tape.File) bool { return f.Path == name }); i >= 0 {
		return files[i], nil
	}
	if err == nil {
		err = os.ErrNotExist
	}
	return tape.File{}, err
}

func (t onTape) Open(_ context.Context, name string, offset, length int64) (io.ReadCloser, error) {
	content, err := t.ReadFile(name)
	if err != nil {
		return nil, err
	}
	if length == tape.ToEnd {
		length = int64(len(content)) - offset
	}
	return io.NopCloser(strings.NewReader(string(content[offset : offset+length]))), nil
}

// checkDescribed reads /_tapeshelf/ of every tape that counts, as somebody does who has
// nothing but the tape. The manifest has exactly the files that are there, and what it says
// about them is right.
func (s *scenario) checkDescribed() {
	s.t.Helper()
	known, err := s.library().Tapes(s.t.Context())
	s.must(err)
	for _, k := range known {
		for _, t := range s.shelf.Tapes() {
			if t.State().Volume.UUID == k.UUID && k.Condition == library.OK {
				s.checkDescription(k, t)
			}
		}
	}
}

func (s *scenario) checkDescription(known library.Tape, t *fake.Tape) {
	s.t.Helper()
	ctx := s.t.Context()
	folder, err := ontape.Open(ctx, onTape{t})
	if err != nil {
		s.t.Errorf("%s does not describe itself: %v", known.ID, err)
		return
	}
	s.must(folder.Check(ctx))
	// A volume can be closed when the next one begins, and nobody writes that on its tape.
	if folder.Tape != known.ID || folder.VolumeUUID != known.UUID || folder.Full && !known.Full {
		s.t.Errorf("%s describes itself as %+v", known.ID, folder.Info)
	}
	described, contents := map[string]bool{}, map[string][]byte{}
	s.must(folder.Manifest(ctx, func(l ontape.Line) error {
		described[l.Name] = true
		if contents[l.Name] == nil {
			contents[l.Name], err = t.ReadFile(l.Name)
			s.must(err)
		}
		content := contents[l.Name][l.Offset : l.Offset+l.Length]
		if l.Length == l.Size && l.Kind != ontape.Unknown && sha256.Sum256(content) != l.SHA256 {
			s.t.Errorf("%s: the manifest is wrong about %q", known.ID, l.Path)
		}
		if l.Kind == ontape.Part && sha256.Sum256(content) != l.PartSHA256 {
			s.t.Errorf("%s: the manifest is wrong about the part of %q from %d on", known.ID, l.Path, l.PartOffset)
		}
		if l.Kind != ontape.Unknown && l.VerifiedAt.IsZero() {
			s.t.Errorf("%s: the manifest has %q, which nobody has read back", known.ID, l.Path)
		}
		return nil
	}))
	files, err := t.Files()
	s.must(err)
	there := map[string]bool{}
	for _, f := range files {
		if !ontape.Own(f.Path) {
			there[f.Path] = true
		}
	}
	if !maps.Equal(described, there) {
		s.t.Errorf("%s: the manifest has %v, and the tape %v", known.ID, slices.Sorted(maps.Keys(described)), slices.Sorted(maps.Keys(there)))
	}
}

// steps returns the steps of a job with their states and details.
func steps(j api.Job) string {
	var text strings.Builder
	for _, s := range j.Steps {
		fmt.Fprintf(&text, "%s %s: %s\n", s.Name, s.State, s.Detail)
	}
	return text.String()
}

func (s *scenario) wantLog(job int64, parts ...string) {
	s.t.Helper()
	var all strings.Builder
	for _, l := range get[[]api.JobLogLine](s, jobPath(job)+"/log") {
		all.WriteString(l.Text + "\n")
	}
	for _, p := range parts {
		if !strings.Contains(all.String(), p) {
			s.t.Errorf("the log of job %d has no %q:\n%s", job, p, all.String())
		}
	}
}

func TestFirstWriteToABlankTape(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.nas.games("games", 3)
		games := s.collect("PS5", collection.Archive, "games")
		s.scan()
		tp := s.blank()
		s.insert(tp)
		job := s.archive(games)
		if j := s.job(job); j.Title != "PS5: 3 new items → Vol. 1" || !slices.Equal(j.Tapes, []string{"T001"}) || j.Collection != games {
			t.Errorf("the job is %+v", j)
		}
		s.wait(job, "verify")
		s.wantWaiting(games, 3*21)
		j := s.wait(job, "done")
		if got := steps(j); got != `plan done: 3 new items, 3.4 MB
format done: Formatting the blank tape as T001.
write done: Writing item 3 of 3
verify done: Every new file is read again from the tape
finalize done: Manifest and catalog copy on the tape, catalog backup on the NAS
` {
			t.Errorf("the steps are\n%s", got)
		}
		if name := tp.State().Volume.Name; name != "PS5 Vol. 1" || tp.State().Volume.Barcode != "T00001L5" {
			t.Errorf("the volume is %+v", tp.State().Volume)
		}
		s.wantArchived(games)
		s.wantLog(job, "Archived 61 files")
		// The backup begins after the job has ended.
		s.pass(time.Minute)
		if files, err := os.ReadDir(filepath.Join(s.process.dir, "backup")); err != nil || len(files) == 0 {
			t.Errorf("there is no backup of the catalog: %v", err)
		}
		s.wantHistory(1, 0)
	})
}

// wantHistory checks what the drive is known to have done.
func (s *scenario) wantHistory(tapes int, failed int64) {
	s.t.Helper()
	d := get[[]api.Drive](s, "/api/v1/drives")[0]
	if d.TapesWritten != tapes || d.Reads == nil || d.Reads.Failed != failed || d.Reads.Corrected == nil || *d.Reads.Corrected != 0 {
		s.t.Errorf("the drive wrote %d tapes and read %+v, want %d tapes and %d failed reads", d.TapesWritten, d.Reads, tapes, failed)
	}
}

// collectSmall creates a collection whose volumes stay open on the small tapes of a
// scenario.
func (s *scenario) collectSmall(name string, kind collection.Kind, folders ...string) string {
	s.t.Helper()
	slug := s.collect(name, kind, folders...)
	c := s.collection(slug)
	send[api.Collection](s, http.MethodPatch, "/api/v1/collections/"+slug, object{
		"version": c.Version, "archive": object{"keep_open_above_bytes": 0},
	})
	return slug
}

// written returns the names on a tape, without its description.
func (s *scenario) written(t *fake.Tape) (names []string) {
	s.t.Helper()
	files, err := t.Files()
	s.must(err)
	for _, f := range files {
		if !ontape.Own(f.Path) {
			names = append(names, f.Path)
		}
	}
	return names
}

// first writes what waits in a collection to a new tape.
func (s *scenario) first(slug string) *fake.Tape {
	s.t.Helper()
	tp := s.blank()
	s.insert(tp)
	s.wait(s.archive(slug), "done")
	return tp
}

func TestAppendToAnOpenVolume(t *testing.T) {
	onTwoGenerations(t, func(t *testing.T, s *scenario) {
		s.nas.games("games", 2)
		games := s.collectSmall("PS5", collection.Archive, "games")
		s.scan()
		tp := s.first(games)
		before := s.written(tp)

		s.nas.games("games", 3)
		// The same content again, under another name in a new item.
		s.nas.write("games/Copy/disc.iso", s.nas.read("games/Game 01 (Europe)/disc.iso"))
		s.nas.write("games/Copy/twice.bin", noise("new", 5000))
		s.nas.write("games/Copy/again.bin", noise("new", 5000))
		// One more game was only moved.
		s.must(os.Rename(s.nas.path("games/Game 02 (Europe)"), s.nas.path("games/Game 02 (World)")))
		s.scan()
		job := s.archive(games)
		if j := s.job(job); !slices.Equal(j.Tapes, []string{"T001"}) || j.Title != "PS5: 2 new items → Vol. 1" {
			t.Errorf("the job is %q with %v", j.Title, j.Tapes)
		}
		j := s.wait(job, "done")
		if len(j.Steps) != 4 || j.Steps[1].Name != "write" {
			t.Errorf("the steps are\n%s", steps(j))
		}
		s.wantArchived(games)
		after := s.written(tp)
		if want := []string{"games/Game 03 (Europe)/disc.iso", "games/Game 03 (Europe)/pack-0004.tar", "games/Copy/pack-0003.tar"}; len(after) != len(before)+len(want) ||
			slices.ContainsFunc(want, func(name string) bool { return !slices.Contains(after, name) }) {
			t.Errorf("the tape had %q and has %q", before, after)
		}
	})
}

// Both are read in the same place, and only one of them says so by itself.
func TestReadBackFindsWhatIsWrong(t *testing.T) {
	onTwoGenerations(t, func(t *testing.T, s *scenario) {
		s.nas.games("games", 3)
		games := s.collectSmall("PS5", collection.Archive, "games")
		s.scan()
		tp := s.blank()
		s.insert(tp)
		s.must(tp.MakeUnreadable("games/Game 02 (Europe)/disc.iso", 1_000_000))
		job := s.archive(games)
		s.wait(job, "verify")
		name := "games/Game 03 (Europe)/pack-0003.tar"
		content, err := tp.ReadFile(name)
		s.must(err)
		s.must(tp.Corrupt(name, int64(len(content))-3000)) // in the last screenshot
		s.wait(job, "done")
		s.wantLog(job, "“games/Game 02 (Europe)/disc.iso” on T001 is not what was written", "“games/Game 03 (Europe)/pack-0003.tar", "will be written to it once more", "had to be written a second time")
		s.pass(time.Second) // the drive is given back after the job has ended
		s.wantHistory(1, 2)
		s.wantArchived(games)
		s.wantSuspect()
	})
}

// What a sync has put on the tape is in the catalog, and nothing else, also when the power
// is cut during the sync. Nothing counts as archived before it was read back.
func TestPowerCutDuringEverySync(t *testing.T) {
	for n := 1; n <= 5; n++ {
		for _, phase := range []fake.SyncPhase{fake.BeforeIndex, fake.AfterIndex} {
			t.Run(fmt.Sprintf("%d, %v", n, phase), func(t *testing.T) {
				play(t, setup{}, func(t *testing.T, s *scenario) {
					s.nas.games("games", 3)
					games := s.collectSmall("PS5", collection.Archive, "games")
					s.scan()
					tp := s.blank()
					s.insert(tp)
					s.drive.PowerOffAtSync(n, phase)
					job := s.archive(games)
					s.awaitPowerCut()
					s.claimsNothingWrong()
					s.wait(job, "done")
					s.wasInterrupted(job)
					s.wantWaiting(games, 0)
					s.claimsNothingWrong()
					s.checkDescribed()
				})
			})
		}
	}
}

// claimsNothingWrong is checkTapes for a tape that may have more than the catalog knows.
func (s *scenario) claimsNothingWrong() {
	s.t.Helper()
	for _, d := range s.differences() {
		if !strings.Contains(d, "the catalog does not know the file") && !strings.Contains(d, "has made no tape") {
			s.t.Error(d)
		}
	}
}

// The tape ends earlier than it says. Every item is on one tape as a whole.
func TestTapeEndsEarly(t *testing.T) {
	for _, what := range []string{"it is full", "it is damaged"} {
		t.Run(what, func(t *testing.T) {
			onTwoGenerations(t, func(t *testing.T, s *scenario) {
				s.nas.games("games", 5)
				games := s.collectSmall("PS5", collection.Archive, "games")
				s.scan()
				tp := s.blank()
				if what == "it is full" {
					s.must(tp.EndAt(3_600_000))
				} else {
					s.must(tp.FailWritesAt(3_600_000))
				}
				s.insert(tp)
				job := s.archive(games)
				if what == "it is damaged" {
					p := s.problem(job, problem.WriteError)
					s.wantSuspect("T001")
					s.claimsNothingWrong()
					s.answer(p, problem.UseBlankTape)
				}
				s.waitForBlank(job, 2)
				s.wantLog(job, "Nothing more is written to it. “games/Game 04 (Europe)” and everything after it waits")
				s.wantWaiting(games, 2*20) // the empty files are all the same
				s.claimsNothingWrong()
				if what == "it is full" {
					s.checkTapes()
				}
				if v := s.collection(games).Volumes; len(v) == 0 || v[0].State != "closed" {
					t.Errorf("the volumes are %+v", v)
				}

				second := s.blank()
				s.insert(second)
				s.wait(job, "done")
				s.wantWaiting(games, 0)
				s.claimsNothingWrong()
				if names := s.written(second); len(names) != 4 {
					t.Errorf("the second tape has %q", names)
				}
			})
		})
	}
}

// Files change, go and cannot be read while the job runs.
func TestSourceChangesDuringTheJob(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.nas.games("games", 4)
		games := s.collectSmall("PS5", collection.Archive, "games")
		s.scan()
		// After the scan and before the job.
		s.nas.write("games/Game 02 (Europe)/disc.iso", noise("new disc", 1_200_000))
		s.nas.write("games/Game 02 (Europe)/media/screenshot-03.png", noise("grown", 9_000))
		s.must(os.Remove(s.nas.path("games/Game 03 (Europe)/disc.iso")))
		s.must(os.Remove(s.nas.path("games/Game 03 (Europe)/media/screenshot-07.png")))
		s.must(os.Chmod(s.nas.path("games/Game 04 (Europe)/media/screenshot-05.png"), 0))
		closed := []string{"games/Game 04 (Europe)/media/screenshot-05.png"}
		if os.Getuid() == 0 { // root may read everything
			closed = nil
		}
		s.insert(s.blank())
		job := s.archive(games)
		s.wait(job, "done")
		s.wantLog(job, "“games/Game 03 (Europe)/disc.iso” was not written and goes on waiting. It is not there any more.",
			"screenshot-07.png” was not written", fmt.Sprintf("%d files could not be read and go on waiting.", 2+len(closed)))
		for _, path := range closed {
			s.wantLog(job, "“"+path+"” was not written and goes on waiting. tapeshelf may not read it.")
		}
		s.checkTapes()
		s.checkDescribed()
		// The next scan finds out that the tape has the new versions already.
		s.must(os.Chmod(s.nas.path("games/Game 04 (Europe)/media/screenshot-05.png"), 0o600))
		s.scan()
		if got := s.waiting(games); !slices.Equal(got, closed) {
			t.Errorf("after the scan, these wait: %q", got)
		}
	})
}

// A share that is gone leaves an empty folder. The job waits and goes on when the share is
// back, also after a restart, and nothing looks deleted.
func TestShareIsGone(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.nas.games("games", 3)
		games := s.collectSmall("PS5", collection.Archive, "games")
		s.scan()
		tp := s.blank()
		s.insert(tp)
		mount := s.unmount("games")
		job := s.archive(games)
		first := s.problem(job, problem.Source)
		if tp.State().Content != tape.ContentBlank {
			t.Error("the tape was formatted although there is nothing to read")
		}
		// Three tries later it is still the same problem.
		s.pass(40 * time.Minute)
		s.restart()
		s.pass(10 * time.Minute)
		if p := s.problem(job, problem.Source); p.ID != first.ID || !p.OpenedAt.Equal(first.OpenedAt) {
			t.Errorf("after some tries, the problem is %+v, and was %+v", p, first)
		}
		mount()
		s.wait(job, "format")
		s.refused("conflict", resolve(first.ID), object{"action": problem.Retry}) // it is over
		mount = s.unmount("games")
		second := s.problem(job, problem.Source)
		if j := s.job(job); !strings.Contains(steps(j), "is not there or empty. Look whether its share is mounted") || second.ID == first.ID {
			t.Errorf("the problem is %+v, and the steps are\n%s", second, steps(j))
		}
		s.claimsNothingWrong()
		mount()
		s.answer(second, problem.Retry)
		s.wait(job, "done")
		s.wantArchived(games)
		if open := s.problems(); len(open) > 0 {
			t.Errorf("the open problems are %+v", open)
		}
	})
}

// Whatever was synced stays, and is not written again.
func TestPauseCancelAndRestart(t *testing.T) {
	for _, what := range []string{"pause", "cancel", "restart"} {
		t.Run(what, func(t *testing.T) {
			play(t, setup{}, func(t *testing.T, s *scenario) {
				s.nas.games("games", 5)
				games := s.collectSmall("PS5", collection.Archive, "games")
				s.scan()
				tp := s.blank()
				s.insert(tp)
				job := s.archive(games)
				s.waitUntil(job, "two games", func(j api.Job) bool { return j.Progress != nil && j.Progress.DoneBytes > 2_500_000 })
				switch what {
				case "pause":
					s.tell(job, "pause")
					s.wait(job, "paused")
				case "cancel":
					s.tell(job, "cancel")
					s.wait(job, "cancelled")
				case "restart":
					s.restart()
				}
				s.wantWaiting(games, 5*21)
				if what != "restart" {
					s.checkTapes()
					if n := len(s.written(tp)); n < 4 {
						t.Errorf("%d files are on the tape", n)
					}
				}
				switch what {
				case "pause":
					s.tell(job, "resume")
				case "cancel":
					job = s.archive(games)
				}
				s.wait(job, "done")
				s.wantArchived(games)
				if names := s.written(tp); len(names) != 2*5 {
					t.Errorf("the tape has %q", names)
				}
			})
		})
	}
}

func TestNumberOfARemovedJobIsFree(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.nas.games("games", 1)
		s.nas.projects("projects")
		games, projects := s.collect("PS5", collection.Archive, "games"), s.collect("Projects", collection.Archive, "projects")
		s.scan()
		first := s.archive(games)
		s.wait(first, "waiting")
		second := s.archive(projects)
		if got := s.job(second).Tapes; !slices.Equal(got, []string{"T002"}) {
			t.Errorf("the second job gets %q", got)
		}
		if answer, err := s.process.request(http.MethodPost, "/api/v1/jobs", object{"kind": "write", "collection": games, "force": true}); err == nil {
			t.Errorf("a second job for the same collection: %s", answer)
		}
		s.tell(first, "cancel")
		s.wait(first, "cancelled")
		s.tell(second, "cancel")
		s.wait(second, "cancelled")
		third := s.archive(projects)
		if got := s.job(third).Tapes; !slices.Equal(got, []string{"T001"}) {
			t.Errorf("the third job gets %q", got)
		}
		s.insert(s.blank())
		s.wait(third, "done")
		s.wantArchived(projects)
	})
}

// choose keeps the items of a folder for later, or lets them go on tape.
func (s *scenario) choose(slug, folder, to string) api.Choice {
	s.t.Helper()
	return send[api.Choice](s, http.MethodPost, "/api/v1/collections/"+slug+"/choice", object{
		"version": s.collection(slug).Version, "changes": []object{{"path": s.nas.path(folder), "choice": to}},
	})
}

// wantItems checks the status of the items in a folder of a collection, by name.
func (s *scenario) wantItems(slug, folder, want string) {
	s.t.Helper()
	list := get[struct{ Items []api.ItemEntry }](s, "/api/v1/collections/"+slug+"/items?show=all&path="+url.QueryEscape(s.nas.path(folder)))
	var all []string
	for _, e := range list.Items {
		all = append(all, fmt.Sprint(filepath.Base(e.Item.Path), " ", e.Item.Status))
	}
	slices.Sort(all)
	if got := strings.Join(all, ", "); got != want {
		s.t.Errorf("the items are %s, want %s", got, want)
	}
}

// The job takes what is ticked when it begins to write, and finishes with that.
func TestChoiceChangesAroundTheJob(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.nas.games("games", 4)
		games := s.collectSmall("PS5", collection.Archive, "games")
		s.scan()
		const game = "games/Game 0%d (Europe)"
		job := s.archive(games)
		s.wait(job, "waiting")
		size := s.job(job).Progress.TotalBytes
		if c := s.choose(games, fmt.Sprintf(game, 4), "later"); !slices.Equal(c.Jobs, []int64{job}) || len(c.RemovedJobs) > 0 {
			t.Errorf("the choice gives %+v", c)
		}
		if j := s.job(job); j.Title != "PS5: 3 new items → Vol. 1" || j.Progress.TotalBytes >= size {
			t.Errorf("the job is %q with %+v, and had %d bytes", j.Title, j.Progress, size)
		}
		s.wantItems(games, "games", "Game 01 (Europe) queued, Game 02 (Europe) queued, Game 03 (Europe) queued, Game 04 (Europe) later")

		tp := s.blank()
		s.insert(tp)
		s.waitUntil(job, "the first game", func(j api.Job) bool { return j.Progress != nil && j.Progress.DoneBytes > 1_000_000 })
		if c := s.choose(games, "games", "later"); len(c.Jobs)+len(c.RemovedJobs) > 0 || c.Now.Items != 3 || c.Later.Items != 1 {
			t.Errorf("while the job writes, the choice gives %+v", c)
		}
		s.wait(job, "done")
		s.wantItems(games, "games", "Game 01 (Europe) on_tape, Game 02 (Europe) on_tape, Game 03 (Europe) on_tape, Game 04 (Europe) later")
		if names := s.written(tp); len(names) != 2*3 {
			t.Errorf("the tape has %q", names)
		}
		s.checkTapes()
		s.checkDescribed()

		s.drive.eject()
		s.choose(games, "games", "now")
		job = s.archive(games)
		s.wait(job, "waiting")
		if c := s.choose(games, "games", "later"); len(c.Jobs) > 0 || !slices.Equal(c.RemovedJobs, []int64{job}) {
			t.Errorf("with nothing left, the choice gives %+v", c)
		}
		s.wait(job, "cancelled")
		s.wantWaiting(games, 20) // the empty files are all the same
	})
}

// Names that LTFS does not take, and those that tapeshelf uses itself, are in packs.
func TestOddNames(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		for _, name := range []string{"cafe\u0301/menu.bin", "line\nbreak.bin", "pack-0001.tar", "a:b?.bin", "żółć.bin", "_tapeshelf/tape.json", " space ", strings.Repeat("x", 250)} {
			s.nas.write("odd/"+name, noise(name, 1_050_000))
		}
		s.nas.projects("projects")
		odd := s.collectSmall("Odd/Cafe\u0301", collection.Archive, "odd", "projects")
		s.scan()
		tp := s.first(odd)
		s.wantArchived(odd)
		if name := tp.State().Volume.Name; name != "Odd-Caf\u00e9 Vol. 1" {
			t.Errorf("the volume is called %q", name)
		}
	})
}

// Photos and files that go through the staging folder.
func TestPhotosThroughStaging(t *testing.T) {
	play(t, setup{env: []string{"TAPESHELF_STAGE_BELOW_MB_S=1000"}}, func(t *testing.T, s *scenario) {
		s.nas.photos("photos", 8)
		photos := s.collect("Photos", collection.Photos, "photos")
		s.scan()
		s.first(photos)
		s.wantArchived(photos)
	})
}
