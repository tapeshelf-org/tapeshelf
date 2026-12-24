package checking

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/filemeta"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/pack"
	"github.com/tapeshelf-org/tapeshelf/internal/pipeline"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// tar returns a pack with files that the catalog does not know.
func (r *rig) tar(paths ...string) []byte {
	r.t.Helper()
	var all []pack.Member
	for _, p := range paths {
		file := filepath.Join(r.t.TempDir(), "file")
		r.must(os.WriteFile(file, []byte("content of "+p), 0o644))
		all = append(all, pack.Member{Name: p, Size: int64(len("content of " + p)), Source: pipeline.Disk{Path: file}, Owner: &filemeta.Owner{UID: 1000, GID: 100, Mode: 0o640}})
	}
	p, err := pack.New(all)
	r.must(err)
	source, err := p.Open()
	r.must(err)
	tar, err := io.ReadAll(source)
	r.must(errors.Join(err, source.Check(), source.Close()))
	return tar
}

func (r *rig) unlisted(number string) {
	r.t.Helper()
	r.must(r.library.Change(r.t.Context(), func(tx *library.Tx) error { return tx.SetUnlisted(number, true) }))
}

// at returns the files with some paths that the catalog has.
func (r *rig) at(paths ...string) map[string]catalog.File {
	r.t.Helper()
	files, err := r.catalog.FilesAt(r.t.Context(), "games", paths)
	r.must(err)
	return files
}

func TestACheckLearnsWhatIsOnATape(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		whole := []byte("content of new/whole")
		tp, number := r.tape(1, func(h *hand) {
			all(h)
			h.put("new/pack-0007.tar", r.tar("new/x/1", "new/x/2", "new/3"))
			h.put("new/whole", whole)
			h.put("new/none", nil)
			h.put("alone/large.iso.part-000000001000000", []byte("the second part"))
			// The first one was interrupted. The second one is the newer version.
			h.put("twice/file", []byte("the beg"))
			h.put("_tapeshelf/versions/2/twice/file", []byte("the beginning and the end"))
			h.put("_tapeshelf/versions/2/b/one", []byte("not what the catalog has"))
		})
		r.unlisted(number)
		check := r.untouched(tp)
		id := r.check(tp, number)
		r.wantPassed(number)
		check()
		if r.tapeOf(number).Unlisted {
			t.Error("the catalog still may lack files")
		}
		r.says(id, "T001 has 7 files, or packs, that the catalog does not know.", "If several files had the same content, the tape has it once, and only that list had their other paths.", "The catalog has the content of every file now that is on T001.", "T001 was read back, 18 files. Nothing is wrong.")
		if log := r.lines(id); strings.Contains(log, "but the catalog does not know it") {
			t.Errorf("the log says %s", log)
		}

		row := r.tapeOf(number).Row
		want := map[string]string{
			"new/x/1": "content of new/x/1", "new/x/2": "content of new/x/2", "new/3": "content of new/3", "new/whole": string(whole), "new/none": "",
			"alone/large.iso.part-000000001000000": "the second part", "twice/file": "the beginning and the end",
		}
		found := r.at(slices.Collect(maps.Keys(want))...)
		for name, text := range want {
			f := found[name]
			if f.SHA256 == nil || *f.SHA256 != sha256.Sum256([]byte(text)) || f.NAS != catalog.Left || len(f.Locations) == 0 || f.Locations[0].Tape != row || !f.Locations[0].Readable {
				t.Errorf("%s is %+v", name, f)
			}
			if inNew := strings.HasPrefix(name, "new/"); inNew != (f.Item != 0 && f.Item == found["new/3"].Item) {
				t.Errorf("%s belongs to the item %d", name, f.Item)
			}
		}
		// What the catalog had stays the current version, and the other one is kept too.
		if one := r.at("b/one")["b/one"]; *one.SHA256 != sha256.Sum256(content("b/one")) || one.NAS != catalog.Present {
			t.Errorf("b/one is %+v", one)
		}
		sum, err := r.catalog.SumToCheck(t.Context(), row)
		r.must(err)
		if sum.Files != 18 {
			t.Errorf("the catalog has %d files on the tape, want 18", sum.Files)
		}
		// Nothing is left to learn, so the next check reads everything once.
		before := r.drive.bytes()
		again := r.queue(number)
		r.until(again, job.Done)
		if read := r.drive.bytes() - before; read > sum.Bytes+100_000 {
			t.Errorf("%d bytes were read of %d", read, sum.Bytes)
		}
	})
}

// If something cannot be read, nobody may say that the catalog knows everything. What can be read is
// learned, and the next check learns the rest.
func TestACheckCannotLearnEverything(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		tp, number := r.tape(1, func(h *hand) {
			all(h)
			h.put("new/broken", content("new/broken"))
			h.put("new/pack-0007.tar", r.tar("new/x/1", "new/x/2"))
			h.put("new/pack-0008.tar", r.tar("new/x/3", "new/x/4")[:2_300]) // its writing was interrupted
			h.put("new/good", []byte("good"))
		})
		r.unlisted(number)
		r.must(errors.Join(tp.MakeUnreadable("new/broken", 10), tp.MakeUnreadable("new/pack-0007.tar", 1_600)))
		id := r.check(tp, number)
		if got := r.at("new/broken", "new/x/1", "new/x/3", "new/x/4", "new/good"); len(got) != 2 || got["new/x/3"].SHA256 == nil || got["new/good"].SHA256 == nil {
			t.Errorf("the catalog learns %+v", got)
		}
		if one := r.tapeOf(number); !one.Unlisted || !one.Suspect || !one.Full {
			t.Errorf("the tape is %+v", one)
		}
		p, facts := r.problem(number)
		if p == nil || !facts.Unlisted || facts.Unreadable != 0 || strings.Contains(p.Message, "Every file can be read") {
			t.Errorf("the problem is %+v with %+v", p, facts)
		}
		r.says(id, "“new/broken” on T001 cannot be read, and the catalog knows nothing about it.", "2 files on T001, or packs, cannot be read",
			"“new/pack-0008.tar” on T001 ends in the middle of a file", "Nobody can say whether they exist somewhere else.", "not all of them can be read")
		if log := r.lines(id); strings.Contains(log, "does no harm") || strings.Contains(log, "Nothing is wrong") {
			t.Errorf("the log says %s", log)
		}

		r.must(tp.ClearFaults())
		r.until(r.queue(number), job.Done)
		r.wantPassed(number)
		if got := r.at("new/broken", "new/x/1", "new/x/2"); len(got) != 3 || r.tapeOf(number).Unlisted {
			t.Errorf("after the second check, the catalog has %+v", got)
		}
	})
}

// A check learns what is on a damaged tape too. If something is wrong with the tape, such as its list, it stays
// damaged, and nothing on it counts. A rebuild finds everything in the catalog all the same.
func TestACheckLearnsWhatIsOnADamagedTape(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		list, file bool // what is damaged
		readable   bool // whether the files count at the end
		says       string
		left       string // what the plan for a new tape knows
	}{
		"nothing is wrong":      {says: "Nothing is wrong.", readable: true},
		"the list":              {list: true, says: "Every file can be read, but the description of the tape cannot", left: "12 read, 0 wrong, 0 not read: 0 NAS, 0 tapes, 0 only here, 0 nowhere"},
		"the list and one file": {list: true, file: true, says: "“new/broken” on T001 cannot be read", left: "11 read, 0 wrong, 0 not read: 0 NAS, 0 tapes, 0 only here, 0 nowhere"},
	} {
		t.Run(name, func(t *testing.T) {
			with(t, func(t *testing.T, r *rig) {
				tp, number := r.tape(1, func(h *hand) {
					all(h)
					h.put("new/pack-0007.tar", r.tar("new/x/1", "new/x/2"))
					h.put("new/broken", content("new/broken"))
				})
				r.describe(tp, number)
				if tt.list {
					r.must(tp.Corrupt("_tapeshelf/manifest.csv.zst", 60))
				}
				r.unlisted(number)
				_, err := r.library.Mark(t.Context(), number, library.Damaged)
				r.must(err)
				if tt.file {
					r.must(tp.MakeUnreadable("new/broken", 10))
				}
				check := r.untouched(tp)
				id := r.check(tp, number)
				check()
				r.says(id, tt.says)
				is := library.Damaged
				if tt.readable {
					r.wantPassed(number)
					is = library.OK
				} else if p, facts := r.problem(number); p == nil || facts.Unlisted != tt.file || !facts.Description || facts.Unreadable != 0 {
					t.Errorf("the problem is %+v with %+v", p, facts)
				}
				if one := r.tapeOf(number); one.Condition != is || one.Unlisted != tt.file {
					t.Errorf("the tape is %+v", one)
				}
				r.wantLeft(number, tt.left)
				known := r.at("a/1", "new/x/1", "new/x/2", "new/broken")
				if _, has := known["new/broken"]; has == tt.file {
					t.Errorf("the catalog knows new/broken: %t", has)
				}
				for name, f := range known {
					if len(f.Locations) != 1 || f.Locations[0].Readable != tt.readable {
						t.Errorf("%s is at %+v", name, f.Locations)
					}
				}
			})
		})
	}
}

// A tape with nothing that can be read is no tape of which everything can be read.
func TestADeadTapeWithoutAList(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		tp, number := r.tape(1, func(h *hand) { h.put("new/file", []byte("new")) })
		r.unlisted(number)
		r.must(tp.FailMounts())
		r.check(tp, number)
		if p, facts := r.problem(number); p == nil || !facts.Unlisted || strings.Contains(p.Message, "Every file can be read") {
			t.Errorf("the problem is %+v with %+v", p, facts)
		}
	})
}

// Files that the catalog does not know are no leftovers if the tape is newer than the catalog, such as after
// somebody has put an old backup in place. The list on the tape says what they are.
func TestATapeThatIsNewerThanTheCatalog(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"a good list", "a damaged list", "a list with files of another tape"} {
		damaged := name == "a damaged list"
		t.Run(name, func(t *testing.T) {
			with(t, func(t *testing.T, r *rig) {
				tp, number := r.tape(1, func(h *hand) {
					all(h)
					h.put("left/over", []byte("from a job that was interrupted"))
				})
				r.wait(time.Minute)
				if r.describe(tp, number); strings.HasSuffix(name, "another tape") {
					r.needsAnother(tp)
				}
				// The catalog goes back to a time before two of them were written.
				ids := map[string]int64{}
				page, err := r.catalog.ToCheck(t.Context(), r.tapeOf(number).Row, catalog.Recorded{}, 100)
				r.must(err)
				for _, f := range page {
					ids[f.Path] = f.ID
				}
				r.must(r.store.WriteTx(t.Context(), func(q *gen.Queries) error {
					return catalog.In(t.Context(), q).Forget([]int64{ids["b/two"], ids["b/three"]})
				}))
				if damaged {
					r.must(tp.Corrupt("_tapeshelf/manifest.csv.zst", 60))
				}

				id := r.check(tp, number)
				if r.tapeOf(number).Unlisted {
					t.Error("the catalog still may lack files")
				}
				r.says(id, "T001 has 3 files that the catalog does not know, and it was written after the last time")
				for _, name := range []string{"b/two", "b/three"} {
					if f := r.known(name); len(f.Locations) != 1 || !f.Locations[0].Readable {
						t.Errorf("%s is %+v", name, f)
					}
				}
				if got := r.at("on/another"); len(got) != 0 {
					t.Errorf("the catalog has a file of another tape: %+v", got)
				}
			})
		})
	}
}

// needsAnother lets a tape have a snapshot with a file on an earlier tape of its chain, T009.
func (r *rig) needsAnother(tp *fake.Tape) {
	r.t.Helper()
	read := func(name string) []byte {
		content, err := tp.ReadFile("_tapeshelf/" + name)
		r.must(err)
		return content
	}
	z, err := zstd.NewReader(nil)
	r.must(err)
	defer z.Close()
	list, err := z.DecodeAll(read("manifest.csv.zst"), nil)
	r.must(err)
	var line string
	for l := range strings.Lines(string(list)) {
		if strings.HasPrefix(l, "file,") && strings.Contains(l, `"b/two"`) {
			line = strings.TrimPrefix(strings.ReplaceAll(l, "b/two", "on/another"), "file")
		}
	}
	line = "earlier" + strings.TrimSuffix(line, ",,\n") + ",1,T009\n" // the last columns are snapshots and tape
	var packed bytes.Buffer
	out, err := zstd.NewWriter(&packed)
	r.must(err)
	_, err = out.Write(append(list, line...))
	r.must(errors.Join(err, out.Close()))

	var info ontape.Info
	r.must(json.Unmarshal(read("tape.json"), &info))
	info.ManifestLines++
	info.Chain = &ontape.Chain{Tape: 2, Tapes: []ontape.ChainTape{{Tape: "T009", Volume: 1, VolumeUUID: "another"}, {Tape: info.Tape, Volume: 2, VolumeUUID: info.VolumeUUID}}}
	info.Snapshots = []ontape.Snapshot{{Number: 1, Needs: []string{"T009"}, Files: 1}}
	for i := range info.Files {
		if info.Files[i].Name == "manifest.csv.zst" {
			info.Files[i].Size, info.Files[i].SHA256 = int64(packed.Len()), sha256.Sum256(packed.Bytes())
		}
	}
	said, err := json.Marshal(info)
	r.must(err)
	drive, err := r.shelf.AddDrive(fake.DriveOptions{Serial: "ANOTHER", Generation: 5, Speed: fake.Instant})
	r.must(err)
	r.must(errors.Join(drive.Insert(tp), drive.Load(r.t.Context())))
	v, err := drive.Mount(r.t.Context(), tape.ReadWrite)
	r.must(err)
	for name, content := range map[string][]byte{"manifest.csv.zst": packed.Bytes(), "tape.json": said} {
		w, err := v.Create(r.t.Context(), "_tapeshelf/"+name+".x", time.Time{})
		r.must(err)
		_, err = w.Write(content)
		r.must(errors.Join(err, w.Close(), v.Rename("_tapeshelf/"+name+".x", "_tapeshelf/"+name)))
	}
	folder, err := ontape.Open(r.t.Context(), v)
	r.must(err)
	earlier := 0
	r.must(folder.Earlier(r.t.Context(), func(ontape.Line) error { earlier++; return nil }))
	if earlier != 1 {
		r.t.Fatalf("the tape names %d files on another one, want 1", earlier)
	}
	r.must(errors.Join(v.Unmount(), drive.Eject(), drive.TakeOut()))
}

// describe writes the description to a tape.
func (r *rig) describe(tp *fake.Tape, number string) {
	r.t.Helper()
	drive, err := r.shelf.AddDrive(fake.DriveOptions{Serial: "OTHER", Generation: 5, Speed: fake.Instant})
	r.must(err)
	r.must(errors.Join(drive.Insert(tp), drive.Load(r.t.Context())))
	v, err := drive.Mount(r.t.Context(), tape.ReadWrite)
	r.must(err)
	writer := &ontape.Writer{Catalog: r.catalog, Backups: noBackups{}, TempDir: r.t.TempDir(), Program: "by hand"}
	_, err = writer.Write(r.t.Context(), v, r.tapeOf(number), ontape.Collection{ID: "games", Name: "Games", Kind: "archive"})
	r.must(errors.Join(err, v.Unmount(), drive.Eject(), drive.TakeOut()))
}

// nobody is a Taker that must get nothing.
type nobody struct{ Taker }

// Every other job made its plan with what the catalog has, so it does not begin with such a tape.
func TestOthersDoNotTakeATapeWithoutAList(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		tp, number := r.tape(1, all)
		r.unlisted(number)
		r.insert(tp)
		r.must(r.drive.Load(t.Context()))
		v, err := r.drive.Mount(t.Context(), tape.ReadOnly)
		r.must(err)
		defer v.Unmount()
		files, err := v.List(t.Context())
		r.must(err)
		w := &work{Kind: New(Config{Library: r.library, Catalog: r.catalog, Store: r.store}), c: &State{Tape: number, Row: r.tapeOf(number).Row}, taker: nobody{}}
		err = w.unlisted(t.Context(), v, files)
		if told, refused := errors.AsType[*fault.Error](err); !refused || told.Code != fault.Conflict || !strings.Contains(err.Error(), "Check T001 first") {
			t.Errorf("the job gets %v", err)
		}
	})
}

func TestTheItemOfAPack(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name  string
		files []string
		want  string
	}{
		{"games/a/pack-0001.tar", []string{"games/a/x/1", "games/a/x/2"}, "games/a"},
		{"_tapeshelf/versions/2/games/a/pack-0001.tar", []string{"games/a/1"}, "games/a"},
		{"games/pack-0001.tar", []string{"games/pack-0001.tar/x/1", "games/pack-0001.tar/y"}, "games/pack-0001.tar"}, // no tape can have such a folder
		{"pack-0001.tar", []string{"_tapeshelf/x/1", "_tapeshelf/y/2"}, "_tapeshelf"},
		{"pack-0001.tar", []string{"file"}, ""},
		{"games/a/pack-0001.tar", []string{"elsewhere/1"}, "elsewhere"},
		{"games/a/pack-0001.tar", nil, ""},
	} {
		if got := itemOf(tt.name, tt.files); got != tt.want {
			t.Errorf("%s with %q is of %q, want %q", tt.name, tt.files, got, tt.want)
		}
	}
}

// Without a list, the numbers in the names say which version of a file is newer. The place on the tape does not,
// because a move writes them in another order, and here all have the same time. One that can be read only later
// still finds its place.
func TestACheckLearnsTheOrderOfVersions(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		tp, number := r.tape(1, func(h *hand) {
			all(h)
			for _, n := range []int{3, 1, 5, 4, 2} {
				name := "often/file"
				if n > 1 {
					name = fmt.Sprintf("_tapeshelf/versions/%d/often/file", n)
				}
				h.put(name, fmt.Appendf(nil, "version %d", n))
			}
		})
		r.unlisted(number)
		r.must(tp.MakeUnreadable("_tapeshelf/versions/2/often/file", 0))
		r.check(tp, number)
		wants := func(want ...string) {
			t.Helper()
			var got []string
			for _, v := range r.at("often/file")["often/file"].Versions {
				for n := range 6 {
					if *v.SHA256 == sha256.Sum256(fmt.Appendf(nil, "version %d", n)) {
						got = append(got, fmt.Sprint("version ", n))
					}
				}
			}
			if !slices.Equal(got, want) {
				t.Errorf("the catalog has %q, want %q", got, want)
			}
		}
		wants("version 1", "version 3", "version 4", "version 5")
		r.must(tp.ClearFaults())
		r.until(r.queue(number), job.Done)
		r.wantPassed(number)
		wants("version 1", "version 2", "version 3", "version 4", "version 5")
	})
}
