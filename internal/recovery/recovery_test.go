package recovery

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/collection/archiving"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// three writes three tapes on three days: games, docs and music. Each has a file of its own and
// a pack of small ones.
func (r *rig) three() (games, docs, music *fake.Tape) {
	r.Helper()
	games, docs, music = r.blank(), r.blank(), r.blank()
	r.put(things("games"))
	r.archive("games", games)
	r.put(things("docs"))
	r.archive("docs", docs)
	r.put(things("music"))
	r.archive("music", music)
	return games, docs, music
}

func things(name string) map[string]string {
	return map[string]string{
		name + "/One/large.bin": strings.Repeat(name+" large ", 200_000),
		name + "/One/a.txt":     "a of " + name, name + "/One/b.txt": "b of " + name, name + "/One/empty": "",
		name + "/Two/c.txt": "c of " + name, name + "/Two/same.txt": "a of " + name,
	}
}

// exceptions are the tables of which a recovered catalog does not have everything, and why.
// A slower drive would show one more difference: the job notes when the newest tape was
// written once more after it has put the copy on it, so there its times are some seconds
// earlier.
var exceptions = map[string]string{
	"jobs":           "the copy on a tape is from a moment when the job that has written it was not done yet",
	"job_steps":      "as jobs",
	"job_log":        "as jobs",
	"setup_state":    "the setup ends once more, when the user has looked at everything",
	"recovery_state": "it says that the catalog was recovered",
}

// same compares two catalogs table by table.
func (r *rig) same(want, got map[string][]string) {
	r.Helper()
	for i, row := range got["folders"] {
		if !strings.Contains(row, "unseen=1") {
			r.Errorf("a scan has seen the folder %s", row)
		}
		got["folders"][i] = strings.Replace(row, "unseen=1", "unseen=0", 1)
	}
	for i, row := range want["collections"] { // no tape has the command before a snapshot
		want["collections"][i] = strings.Replace(row, `"pre_command":"",`, "", 1)
	}
	for _, table := range slices.Sorted(maps.Keys(want)) {
		if _, ok := exceptions[table]; !ok && !slices.Equal(want[table], got[table]) {
			r.Errorf("the table %s has\n%s\nwant\n%s", table, strings.Join(got[table], "\n"), strings.Join(want[table], "\n"))
		}
	}
	if len(want) != len(got) || len(want) < 30 {
		r.Errorf("one catalog has %d tables and the other one %d", len(want), len(got))
	}
}

func TestRecoverInAnyOrder(t *testing.T) {
	t.Parallel()
	for _, order := range [][]int{{0, 1, 2}, {2, 1, 0}, {1, 2, 0}} {
		t.Run(fmt.Sprint(order), func(t *testing.T) {
			with(t, func(r *rig) {
				var tapes [3]*fake.Tape
				tapes[0], tapes[1], tapes[2] = r.three()
				want, before := r.dump(), r.trees(tapes[:]...)
				r.lose()
				r.has(false, "")
				for _, i := range order {
					r.read(tapes[i])
				}
				s := r.has(true, "T001 read, T002 read, T003 source")
				if s.Read == nil || s.Read.Tape != "T003" || s.Read.Tapes != 3 || s.Read.Collections != 3 || s.Read.Files != 18 {
					r.Errorf("the source is %+v", s.Read)
				}
				r.same(want, r.dump())
				if got := r.trees(tapes[:]...); got != before {
					r.Errorf("the tapes have\n%s\nand had\n%s", got, before)
				}
			})
		})
	}
}

func (r *rig) fails(err error, code fault.Code, part string) {
	r.Helper()
	if f, ok := errors.AsType[*fault.Error](err); !ok || f.Code != code || !strings.Contains(f.Message, part) {
		r.Errorf("the error is %v, want %s with %q", err, code, part)
	}
}

// onTapes is everything that a catalog says about the tapes and the files on them, by names
// and not by the numbers of the rows, which are others if it was made from the lists of files.
func (r *rig) onTapes() string {
	r.Helper()
	const paths = `WITH RECURSIVE at (id, path) AS (
		SELECT id, name FROM dirs WHERE parent_id IS NULL UNION ALL
		SELECT d.id, at.path || '/' || d.name FROM dirs d JOIN at ON d.parent_id = at.id
	), named AS (SELECT f.*, at.path || '/' || f.name AS path FROM files f JOIN at ON at.id = f.dir_id) `
	var all []string
	for _, query := range []string{
		`SELECT t.prefix, t.number, t.volume_uuid, t.formatted_at, t.written_at, t.generation, t.cartridge, t.used_bytes, t.own_bytes, t.full_at, v.number AS volume, c.slug
			FROM tapes t JOIN volumes v ON v.id = t.volume_id JOIN collections c ON c.id = v.collection_id`,
		`SELECT t.number, tf.partition, tf.start_block, tf.name, tf.size, tf.part_offset, hex(tf.part_sha256) AS part, tf.written_at, tf.verified_at, n.path, hex(c.sha256) AS sha, c.size AS whole
			FROM tape_files tf JOIN tapes t ON t.id = tf.tape_id JOIN named n ON n.id = tf.file_id JOIN contents c ON c.id = tf.content_id`,
		`SELECT t.number, tf.partition, tf.start_block, tf.name, tf.size, tf.written_at, tf.verified_at, m.offset, n.path, hex(c.sha256) AS sha
			FROM tape_files tf JOIN tapes t ON t.id = tf.tape_id JOIN pack_members m ON m.pack_id = tf.pack_id
			JOIN named n ON n.id = m.file_id JOIN contents c ON c.id = m.content_id`,
		`SELECT n.path, n.nas, n.n, n.size, n.mtime, hex(c.sha256) AS sha, i.name AS item, i.files, i.unsaved_files, i.gone_files
			FROM named n JOIN contents c ON c.id = n.content_id JOIN items i ON i.id = n.item_id`,
		`SELECT slug, name, kind, items, on_tape_bytes FROM collections`,
	} {
		all = append(all, r.rows(paths+query)...)
	}
	return strings.Join(all, "\n")
}

const (
	description = "_tapeshelf/tape.json"
	manifest    = "_tapeshelf/manifest.csv.zst"
	copied      = "_tapeshelf/catalog.db.zst"
)

// The copies of the catalog on the newer tapes are damaged, so their lists of files are used.
func TestRecoverWithoutCopies(t *testing.T) {
	t.Parallel()
	for name, damaged := range map[string][]int{"the newest": {2}, "two": {1, 2}, "all": {0, 1, 2}} {
		t.Run(name, func(t *testing.T) {
			with(t, func(r *rig) {
				var tapes [3]*fake.Tape
				tapes[0], tapes[1], tapes[2] = r.three()
				want := r.onTapes()
				if none := r.rows("SELECT number FROM tapes WHERE coalesce(own_bytes, 0) = 0"); len(none) > 0 {
					r.Errorf("nobody knows how large the descriptions of these tapes are: %v", none)
				}
				for _, i := range damaged {
					r.must(tapes[i].Corrupt(copied, 100))
				}
				r.lose()
				for i, tp := range tapes {
					told := r.read(tp)
					if slices.Contains(damaged, i) {
						r.says(told, "The copy of the catalog on T00"+fmt.Sprint(i+1)+" is damaged, so only the list of its own files is used.")
						r.says(told, "with a warning: true")
					}
				}
				if got := r.onTapes(); got != want {
					r.Errorf("the catalog has\n%s\nwant\n%s", got, want)
				}
				s := r.has(true, map[string]string{
					"the newest": "T001 read, T002 source, T003 read", "two": "T001 source, T002 read, T003 read", "all": "T001 read, T002 read, T003 read",
				}[name])
				if (s.Read == nil) != (len(damaged) == 3) {
					r.Errorf("the source is %+v", s.Read)
				}
			})
		})
	}
}

// more writes to the first tape once more, so the third one does not know everything.
func (r *rig) more(games *fake.Tape) {
	r.Helper()
	r.put(map[string]string{"games/Three/new.bin": strings.Repeat("new", 10_000), "games/One/a.txt": "another a of games"})
	r.archive("games", games)
}

func TestAsksForNewerTapes(t *testing.T) {
	with(t, func(r *rig) {
		games, docs, music := r.three()
		r.more(games)
		want := r.dump()
		r.lose()
		r.read(music)
		// T003 does not know whether something came after it.
		r.has(true, "T001 wanted, T002 wanted, T003 source")
		if r.rounds != 0 {
			r.Error("a catalog that is not complete is in use")
		}
		r.fails(r.recovery.Skip(r.Context(), "T003"), fault.Conflict, "has everything on T003")
		r.fails(r.recovery.Skip(r.Context(), "T009"), fault.NotFound, "no tape T009")
		r.read(docs)
		r.has(true, "T001 wanted, T002 read, T003 source")
		r.read(games)
		r.has(true, "T001 source, T002 read, T003 read")
		r.same(want, r.dump())
	})
}

// After the setup, or with a catalog from an old backup, the tapes that it does not know are
// added, also with the collections of which it has never heard.
func TestUnknownTapesAfterTheSetup(t *testing.T) {
	with(t, func(r *rig) {
		games, docs, music := r.three()
		want := r.onTapes()
		r.lose()
		r.read(games)
		r.must(r.setup.End(r.Context()))
		r.read(music)
		r.read(docs)
		r.read(docs)
		if got := r.onTapes(); got != want {
			r.Errorf("the catalog has\n%s\nwant\n%s", got, want)
		}
		r.has(false, "")
	})
}

// What was left out is in the catalog as such, nothing is written to it, and reading it later
// completes the catalog.
func TestSkip(t *testing.T) {
	t.Parallel()
	for _, when := range []string{"before the end of the setup", "afterwards"} {
		t.Run(when, func(t *testing.T) {
			with(t, func(r *rig) {
				games, docs, music := r.three()
				r.more(games)
				want := r.onTapes()
				r.lose()
				r.read(music)
				r.must(r.recovery.Skip(r.Context(), "T001"))
				r.must(r.recovery.Skip(r.Context(), "T001"))
				r.has(true, "T001 skipped, T002 wanted, T003 source")
				r.read(docs)
				r.has(true, "T001 skipped, T002 read, T003 source")
				if r.rounds != 1 {
					r.Errorf("the instance started again %d times", r.rounds)
				}
				if got := r.onTapes(); got == want || strings.Contains(got, "new.bin") {
					r.Errorf("the catalog has what nobody has read:\n%s", got)
				}
				tapes, err := r.library.Tapes(r.Context())
				if r.must(err); !tapes[0].Full || tapes[1].Full || tapes[2].Full {
					r.Errorf("the tapes are %+v", tapes)
				}
				if when == "afterwards" {
					r.must(r.setup.End(r.Context()))
					r.restart()
					r.has(false, "T001 skipped")
				}
				r.read(games)
				got := r.onTapes()
				if got != want {
					r.Errorf("the catalog has\n%s\nwant\n%s", got, want)
				}
				if when == "afterwards" {
					r.has(false, "")
					if _, err := os.Stat(filepath.Join(r.data, Folder)); err == nil {
						r.Error("the folder is still there")
					}
				} else {
					r.has(true, "T001 source, T002 read, T003 read")
				}
			})
		})
	}
}

// restart is the end of the process, and the next one.
func (r *rig) restart() {
	r.Helper()
	r.close()
	r.open(r.data)
}

// withoutTimes takes out of onTapes when the tapes were written the last time.
func withoutTimes(all string) (rest string, times []int) {
	rest = regexp.MustCompile(`volume_uuid=.*`).ReplaceAllStringFunc(all, func(row string) string {
		return regexp.MustCompile(`(written|full)_at=\d+`).ReplaceAllStringFunc(row, func(one string) string {
			name, at, _ := strings.Cut(one, "=")
			n, _ := strconv.Atoi(at)
			times = append(times, n)
			return name
		})
	})
	return rest, times
}

// Parts of a file that is larger than a tape, and older versions, come back from the lists too.
func TestRecoverPartsAndVersions(t *testing.T) {
	with(t, func(r *rig) {
		first, second, third := r.blank(), r.blank(), r.blank()
		r.put(things("games"))
		r.archive("games", first)
		r.put(map[string]string{"games/One/a.txt": "another a of games", "games/One/large.bin": "small now"})
		r.archive("games", first)
		r.put(map[string]string{"films/film.mkv": strings.Repeat("a long film. ", 2_000_000)})
		r.wait(24 * time.Hour)
		r.insert(second)
		j, err := r.engine.Queue(r.Context(), archiving.Spec("films", false))
		r.must(err)
		r.until(j.ID, job.Waiting)
		r.insert(third)
		r.until(j.ID, job.Done)
		want := r.onTapes()
		for _, tp := range []*fake.Tape{first, second, third} {
			r.must(tp.Corrupt(copied, 100))
		}
		r.lose()
		r.read(third)
		r.read(first)
		r.read(second)
		r.has(true, "T001 read, T002 read, T003 read")
		// The tape does not say how often a file was changed, only which version is the newest.
		got := r.onTapes()
		rest, times := withoutTimes(got)
		wantRest, wantTimes := withoutTimes(want)
		// A tape is described a moment before the catalog stores that, which can be another second.
		if rest != wantRest || !slices.EqualFunc(times, wantTimes, func(got, want int) bool { return got == want || got == want-1 }) {
			r.Errorf("the catalog has\n%s\nwant\n%s", got, want)
		}
	})
}
