package e2e

import (
	"cmp"
	"crypto/sha256"
	"fmt"
	"net/http"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/api"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// The catalog comes back from nothing but the lists of files, and then the collection moves to a new tape. A
// file has five versions, three of them on one tape, and the last one has an older time than those before it.
// They keep the order in which they came, in the catalog and on the new tape, and each comes back as it was.
func TestVersionsAfterARecoveryFromLists(t *testing.T) {
	play(t, setup{}, func(t *testing.T, s *scenario) {
		const large, small, versions = "games/Game 01 (Europe)/disc.iso", "games/Game 01 (Europe)/media/screenshot-19.png", 5
		both := []string{large, small}
		s.nas.games("games", 1)
		games := s.collectSmall("PS5", collection.Archive, "games")
		content, times := map[string][][]byte{}, map[string][]time.Time{}
		var tapes []*fake.Tape
		for n := range versions {
			for _, name := range both {
				if n > 0 {
					s.nas.write(name, noise(fmt.Sprint(name, n), len(s.nas.read(name))))
				}
				if n == versions-1 {
					s.must(os.Chtimes(s.nas.path(name), before.Add(-time.Hour), before.Add(-time.Hour)))
				}
				is, err := os.Stat(s.nas.path(name))
				s.must(err)
				content[name], times[name] = append(content[name], s.nas.read(name)), append(times[name], is.ModTime())
			}
			s.scan()
			if n != 1 && n != 2 {
				tapes = append(tapes, s.blank())
				s.drive.insert2(tapes[len(tapes)-1])
			}
			if n == 3 {
				s.change(games, object{"keep_open_above_bytes": tapeSize - 1_000_000}) // each volume is full after one job
			}
			id := s.archive(games)
			if n == 1 {
				s.addsToOnlyCopy(id, "T001") // the first versions
			}
			s.wait(id, "done")
			s.pass(time.Hour)
		}
		for _, tp := range tapes {
			s.must(tp.Corrupt("_tapeshelf/catalog.db.zst", 100))
		}
		s.loseData()
		for _, i := range []int{2, 0, 1} {
			s.readCatalog(tapes[i])
		}
		send[struct{}](s, http.MethodPost, completeURL, object{"start_first_tape": false})

		// comesBack checks the numbers of the versions, and restores some of them.
		comesBack := func(when string, numbers ...int64) {
			t.Helper()
			for _, name := range both {
				f := get[api.File](s, fmt.Sprintf("/api/v1/files/%d", s.file(games, name)))
				var got []string
				for _, v := range f.Versions {
					real := slices.IndexFunc(content[name], func(c []byte) bool { return fmt.Sprintf("%x", sha256.Sum256(c)) == v.SHA256 })
					got = append(got, fmt.Sprintf("%d is v%d", v.N, real+1))
				}
				if want := []string{"1 is v1", "2 is v2", "3 is v3", "4 is v4", "5 is v5"}; !slices.Equal(got, want) {
					t.Errorf("%s, the versions of %s are %q, want %q", when, name, got, want)
				}
				for _, n := range numbers {
					to := fmt.Sprintf("back/%s/%d", when, n)
					s.restore(object{"files": []object{{"id": f.ID, "version": n}}, "to": s.nas.path(to)})
					s.wantSame(to+"/"+name, content[name][n-1], times[name][n-1])
				}
			}
		}
		s.insert(tapes[0])
		comesBack("after the recovery", 1, 2)

		s.must(s.drive.PullOut())
		next := s.connect("NEW", 7)
		next.adopt()
		made := s.tape(fake.TapeOptions{Generation: 7, Capacity: 6 * tapeSize})
		move := send[api.Job](s, http.MethodPost, "/api/v1/migration/collections/"+games+"/start", nil).ID
		s.feed(move, tapes, made)
		send[[]api.Tape](s, http.MethodPost, jobPath(move)+"/replace", object{})
		files, err := made.Files()
		s.must(err)
		type numbered struct{ number, real int }
		var got []numbered
		for _, f := range files {
			if name, number := ontape.Version(f.Path); name == large {
				has, err := made.ReadFile(f.Path)
				s.must(err)
				got = append(got, numbered{number, slices.IndexFunc(content[large], func(c []byte) bool { return slices.Equal(c, has) }) + 1})
			}
		}
		slices.SortFunc(got, func(a, b numbered) int { return cmp.Compare(a.number, b.number) })
		if want := []numbered{{1, 1}, {2, 2}, {3, 3}, {4, 4}, {5, 5}}; !slices.Equal(got, want) {
			t.Errorf("the numbers on the new tape and the real versions are %v, want %v", got, want)
		}
		comesBack("after the move", 1, 4)
	})
}
