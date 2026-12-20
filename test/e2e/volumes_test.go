package e2e

import (
	"bytes"
	"fmt"
	"net/http"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/api"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/ontape"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/problem"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape/fake"
)

// waitForBlank returns when a job asks for a blank tape as the nth one that it takes.
func (s *scenario) waitForBlank(id int64, n int) api.Job {
	s.t.Helper()
	return s.waitUntil(id, fmt.Sprint("blank tape ", n), func(j api.Job) bool {
		return j.State == job.Waiting && j.Wait != nil && j.Wait.Reason == job.ReasonBlankTape && j.TapeIndex == n
	})
}

// small puts n tapes with half of the usual capacity on the shelf.
func (s *scenario) small(n int) (tapes []*fake.Tape) {
	s.t.Helper()
	for range n {
		tapes = append(tapes, s.tape(fake.TapeOptions{Capacity: tapeSize / 2}))
	}
	return tapes
}

// change changes the rules for the volumes of a collection.
func (s *scenario) change(slug string, archive object) {
	s.t.Helper()
	c := s.collection(slug)
	send[api.Collection](s, http.MethodPatch, "/api/v1/collections/"+slug, object{"version": c.Version, "archive": archive})
}

// volumes describes the volumes of a collection, such as "closed open".
func (s *scenario) volumes(slug string) string {
	s.t.Helper()
	var states []string
	for _, v := range s.collection(slug).Volumes {
		if v.State != library.VolumePlanned {
			states = append(states, string(v.State))
		}
	}
	return strings.Join(states, " ")
}

// wantItemsWhole checks that no item is on two tapes.
func (s *scenario) wantItemsWhole(tapes ...*fake.Tape) {
	s.t.Helper()
	on := map[string]int{}
	for i, t := range tapes {
		for _, name := range s.written(t) {
			item := path.Dir(strings.TrimSuffix(name, "/media"))
			if before, ok := on[item]; ok && before != i {
				s.t.Errorf("%s is on tape %d and on tape %d", item, before+1, i+1)
			}
			on[item] = i
		}
	}
}

// One job fills three tapes and says at which one it is. In between somebody restarts the
// application, and the power fails.
func TestThreeVolumes(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.nas.games("games", 9)
		games := s.collect("PS5", collection.Archive, "games")
		s.scan()
		tapes := s.small(3)
		job := s.archive(games)
		s.waitForBlank(job, 1)
		s.insert(tapes[0])
		j := s.waitForBlank(job, 2)
		if !slices.Equal(j.Tapes, []string{"T001", "T002"}) || j.TapeCount < 2 {
			t.Errorf("between two tapes, the job is %+v", j)
		}
		s.checkTapes() // what is on the first tape counts already
		s.checkDescribed()

		s.restart()
		s.waitForBlank(job, 2)
		s.cutPower() // nothing was being written, so there is nothing to ask
		s.waitForBlank(job, 2)
		s.drive.PowerOffAtSync(3, fake.AfterIndex)
		s.insert(tapes[1])
		s.awaitPowerCut()
		s.answer(s.problem(job, problem.PowerCut), problem.Continue)
		s.waitForBlank(job, 3)
		s.insert(tapes[2])
		j = s.wait(job, "done")
		if j.TapeIndex != 3 || j.TapeCount != 3 || !slices.Equal(j.Tapes, []string{"T001", "T002", "T003"}) {
			t.Errorf("the job is %+v", j)
		}
		s.wantArchived(games)
		s.wantItemsWhole(tapes...)
		if got := s.volumes(games); got != "closed closed closed" {
			t.Errorf("the volumes are %s", got)
		}
	})
}

// A volume closes when it has less free than the collection says, and never gets anything
// again, however small.
func TestVolumeClosesAtTheThreshold(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.nas.games("games", 2)
		games := s.collect("PS5", collection.Archive, "games")
		s.change(games, object{"keep_open_above_bytes": 1_500_000})
		s.scan()
		tapes := s.small(2)
		s.insert(tapes[0])
		s.wait(s.archive(games), "done")
		if got := s.volumes(games); got != "open" {
			t.Errorf("after two games, the volume is %s", got)
		}
		s.nas.games("games", 3)
		s.scan()
		s.wait(s.archive(games), "done")
		if got := s.volumes(games); got != "closed" {
			t.Errorf("after three games, the volume is %s", got)
		}
		before := s.written(tapes[0])

		s.nas.write("games/Tiny/a.bin", noise("tiny", 100))
		s.scan()
		job := s.archive(games)
		if j := s.waitForBlank(job, 1); !slices.Equal(j.Tapes, []string{"T002"}) {
			t.Errorf("a small game goes to %v", j.Tapes)
		}
		s.insert(tapes[1])
		s.wait(job, "done")
		s.wantArchived(games)
		if after := s.written(tapes[0]); !slices.Equal(after, before) {
			t.Errorf("the closed volume had %q and has %q", before, after)
		}
	})
}

// What does not fit leaves a gap, and something smaller fills it later. If the collection does
// not want that, the volume closes when the next one begins.
func TestGapsAreFilled(t *testing.T) {
	t.Parallel()
	for _, fill := range []bool{true, false} {
		t.Run(fmt.Sprint(fill), func(t *testing.T) {
			play(t, setup{}, func(t *testing.T, s *scenario) {
				s.nas.write("games/A/disc.iso", noise("a", 3_000_000))
				s.nas.write("games/B/disc.iso", noise("b", 3_000_000))
				games := s.collect("PS5", collection.Archive, "games")
				s.change(games, object{"keep_open_above_bytes": 0, "fill_gaps": fill})
				s.scan()
				tapes := s.small(2)
				job := s.archive(games)
				for i, tp := range tapes {
					s.waitForBlank(job, i+1)
					s.insert(tp)
				}
				s.wait(job, "done")
				s.wantItemsWhole(tapes...)
				states, goesTo := "open open", tapes[0]
				if !fill {
					states, goesTo = "closed open", tapes[1]
				}
				if got := s.volumes(games); got != states {
					t.Errorf("the volumes are %s, want %s", got, states)
				}

				s.nas.write("games/C/disc.iso", noise("c", 1_100_000))
				s.scan()
				s.drive.eject()
				job = s.archive(games)
				s.waitUntil(job, "its tape", func(j api.Job) bool { return j.Wait != nil && j.Wait.Tape == s.numberOf(goesTo) })
				s.insert(goesTo)
				s.wait(job, "done")
				s.wantArchived(games)
				if !slices.Contains(s.written(goesTo), "games/C/disc.iso") {
					t.Errorf("the small game is not on %s", s.numberOf(goesTo))
				}
			})
		})
	}
}

// numberOf returns the number of a tape in the catalog, such as "T001".
func (s *scenario) numberOf(t *fake.Tape) string {
	s.t.Helper()
	known, err := s.library().Tapes(s.t.Context())
	s.must(err)
	for _, k := range known {
		if k.UUID == t.State().Volume.UUID {
			return k.ID
		}
	}
	return ""
}

// A file that is larger than a tape goes on on the next one. With nothing but the two tapes,
// all parts in the order of their names are the file again.
func TestFileLargerThanATape(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		want := noise("video", 7_000_000)
		s.nas.write("video/Wedding.mkv", want)
		s.nas.write("video/Extras/one.mkv", noise("one", 600_000))
		video := s.collect("Video", collection.Archive, "video")
		s.change(video, object{"keep_open_above_bytes": 0})
		s.scan()
		tapes := s.small(2)
		// The power fails in the middle of each tape.
		s.drive.PowerOffAtSync(3, fake.BeforeIndex)
		job := s.archive(video)
		s.waitForBlank(job, 1)
		s.insert(tapes[0])
		s.awaitPowerCut()
		s.answer(s.problem(job, problem.PowerCut), problem.Continue)
		s.waitForBlank(job, 2)
		if got := s.waiting(video); !slices.Contains(got, "video/Wedding.mkv") {
			t.Errorf("after the first part, only %q waits", got)
		}
		s.insert(tapes[1])
		s.wait(job, "done")
		s.wantArchived(video)
		if got := s.volumes(video); got != "closed open" {
			t.Errorf("the volumes are %s", got)
		}

		parts := map[string][]byte{}
		for i, tp := range tapes {
			s.drive.eject()
			folder, err := ontape.Open(t.Context(), onTape{tp})
			s.must(err)
			here := 0
			s.must(folder.Manifest(t.Context(), func(l ontape.Line) error {
				if l.Kind == ontape.Part {
					if l.Path != "video/Wedding.mkv" || l.Size != int64(len(want)) {
						t.Errorf("tape %d has a part %+v", i+1, l)
					}
					content, err := tp.ReadFile(l.Name)
					here++
					parts[path.Base(l.Name)] = content
					return err
				}
				return nil
			}))
			if here == 0 {
				t.Errorf("tape %d has no part", i+1)
			}
		}
		var names []string
		for name := range parts {
			names = append(names, name)
		}
		slices.Sort(names)
		var joined []byte
		for _, name := range names {
			joined = append(joined, parts[name]...)
		}
		if !bytes.Equal(joined, want) {
			t.Errorf("%d parts give %d bytes, and not the file with %d", len(parts), len(joined), len(want))
		}
	})
}
