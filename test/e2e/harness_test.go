package e2e

import (
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/api"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/summary/summarytest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// These scenarios prove the harness itself. The drive test is the first whole job:
// it formats a blank tape, writes to it, reads it back and erases it.

// wasInterrupted checks that the process ended in the middle of a job.
func (s *scenario) wasInterrupted(id int64) {
	s.t.Helper()
	log := get[[]api.JobLogLine](s, jobPath(id)+"/log")
	if !slices.ContainsFunc(log, func(l api.JobLogLine) bool { return l.Text == "tapeshelf was stopped while this job ran." }) {
		s.t.Errorf("job %d was not interrupted: %v", id, log)
	}
}

func TestJobGoesOnAfterARestart(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		blank := s.blank()
		s.insert(blank)
		job := s.drive.test()
		s.wait(job, "write")
		s.restart()
		s.wait(job, "done")
		s.wasInterrupted(job)
		if got := blank.State().Content; got != tape.ContentBlank {
			t.Errorf("the tape is %s after the test", got)
		}
	})
}

func TestJobGoesOnAfterAPowerCut(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.insert(s.blank())
		job := s.drive.test()
		s.wait(job, "write")
		s.cutPower()
		s.wait(job, "done")
		s.wasInterrupted(job)
	})
}

// The index is on the tape, and the application does not get to know it.
func TestPowerCutAtAPreparedMoment(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		tp := s.blank()
		s.insert(tp)
		s.drive.PowerOffAtSync(1, fake.AfterIndex)
		job := s.drive.test()
		if _, err := s.follow(job, func(api.Job) bool { return false }); err == nil || err.Error() != "the power was cut meanwhile" {
			t.Errorf("waiting for a job during a power cut: %v", err)
		}
		s.awaitPowerCut()
		if files, err := tp.Files(); err != nil || len(files) != 1 {
			t.Errorf("the tape has the files %v, %v after the sync", files, err)
		}
		if j := s.job(job); j.Steps[1].Name != "write" || j.Steps[1].State == "done" {
			t.Errorf("the application knows what came after the power cut:\n%s", describeJob(j))
		}
		s.wait(job, "done")
	})
}

// The next process finds everything that was committed before the power cut, and
// nothing that the old one does while it is being stopped.
func TestPowerCutKeepsWhatWasCommitted(t *testing.T) {
	play(t, setup{drives: 2}, func(t *testing.T, s *scenario) {
		games := s.collect("Games", collection.Archive)
		old := s.process
		old.losePower()
		for _, d := range s.drives {
			if d.PoweredOn() {
				t.Errorf("%s still has power", d.id)
			}
		}
		s.must(old.store.WriteTx(t.Context(), func(q *gen.Queries) error {
			return q.SetSetting(t.Context(), gen.SetSettingParams{Key: "numbering.digits", Value: "5"})
		}))
		s.must(os.WriteFile(filepath.Join(old.dir, "staging", "late"), nil, 0o600))

		s.awaitPowerCut()
		if c := s.collection(games); c.Name != "Games" {
			t.Errorf("the collection is %+v", c)
		}
		if late, err := s.process.store.Read().ListSettings(t.Context()); err != nil || len(late) > 0 {
			t.Errorf("%v was committed after the power cut, %v", late, err)
		}
		if _, err := os.Stat(filepath.Join(s.process.dir, "staging", "late")); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("a file was written after the power cut: %v", err)
		}
	})
}

// What a request starts has happened when it returns, and not only sooner or later: here the
// exporter needs 5 ms for its answer, and the job goes on after that.
func TestARequestReturnsWhenItsWorkHasBegun(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		games, blank := s.described(1)
		s.exporter.Answer(func(w http.ResponseWriter, _ *http.Request) {
			time.Sleep(5 * time.Millisecond)
			w.Write(summarytest.Bundle(t, gameEntries(1)))
		})
		s.insert(blank)
		s.pass(3 * time.Second) // the registry has seen the tape
		id := s.archive(games)
		s.wantDrives("after the request", "DRIVE1 busy all")
		if step := s.asking(id); step.State != "done" {
			t.Errorf("after the request, the first step is %s", step.State)
		}
	})
}

// The application has its drives when a start returns.
func TestAStartReturnsWithTheDrives(t *testing.T) {
	play(t, setup{drives: 2}, func(t *testing.T, s *scenario) {
		s.restart()
		s.wantDrives("after a restart", "DRIVE1 idle all", "DRIVE2 idle all")
		s.cutPower()
		s.wantDrives("after a power cut, while they start", "DRIVE1 busy all", "DRIVE2 busy all")
		s.pass(3 * time.Minute)
		s.wantDrives("when they have started", "DRIVE1 idle all", "DRIVE2 idle all")
	})
}

func TestTwoDrivesAtOnce(t *testing.T) {
	play(t, setup{drives: 2}, func(t *testing.T, s *scenario) {
		var jobs []int64
		for _, d := range s.drives {
			d.insert(s.blank())
			jobs = append(jobs, d.test())
		}
		s.wait(jobs[0], "write")
		if s.wait(jobs[1], "write"); s.job(jobs[0]).State != "running" {
			t.Error("the second job has waited for the first one")
		}
		s.cutPower()
		for _, job := range jobs {
			s.wait(job, "done")
			s.wasInterrupted(job)
		}
	})
}

func TestButtonsOfAJob(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		job := s.queue("drive_test", object{"drive": s.drive.id})
		s.wait(job, "waiting") // for a blank tape
		s.tell(job, "pause")
		s.wait(job, "paused")
		s.tell(job, "resume")
		s.insert(s.tape(fake.TapeOptions{Content: tape.ContentOther}))
		s.pass(time.Minute)
		s.drive.eject()
		s.insert(s.blank())
		s.wait(job, "done")
	})
}

// Each builder makes the files of one kind of collection, and they wait for a tape
// after a scan.
func TestFilesOnTheNASWait(t *testing.T) {
	t.Parallel()
	for kind, build := range map[collection.Kind]func(*nas) catalog.Amount{
		collection.Archive:  func(n *nas) catalog.Amount { return n.games("files", 2) },
		collection.Photos:   func(n *nas) catalog.Amount { return n.photos("files", 3) },
		collection.Snapshot: func(n *nas) catalog.Amount { return n.projects("files") },
	} {
		t.Run(string(kind), func(t *testing.T) {
			play(t, setup{}, func(t *testing.T, s *scenario) {
				want := build(s.nas)
				name := s.collect("My files", kind, "files")
				if found := s.scan().Found; found != want || want.Files < 40 || want.Bytes > tapeSize/2 {
					t.Errorf("the scan has found %+v of %+v", found, want)
				}
				s.restart()
				if got := s.collection(name).Stats; got.Files != want.Files || got.WaitingBytes != want.Bytes {
					t.Errorf("the collection has %+v, want %+v waiting", got, want)
				}
			})
		})
	}
}

// checkTapes is right about a tape and finds every kind of mistake.
func TestCheckTapes(t *testing.T) {
	t.Parallel()
	const game = "games/Game 01 (Europe)/"
	const disc, one, two, empty = game + "disc.iso", game + "media/screenshot-01.png", game + "media/screenshot-02.png", game + ".nomedia"
	for name, test := range map[string]struct {
		make func(a *archive)
		// after changes the tape when everything is recorded.
		after func(a *archive)
		want  []string // patterns, one for each difference
	}{
		"everything is right": {make: func(a *archive) {
			a.put("_tapeshelf/README.txt", []byte("what this is"))
			a.file(disc)
			a.pack(game+"pack-0001.tar", one, two, empty)
			a.file(game + "media/screenshot-03.png")
			a.file("games/Game 02 (Europe)/.nomedia")
		}},
		"a file is missing": {
			make: func(a *archive) { a.file(disc); a.file(one); a.remove(one) },
			want: []string{`^T001: ".*screenshot-01.png" is missing: no file begins in block \d+`},
		},
		"an empty file is missing": {
			make: func(a *archive) { a.file(disc); a.file(empty); a.remove(empty) },
			want: []string{`^T001: ".*\.nomedia" is missing`},
		},
		"a pack is missing": {
			make: func(a *archive) { a.pack("p.tar", one, two); a.file(disc); a.remove("p.tar") },
			want: []string{`^T001: the pack with ".*screenshot-01.png" is missing`},
		},
		"other contents": {
			make:  func(a *archive) { a.file(disc); a.file(one) },
			after: func(a *archive) { a.s.must(a.tape.Corrupt(disc, 1_000_000)) },
			want:  []string{`disc.iso" has other contents than the catalog says$`},
		},
		"other contents in a pack": {
			make:  func(a *archive) { a.pack("p.tar", one, two) },
			after: func(a *archive) { a.s.must(a.tape.Corrupt("p.tar", 1540)) },
			want:  []string{`^T001: the pack with .*: .*screenshot-01.png at 1536 in p.tar: .* the content is different`},
		},
		"unreadable": {
			make:  func(a *archive) { a.file(disc) },
			after: func(a *archive) { a.s.must(a.tape.MakeUnreadable(disc, 1_000_000)) },
			want:  []string{`disc.iso" cannot be read`},
		},
		"another file in this place": {
			make: func(a *archive) { a.file(one); a.file(two); a.names[0], a.names[1] = a.names[1], a.names[0] },
			want: []string{`screenshot-02.png" is the file ".*screenshot-01.png" with \d+ bytes`, `screenshot-01.png" is the file ".*screenshot-02.png"`},
		},
		"another name": {
			make: func(a *archive) { a.file(one); a.rename(one, "games/lost+found/1.png") },
			want: []string{`screenshot-01.png" has the name "games/lost\+found/1.png" on the tape`},
		},
		"a wrong offset in a pack": {
			make: func(a *archive) { a.pack("p.tar", one, two); a.entries[0].Pack.Members[1].Offset += 512 },
			want: []string{`.*screenshot-02.png at 4096 in p.tar: .* not what was written`, `has the file ".*screenshot-02.png" at the offset 3584, which`},
		},
		"another name in a pack": {
			make: func(a *archive) {
				a.pack("p.tar", one, two)
				m := a.entries[0].Pack.Members
				m[0].File, m[1].File = m[1].File, m[0].File
			},
			want: []string{`screenshot-02.png at 1536 in p.tar: .* there is ".*screenshot-01.png"`, `screenshot-01.png at 3584 in p.tar`},
		},
		"an unknown file": {
			make: func(a *archive) { a.file(one); a.put("games/extra.bin", []byte("what?")) },
			want: []string{`^T001: the catalog does not know the file "games/extra.bin"`},
		},
		"an unknown file in a pack": {
			make: func(a *archive) { a.pack("p.tar", one, "+"+two) },
			want: []string{`has the file ".*screenshot-02.png" at the offset \d+, which the catalog does not know`},
		},
		"twice in the catalog": {
			make: func(a *archive) {
				a.file(one)
				a.names = append(a.names, one)
				a.entries = append(a.entries, a.entries[0])
			},
			want: []string{`screenshot-01.png" is in the catalog twice`},
		},
		"parts that do not make a whole": {
			make: func(a *archive) { a.part(disc, 0, 600_000) },
			want: []string{`disc.iso" is a part of a file, and no tape has what follows after 600000 bytes`},
		},
	} {
		t.Run(name, func(t *testing.T) {
			play(t, setup{}, func(t *testing.T, s *scenario) {
				s.nas.games("games", 2)
				s.collect("Games", collection.Archive, "games")
				s.scan()
				a := s.beginTape("games")
				test.make(a)
				a.end()
				if test.after != nil {
					test.after(a)
				}
				s.wantDifferences(test.want...)
			})
		})
	}
}

func (s *scenario) wantDifferences(patterns ...string) {
	s.t.Helper()
	got := s.differences()
	for _, pattern := range patterns {
		i := slices.IndexFunc(got, regexp.MustCompile(pattern).MatchString)
		if i < 0 {
			s.t.Errorf("no difference matches %s", pattern)
			continue
		}
		got = slices.Delete(got, i, i+1)
	}
	if len(got) > 0 {
		s.t.Errorf("more differences than expected:\n%s", strings.Join(got, "\n"))
	}
}

// A file that is larger than a tape is right only with all of its parts.
func TestCheckTapesWithParts(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		const disc = "games/Game 01 (Europe)/disc.iso"
		s.nas.games("games", 1)
		s.collect("Games", collection.Archive, "games")
		s.scan()
		first := s.beginTape("games")
		first.part(disc, 0, 600_000)
		first.end()
		second := s.beginTape("games")
		second.part(disc, 600_000, 1_100_000)
		second.end()
		s.checkTapes()
		s.must(second.tape.Corrupt(second.names[0], 400_000))
		s.wantDifferences(`^T001: .* has other contents`, `^T002: .* is a part with other contents`, `^T002: .* has other contents`)
	})
}

func TestCheckTapesNeedsATape(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.blank()
		s.wantDifferences(`no tape`)
	})
}

// A scenario that gets stuck says where everything is.
func TestReport(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		foreign := s.tape(fake.TapeOptions{ID: "HOLIDAYS", Content: tape.ContentVolume})
		s.insert(foreign)
		job := s.drive.test()
		s.wait(job, "waiting")
		s.tell(job, "pause")
		_, err := s.follow(job, func(j api.Job) bool { return j.State == "done" })
		if err == nil || err.Error() != "it is paused" {
			t.Errorf("waiting for a job that is paused: %v", err)
		}
		got := s.report()
		for _, want := range []string{
			`(?m)^job 1, drive_test "Test of the drive .*": paused on DRIVE1`,
			`(?m)^  step format: running`,
			`(?m)^  step finalize: pending`,
			`(?m)^  \d\d:\d\d:\d\d \w+`, // a line of its log
			`(?m)^DRIVE1: the application says idle`,
			`(?m)^HOLIDAYS: lto5, volume "BACKUP", .*DRIVE1, 0 files$`,
			`(?m)msg="found a new tape drive"|msg=listening`,
		} {
			if !regexp.MustCompile(want).MatchString(got) {
				t.Errorf("the report has nothing that matches %s", want)
			}
		}
		if t.Failed() || testing.Verbose() {
			t.Log(got)
		}
	})
}
