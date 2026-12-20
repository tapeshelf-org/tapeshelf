package e2e

import (
	"bytes"
	"fmt"
	"net/http"
	"os"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/api"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/collection"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/library"
)

// lacks describes what a rebuilt tape lacks, such as "games/a T101".
func (s *scenario) lacks(number string) (all []string) {
	s.t.Helper()
	for _, f := range get[struct{ Items []api.UnreadableFile }](s, "/api/v1/tapes/"+number+"/missing").Items {
		one := strings.TrimPrefix(f.Path, s.nas.root+"/")
		for _, t := range f.Tapes {
			one += " " + t.Tape
		}
		all = append(all, one)
	}
	if one := get[api.Tape](s, "/api/v1/tapes/"+number); one.MissingFiles != int64(len(all)) {
		s.t.Errorf("%s lacks %q, and says %d", number, all, one.MissingFiles)
	}
	return all
}

// A tape fails its check, and its copy is away. The new tape gets what the old one still gives, and
// the rest from the NAS, but not a file that has changed there in secret. That one comes from the
// copy, some other day and after a restart. One file was bad everywhere.
func TestRebuild(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		s.nas.games("games", 5)
		games := s.collect("PS5", collection.Archive, "games")
		place := send[api.Place](s, http.MethodPost, "/api/v1/places", object{"name": "Family house"}).ID
		send[api.Collection](s, http.MethodPatch, "/api/v1/collections/"+games, object{"version": s.collection(games).Version, "copies": 2, "copy_places": []string{place}})
		s.scan()
		originals := s.small(2)
		job := s.archive(games)
		for i, tp := range originals {
			s.waitForBlank(job, i+1)
			s.insert(tp)
		}
		s.wait(job, "done")
		old, other := originals[0], s.blank()
		queued := s.unfinished()
		copying := queued[0].ID
		for _, j := range queued[1:] {
			s.tell(j.ID, "cancel")
		}
		s.waitFor(copying, "tape", "T001")
		s.insert(old)
		s.waitFor(copying, "blank_tape", "T101")
		s.insert(other)
		s.wait(copying, "done")
		s.drive.eject()
		send[api.Tape](s, http.MethodPatch, "/api/v1/tapes/T101", object{"version": get[api.Tape](s, "/api/v1/tapes/T101").Version, "place": place})

		var discs, packs []string
		for _, name := range s.written(old) {
			if path.Base(name) == "disc.iso" {
				discs = append(discs, name)
			} else {
				packs = append(packs, name)
			}
		}
		onNAS, changed, nowhere := discs[0], discs[1], discs[2]
		for _, name := range discs[:3] {
			s.must(old.MakeUnreadable(name, 500_000))
		}
		pack, err := old.ReadFile(packs[0])
		s.must(err)
		s.must(old.Corrupt(packs[0], int64(bytes.Index(pack, s.nas.read(path.Dir(packs[0])+"/media/screenshot-10.png"))+7)))
		s.must(other.Corrupt(nowhere, 700_000))
		s.must(os.Remove(s.nas.path(nowhere)))
		info, err := os.Stat(s.nas.path(changed))
		s.must(err)
		s.nas.write(changed, noise("something else", int(info.Size())))
		s.must(os.Chtimes(s.nas.path(changed), info.ModTime(), info.ModTime()))
		s.scan()

		s.insert(old)
		s.wait(s.check(), "done")
		if p := s.failed(); p.Check.Unreadable != 4 {
			t.Errorf("the check says %+v", *p.Check)
		}
		same := s.untouched(old)
		j := send[api.Job](s, http.MethodPost, "/api/v1/tapes/T001/rebuild", nil)
		if j.Title != "Rebuild PS5 Vol. 1" || !slices.Equal(j.Tapes, []string{"T001", "T003"}) {
			t.Errorf("the job is %+v", j)
		}
		s.refused("conflict", "/api/v1/tapes/T001/rebuild", nil)
		s.waitFor(j.ID, "blank_tape", "T003")
		if one := get[api.Tape](s, "/api/v1/tapes/T001"); one.ReplacedBy != "" || !one.Suspect {
			t.Errorf("before the new tape is complete, the old one is %+v", one)
		}
		s.restart()
		s.waitFor(j.ID, "blank_tape", "T003")
		made := s.blank()
		s.insert(made)
		s.wait(j.ID, "done")
		s.wantLog(j.ID, "“"+changed+"” on the NAS is not the file any more that was archived")
		if one := get[api.Tape](s, "/api/v1/tapes/T001"); one.State != library.State(library.Replaced) || one.ReplacedBy != "T003" {
			t.Errorf("after the rebuild, the old tape is %+v", one)
		}
		if one := get[api.Tape](s, "/api/v1/tapes/T003"); one.Volume != 1 || one.CopyNumber != 1 || one.State != library.StateFull {
			t.Errorf("the new tape is %+v", one)
		}
		if got := s.lacks("T003"); !slices.Equal(got, []string{changed + " T101", nowhere + " T101"}) {
			t.Errorf("the new tape lacks %q", got)
		}
		if open := s.problems(); len(open) > 0 {
			t.Errorf("the open problems are %+v", open)
		}
		if has := s.written(made); !slices.Contains(has, onNAS) || slices.Contains(has, changed) || slices.Contains(has, nowhere) {
			t.Errorf("on the new tape are %q", has)
		}
		// Only the damaged tapes differ from the catalog.
		damaged := []string{`^T001: .*disc\.iso" cannot`, `^T001: .*disc\.iso" cannot`, `^T001: .*disc\.iso" cannot`, `^T001: .*screenshot`, `^T101: `}
		s.wantDifferences(damaged...)

		// Somebody brings the copy home.
		s.drive.eject()
		s.restart()
		s.insert(other)
		var adding api.Job
		for adding.Kind != "rebuild" {
			s.pass(1)
			for _, j := range s.unfinished() {
				if j.Kind == "rebuild" {
					adding = j
				}
			}
		}
		if !adding.Automatic || fmt.Sprint(adding.Tapes[0]) != "T003" {
			t.Errorf("the job is %+v", adding)
		}
		s.waitFor(adding.ID, "tape", "T003")
		s.insert(made)
		s.wait(adding.ID, "done")
		if got := s.lacks("T003"); !slices.Equal(got, []string{nowhere + " T101"}) {
			t.Errorf("in the end, the new tape lacks %q", got)
		}
		if one := get[api.Tape](s, "/api/v1/tapes/T101"); !one.Suspect {
			t.Errorf("the copy has given a wrong file, and it is %+v", one)
		}
		if !slices.Contains(s.written(made), changed) {
			t.Error("the file that only the copy had is not on the new tape")
		}
		s.wantDifferences(damaged...)
		s.drive.eject()
		one, err := s.library().Tape(t.Context(), "T003")
		s.must(err)
		s.checkDescription(one, made)
		same()
		s.wantEmptyStaging()
	})
}
