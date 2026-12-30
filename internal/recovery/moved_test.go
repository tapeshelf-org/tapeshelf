package recovery

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/collection/rebuilding"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// move brings the games from two tapes to a newer one, until a number of them are on it.
func (r *rig) move(old [2]*fake.Tape, rounds int) (made *fake.Tape) {
	r.Helper()
	r.insert(nil)
	r.close()
	newer, err := r.shelf.AddDrive(fake.DriveOptions{Serial: "HU2", Generation: 7, Speed: 1000})
	r.must(err)
	r.drive.Drive = newer
	r.open(r.data)
	made, err = r.shelf.AddTape(fake.TapeOptions{Generation: 7, Capacity: 100e6})
	r.must(err)
	j, err := r.engine.Queue(r.Context(), rebuilding.MoveRequest{Collection: "games"}.Spec())
	r.must(err)
	for range 1_000 {
		j, err = r.engine.Get(r.Context(), j.ID)
		r.must(err)
		record, err := r.engine.Record(r.Context(), j.ID)
		r.must(err)
		has, err := r.mover.Moved(record)
		r.must(err)
		switch {
		case j.State == job.Done:
			return made
		case j.State.Finished() || j.State == job.Stopped:
			r.Fatalf("the job is %s: %+v", j.State, j.Steps)
		case has != nil && has.Tapes[0].Round >= rounds:
			_, err := r.engine.Cancel(r.Context(), j.ID)
			r.must(err)
			r.until(j.ID, job.Cancelled)
			return made
		case j.State == job.Waiting:
			tp := made
			for i, number := range []string{"T001", "T002"} {
				if j.Wait.Tape == number {
					tp = old[i]
				}
			}
			r.insert(tp)
		}
		r.wait(100 * time.Millisecond)
	}
	r.Fatal("the job does not end")
	return nil
}

// counts says for each tape what it is and how many of its entries count, and how much of the collection
// is on tape.
func (r *rig) counts() (tapes, archived string) {
	r.Helper()
	all := r.rows(`SELECT 'T00' || t.number || iif(t.moved_by IS NULL, ' ' || t.condition, ' waits') || ' with ' || coalesce(sum(tf.readable), 0) AS counts
		FROM tapes t LEFT JOIN tape_files tf ON tf.tape_id = t.id WHERE t.volume_uuid IS NOT NULL GROUP BY t.id ORDER BY t.number`)
	for i, one := range all {
		all[i] = strings.TrimSpace(strings.TrimPrefix(one, "counts="))
	}
	return strings.Join(all, ", "), strings.Join(r.rows(`SELECT items, on_tape_bytes FROM collections`), "\n")
}

// Two old tapes and the new one that has everything of them come back in any order, from the copy of
// the catalog and from the lists of files. No file counts twice, and none is missing. When the setup has
// ended, each tape is added at once, in the order of reading. If the list of the new tape is damaged, the
// old ones go on counting for what it lacks.
func TestRecoverAfterAMove(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name   string
		rounds int // that the job does
		lists  bool
		// The list of the new tape is damaged, and the setup ends after the first tape.
		damaged, ends bool
		orders        [][]int
		want          string
	}{
		{"all of it", 9, false, false, false, [][]int{{0, 1, 2}, {2}}, "T001 replaced with 0, T002 replaced with 0, T003 ok with 4"},
		{"all of it, from the lists", 9, true, false, false, [][]int{{0, 1, 2}, {2, 1, 0}, {1, 2, 0}}, "T001 replaced with 0, T002 replaced with 0, T003 ok with 4"},
		{"a half, which has no description yet", 1, true, false, false, [][]int{{0, 1, 2}, {2, 1, 0}}, "T001 ok with 2, T002 ok with 2"},
		{"after the setup", 9, false, false, true, [][]int{{0, 2, 1}}, "T001 replaced with 0, T002 replaced with 0, T003 ok with 4"},
		{"with a damaged list", 9, true, true, false, [][]int{{0, 1, 2}}, "T001 ok with 2, T002 ok with 2, T003 ok with 0"},
		{"with a damaged list, after the setup", 9, false, true, true, [][]int{{0, 2, 1}}, "T001 ok with 2, T002 ok with 2, T003 ok with 0"},
	} {
		for _, order := range tt.orders {
			t.Run(fmt.Sprint(tt.name, " ", order), func(t *testing.T) {
				with(t, func(r *rig) {
					old := [2]*fake.Tape{r.blank(), r.blank()}
					for i, tp := range old {
						r.put(map[string]string{
							fmt.Sprintf("games/%d/large.bin", i): strings.Repeat(fmt.Sprint("large ", i), 200_000), fmt.Sprintf("games/%d/a", i): fmt.Sprint("a", i),
							fmt.Sprintf("games/%d/b", i): fmt.Sprint("b", i), fmt.Sprintf("games/%d/empty", i): "",
						})
						r.archive("games", tp)
						r.must(r.library.Change(r.Context(), func(tx *library.Tx) error { return tx.Fill(fmt.Sprint("T00", i+1)) }))
					}
					_, before := r.counts()
					made := r.move(old, tt.rounds)
					all := []*fake.Tape{old[0], old[1], made}
					if tt.lists {
						for _, tp := range all {
							if _, err := tp.ReadFile(copied); err == nil {
								r.must(tp.Corrupt(copied, 100))
							}
						}
					}
					if tt.damaged {
						r.must(made.Corrupt(manifest, 100))
					}
					r.lose()
					for n, i := range order {
						if n == 1 && tt.ends {
							r.must(r.setup.End(r.Context()))
						}
						r.read(all[i])
					}
					tapes, after := r.counts()
					if tapes != tt.want {
						r.Errorf("the tapes are %s, want %s", tapes, tt.want)
					}
					if len(order) == 1 { // the newest copy is the one that the move itself has made
						// Whoever replaces old tapes relies on a move that is done, so nothing but its end counts.
						r.says(r.until(3, job.Cancelled), "This job was not done when that copy was made")
					}
					if after != before {
						r.Errorf("the catalog has %s, and before it had %s", after, before)
					}
				})
			})
		}
	}
}

// The tapes are added the oldest first, whatever the order of reading was. The library does not need that,
// but so the same tapes give the same catalog, down to the numbers of its rows.
func TestAddsTheOldestFirst(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	for _, tt := range []struct {
		base string // the tape with a copy of the catalog
		want string
	}{
		{"", "T001 T002 T003 T004"},
		{"T002", "T003 T004"},
	} {
		dir := t.TempDir()
		for _, n := range []int{4, 1, 3, 2} {
			c := collected{Info: ontape.Info{Tape: fmt.Sprintf("T%03d", n), VolumeUUID: fmt.Sprint("uuid ", n), WrittenAt: at.Add(time.Duration(n) * time.Hour)}}
			if c.Info.Tape == tt.base {
				c.Copy = &Copy{Tape: c.Info.Tape}
			}
			folder := in(dir, tapesFolder, nameOf(c.Info.VolumeUUID))
			if err := os.MkdirAll(folder, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := writeJSON(filepath.Join(folder, collectedFile), &c); err != nil {
				t.Fatal(err)
			}
		}
		all, err := collectedIn(dir)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, c := range planOf(all).adds {
			got = append(got, c.Info.Tape)
		}
		if text := strings.Join(got, " "); text != tt.want {
			t.Errorf("with the base %q, the tapes are added in the order %s, want %s", tt.base, text, tt.want)
		}
	}
}
