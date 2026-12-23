package recovery

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// ended checks that the recovered catalog is in use and that the setup can end, and says of each tape what
// has become of it and whether the catalog knows everything on it. The catalog must say the same as the page.
func (r *rig) ended() string {
	r.Helper()
	s, err := r.recovery.State(r.Context())
	r.must(err)
	if !s.InUse || s.Problem != "" {
		r.Fatalf("the recovery does not end: %+v", s)
	}
	r.must(r.recovery.MayEnd(r.Context()))
	lacks := map[string]string{}
	rows, err := r.store.Read().ListRecoveryTapes(r.Context())
	r.must(err)
	for _, row := range rows {
		lacks[row.VolumeUuid] = row.State
	}
	var all []string
	for _, t := range s.Tapes {
		text := fmt.Sprint(t.ID, " ", t.Condition)
		if t.PartOf != "" {
			text += " of " + t.PartOf
		}
		if t.Has == Damaged || t.Has == Skipped {
			text += ", " + string(t.Has)
			if t.InUse() && !t.Full {
				r.Errorf("something could be written behind unknown files on %s", t.ID)
			}
		}
		if t.Has == Wanted || t.Has != Known && t.Has != Source && t.Has != Read && lacks[t.UUID] != string(t.Has) || t.Has == Read && lacks[t.UUID] != "" {
			r.Errorf("the page says of %s: %s, and the catalog: %q", t.ID, t.Has, lacks[t.UUID])
		}
		all = append(all, text)
	}
	return strings.Join(all, "; ")
}

// twoAndMoved writes two tapes of games, each with a file of its own, and moves them to a third one.
func (r *rig) twoAndMoved() (all []*fake.Tape) {
	r.Helper()
	old := [2]*fake.Tape{r.blank(), r.blank()}
	for i, tp := range old {
		r.put(map[string]string{fmt.Sprintf("games/%d/large.bin", i): strings.Repeat(fmt.Sprint("large ", i), 200_000), fmt.Sprintf("games/%d/a", i): fmt.Sprint("a", i)})
		r.archive("games", tp)
		r.must(r.library.Change(r.Context(), func(tx *library.Tx) error { return tx.Fill(fmt.Sprint("T00", i+1)) }))
	}
	return []*fake.Tape{old[0], old[1], r.move(old, 9)}
}

// The games have moved from T001 and T002 to T003, and some tapes have a damaged copy of the catalog, a
// damaged list of files, or both. The recovery ends all the same, with the same catalog in every order of
// reading. That says which tapes have files that it may not know, and none of these is replaced.
// TestTheOrderOfRecoveredTapes of the library has more tapes and every order.
func TestRecoverWithDamagedLists(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name          string
		copies, lists []int // that are damaged
		want          string
	}{
		{"an old tape and the new one", []int{0, 1, 2}, []int{0, 2}, "T001 ok of T003, damaged; T002 ok of T003; T003 ok, damaged"},
		// Another tape has a copy of the catalog.
		{"an old tape, and only an older copy", []int{1, 2}, []int{1}, "T001 replaced; T002 ok of T003, damaged; T003 ok"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			with(t, func(r *rig) {
				all := r.twoAndMoved()
				for _, i := range tt.copies {
					r.must(all[i].Corrupt(copied, 100))
				}
				for _, i := range tt.lists {
					r.must(all[i].Corrupt(manifest, 100))
				}
				for _, order := range [][]int{{0, 1, 2}, {2, 0, 1}} {
					r.lose()
					for _, i := range order {
						r.read(all[i])
					}
					if got := r.ended(); got != tt.want {
						r.Errorf("in the order %v: %s\nwant %s", order, got, tt.want)
					}
				}
				// The setup ends, and the catalog still says it. A list that can be read after all settles it.
				var lacks []string
				for _, i := range tt.lists {
					if strings.Contains(strings.Split(tt.want, "; ")[i], "damaged") {
						lacks = append(lacks, fmt.Sprintf("T00%d damaged", i+1))
					}
				}
				r.must(r.setup.End(r.Context()))
				r.restart()
				s, err := r.recovery.State(r.Context())
				r.must(err)
				var got []string
				for _, t := range s.Tapes {
					got = append(got, t.ID+" "+string(t.Has))
				}
				if slices.Sort(got); s.Needed || !slices.Equal(got, lacks) {
					r.Errorf("after the setup, the catalog lacks something of %v, want %v", got, lacks)
				}
				for _, i := range tt.lists {
					r.must(all[i].ClearFaults())
					if slices.Contains(tt.copies, i) {
						r.must(all[i].Corrupt(copied, 100))
					}
					r.read(all[i])
				}
				r.has(false, "")
				if tapes, archived := r.counts(); tapes != "T001 replaced with 0, T002 replaced with 0, T003 ok with 4" || !strings.Contains(archived, "items=2") {
					r.Errorf("with every list, the tapes are %s, and the collection has %s", tapes, archived)
				}
			})
		})
	}
}

// Something can have been written to T002 after the newest copy of the catalog, and nobody has read that tape.
// The new tape has everything on it that the catalog knows. T002 is asked for all the same, and counts
// until somebody has read it.
func TestUnreadTapeIsNotReplaced(t *testing.T) {
	with(t, func(r *rig) {
		var old [2]*fake.Tape
		for i := range old {
			old[i] = r.blank()
			r.put(map[string]string{fmt.Sprintf("games/%d/large.bin", i): strings.Repeat(fmt.Sprint("large ", i), 200_000)})
			r.archive("games", old[i])
			if i == 0 {
				r.must(r.library.Change(r.Context(), func(tx *library.Tx) error { return tx.Fill("T001") }))
			}
		}
		docs := r.blank()
		r.put(things("docs"))
		r.archive("docs", docs)
		made := r.move(old, 9)
		r.must(made.Corrupt(copied, 100))
		for _, order := range [][]*fake.Tape{{docs, made}, {made, docs}} {
			r.lose()
			for _, tp := range order {
				r.read(tp)
			}
			r.has(true, "T001 known, T002 wanted, T003 source, T004 read")
			r.must(r.recovery.Skip(r.Context(), "T002"))
			r.wait(time.Second)
			if got := r.ended(); got != "T001 replaced; T002 ok of T004, skipped; T003 ok; T004 ok" {
				r.Errorf("without T002, the tapes are %s", got)
			}
			r.read(old[1])
			if got := r.ended(); got != "T001 replaced; T002 replaced; T003 ok; T004 ok" {
				r.Errorf("with T002, the tapes are %s", got)
			}
		}
	})
}

// The catalog was recovered once without the lists of three tapes, and lost again. Meanwhile something else has
// become of two of them. The second recovery ends, whatever that was, and says still that nobody knows what is
// on them. A tape that does not count takes no files, also if its list can be read by then: the job says so,
// and what to do.
func TestRecoverTapesWithoutListsAgain(t *testing.T) {
	with(t, func(r *rig) {
		var tapes []*fake.Tape
		for _, name := range []string{"counts", "lost", "retired"} {
			tp := r.blank()
			r.put(map[string]string{name + "/file.bin": strings.Repeat(name, 1000)})
			r.archive(name, tp)
			tapes = append(tapes, tp)
		}
		for _, tp := range tapes {
			r.must(errors.Join(tp.Corrupt(copied, 100), tp.Corrupt(manifest, 100)))
		}
		r.lose()
		for _, tp := range tapes {
			r.read(tp)
		}
		if got := r.ended(); got != "T001 ok, damaged; T002 ok, damaged; T003 ok, damaged" {
			r.Fatalf("after the first recovery, the tapes are %s", got)
		}
		r.must(r.setup.End(r.Context()))
		r.drive.mu.Lock()
		r.drive.reading = false
		r.drive.mu.Unlock()
		r.must(r.library.Change(r.Context(), func(tx *library.Tx) error { return errors.Join(tx.Lose("T002"), tx.Retire("T003")) }))
		docs := r.blank()
		r.put(map[string]string{"docs/file.bin": "docs"})
		r.archive("docs", docs)

		r.lose()
		for _, tp := range []*fake.Tape{tapes[1], docs, tapes[0], tapes[2]} {
			r.read(tp)
		}
		if got := r.ended(); got != "T001 ok, damaged; T002 lost, damaged; T003 retired, damaged; T004 ok" {
			r.Errorf("the tapes are %s", got)
		}

		// The lists can be read now, and only a tape that counts gets its files.
		for _, tp := range tapes {
			r.must(errors.Join(tp.ClearFaults(), tp.Corrupt(copied, 100)))
		}
		r.read(tapes[0])
		r.says(r.read(tapes[1]), "T002 is lost in the catalog, so the files that were found on it were not added. If this is the tape, mark it as found")
		r.says(r.read(tapes[2]), "T003 is retired in the catalog, so the files that were found on it were not added.")
		if got := r.ended(); got != "T001 ok; T002 lost, skipped; T003 retired, skipped; T004 ok" {
			r.Errorf("with the lists, the tapes are %s", got)
		}
		r.must(r.setup.End(r.Context()))
		r.says(r.read(tapes[1]), "T002 is lost in the catalog")
		if got := notAdded(library.Tape{ID: "T002", Condition: library.Damaged}); !strings.HasSuffix(got, "Check it: the check adds them.") {
			r.Errorf("a damaged tape: %s", got)
		}
		r.must(r.library.Change(r.Context(), func(tx *library.Tx) error { return tx.Find("T002") }))
		if one, err := r.library.Tape(r.Context(), "T002"); err != nil || !one.Full {
			r.Errorf("something could be written behind unknown files: %+v, %v", one, err)
		}
		r.read(tapes[1])
		if got := strings.Join(r.rows("SELECT t.number FROM tapes t JOIN tape_files f ON f.tape_id = t.id WHERE f.readable = 1 ORDER BY t.number"), ""); got != "number=1 number=2 number=4 " {
			r.Errorf("files count on the tapes %s", got)
		}
		r.has(false, "T003 skipped")
	})
}

// If the list of a tape contradicts the catalog somewhere, the recovery takes the rest of it, says that
// something is missing, and ends with the other tapes.
func TestAListThatContradictsTheCatalog(t *testing.T) {
	with(t, func(r *rig) {
		games, docs := r.blank(), r.blank()
		r.put(things("games"))
		r.archive("games", games)
		r.put(things("docs"))
		r.archive("docs", docs)
		r.must(errors.Join(games.Corrupt(copied, 100), docs.Corrupt(copied, 100)))
		r.lose()
		r.read(docs)
		all, err := r.recovery.collected()
		r.must(err)
		r.changeList(all[0].dir, `"docs/Two/c.txt","","docs/Two"`, `"docs/Two/c.txt","",""`)
		r.read(games)
		if got := r.ended(); got != "T001 ok; T002 ok, damaged" {
			r.Errorf("the tapes are %s", got)
		}
		if on := r.onTapes(); !strings.Contains(on, "docs/One/large.bin") || !strings.Contains(on, "docs/One/b.txt") {
			r.Errorf("the rest of T002 is missing:\n%s", on)
		}
	})
}

// changeList changes a list of files that a job has kept in the data folder.
func (r *rig) changeList(dir, old, to string) {
	r.Helper()
	path, about := filepath.Join(dir, filepath.FromSlash(manifest)), filepath.Join(dir, filepath.FromSlash(description))
	content, err := os.ReadFile(path)
	r.must(err)
	in, err := zstd.NewReader(nil)
	r.must(err)
	defer in.Close()
	content, err = in.DecodeAll(content, nil)
	r.must(err)
	changed := strings.ReplaceAll(string(content), old, to)
	if changed == string(content) {
		r.Fatalf("the list does not have %s:\n%s", old, content)
	}
	out, err := zstd.NewWriter(nil)
	r.must(err)
	content = out.EncodeAll([]byte(changed), nil)
	r.must(errors.Join(out.Close(), os.WriteFile(path, content, 0o600)))
	var info ontape.Info
	r.must(readJSON(about, &info))
	info.Files[0].Size, info.Files[0].SHA256 = int64(len(content)), sha256.Sum256(content)
	r.must(writeJSON(about, info))
}
