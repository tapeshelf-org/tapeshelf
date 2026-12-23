package rebuilding

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/ontape"
	"github.com/tapeshelf-org/tapeshelf/internal/paging"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
)

// moving is a rig with a collection on several LTO-5 tapes and a newer drive.
type moving struct {
	*rig
	to     tape.Generation
	other  *fake.Drive              // reads the old tapes next to r.fake, or nil
	copy   int                      // which one the next tape is, or 0 for the first
	first  int                      // the first volume of the next tape, which is one of an earlier move, or 0
	next   tape.Generation          // of the next tape, or 0 for LTO-5
	open   bool                     // the next old tape can still get files
	has    map[string][]byte        // what is on the old tapes, by its path; the last version
	on     map[string][]onOld       // by the number of the old tape
	places map[string]map[int64]int // what the catalog said before the job
}

type onOld struct {
	path    string
	content []byte
	pack    bool
	next    bool   // it is in the second pack of the tape, and not in the first one
	as      string // its name on the tape, or "" for its path
	whole   []byte // the file of which content is the first part, or nil
}

// all is the content of the whole file.
func (f onOld) all() []byte {
	if f.whole != nil {
		return f.whole
	}
	return f.content
}

// withMoves is with, for a collection that is going to move. two adds an LTO-5 drive that reads.
func withMoves(t *testing.T, two bool, f func(*testing.T, *moving)) {
	t.Helper()
	withMovesTo(t, 7, two, jobtest.Everywhere, f)
}

// withMovesTo gives the drive that writes a spool for that many bytes, if it is not 0.
func withMovesTo(t *testing.T, to tape.Generation, two bool, spool int64, f func(*testing.T, *moving)) {
	t.Helper()
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := &rig{t: t, dir: t.TempDir(), nas: t.TempDir(), staging: t.TempDir(), mounted: "nas"}
		r.free.Store(1e15)
		m := &moving{rig: r, to: to, has: map[string][]byte{}, on: map[string][]onOld{}}
		var err error
		r.shelf, err = fake.Open(t.TempDir())
		r.must(err)
		r.fake, err = r.shelf.AddDrive(fake.DriveOptions{Serial: "HU1", Generation: m.to, Speed: 1000})
		r.must(err)
		r.drive = &guard{Drive: jobtest.Watch(r.fake), r: r}
		if two {
			r.free.Store(0) // nothing can go through the staging folder
			m.other, err = r.shelf.AddDrive(fake.DriveOptions{Serial: "HU2", Generation: 5, Speed: 1000})
			r.must(err)
			r.second = &guard{Drive: jobtest.Watch(m.other), r: &rig{t: t}}
		}
		r.spools(spool)
		r.start(storetest.New(t))
		defer r.end()
		_, err = r.catalog.AddCollection(t.Context(), catalog.Collection{Slug: "games", Name: "Games", Kind: "archive", LabelName: "Games", Copies: 1, CreatedAt: time.Now()})
		r.must(err)
		r.must(r.catalog.SetScannedMount(t.Context(), "", "nas"))
		f(t, m)
	})
}

// three writes three volumes. They have the same names for other things: a pack of the folder b, a
// newer version of a/1, and an empty file.
func (m *moving) three() {
	m.t.Helper()
	m.volume(1, one("a/1"), one("b/empty"), one("a/2"), packOf("b/one"), packOf("b/two"), one("c/large"))
	m.volume(2, packOf("b/five"), packOf("b/six"), one("b/empty"), onOld{path: "a/1", content: bytes.Repeat([]byte("newer "), 5000)}, one("d/more"))
	m.volume(3, one("e/1"), one("e/2"))
	m.remember()
}

func one(name string) onOld { return onOld{path: name, content: content(name)} }

func packOf(name string) onOld { return onOld{path: name, content: content(name), pack: true} }

// volume writes a volume by hand, from files that are on the NAS too.
func (m *moving) volume(n int, all ...onOld) {
	r := m.rig
	r.t.Helper()
	r.hands++
	job, ctx := int64(1000+r.hands), r.t.Context()
	id, err := r.catalog.StartScan(ctx, time.Now())
	r.must(err)
	b := catalog.Batch{Scan: id, Collection: 1}
	for _, f := range all {
		m.has[f.path] = f.all()
		r.put(f.path, f.all())
		b.Found = slices.DeleteFunc(b.Found, func(before catalog.Found) bool { return before.Path == f.path })
		b.Found = append(b.Found, catalog.Found{Path: f.path, Item: filepath.Dir(f.path), Size: int64(len(f.all())), ModTime: catalogtest.Now, SHA256: new(catalog.SHA256(sha256.Sum256(f.all())))})
	}
	_, err = r.catalog.RecordScan(ctx, b)
	r.must(err)

	tp, err := r.shelf.AddTape(fake.TapeOptions{Generation: max(m.next, 5), Capacity: capacity})
	r.must(err)
	drive, err := r.shelf.AddDrive(fake.DriveOptions{Serial: fmt.Sprint("HAND", r.hands), Generation: max(m.next, 5), Speed: fake.Instant})
	r.must(err)
	r.must(errors.Join(drive.Insert(tp), drive.Load(ctx)))
	status, err := drive.Status(ctx)
	r.must(err)
	var made library.Tape
	r.must(r.library.Change(ctx, func(t *library.Tx) (err error) {
		if _, err = t.Reserve(job, library.Target{Collection: "games", Volume: n, Copy: max(m.copy, 1), Instead: m.first > 0, Moves: m.first > 0, From: m.first}); err == nil {
			made, err = t.Begin(job, *status.Tape)
		}
		return err
	}))
	r.must(drive.Format(ctx, tape.FormatOptions{Name: made.Name, Barcode: made.Barcode}))
	v, err := drive.Mount(ctx, tape.ReadWrite)
	r.must(err)
	r.must(r.library.Change(ctx, func(t *library.Tx) (err error) {
		made, err = t.Formatted(job, v.Info(), tape.Usage{Capacity: capacity, Free: capacity})
		return err
	}))

	var names []string
	var entries []catalog.Written
	put := func(name string, content []byte, e catalog.Written) {
		w, err := v.Create(ctx, name, catalogtest.Now)
		r.must(err)
		_, err = w.Write(content)
		r.must(errors.Join(err, w.Close()))
		e.Size = int64(len(content))
		names, entries = append(names, name), append(entries, e)
	}
	of := func(f onOld) catalog.WrittenContent {
		known := r.known(f.path)
		return catalog.WrittenContent{File: known.ID, Size: known.Size, ModTime: known.ModTime, SHA256: sha256.Sum256(f.all())}
	}
	packs := map[string][]onOld{}
	for _, f := range all {
		switch {
		case f.next:
			packs["b/pack-0002.tar"] = append(packs["b/pack-0002.tar"], f)
		case f.pack:
			packs["b/pack-0001.tar"] = append(packs["b/pack-0001.tar"], f)
		case f.whole != nil:
			put(f.path+".part-000000000000000", f.content, catalog.Written{PartSHA256: new(catalog.SHA256(sha256.Sum256(f.content))), Content: new(of(f))})
		default:
			put(cmp.Or(f.as, f.path), f.content, catalog.Written{Content: new(of(f))})
		}
	}
	for _, name := range slices.Sorted(maps.Keys(packs)) {
		tar, members := r.packAll(packs[name])
		for i, f := range packs[name] {
			members[i].WrittenContent = of(f)
		}
		put(name, tar, catalog.Written{Pack: &catalog.WrittenPack{Item: r.known(packs[name][0].path).Item, Members: members}})
	}
	r.must(v.Sync())
	for i, name := range names {
		on, err := v.Stat(name)
		r.must(err)
		entries[i].Partition, entries[i].Block = on.Position.Partition, on.Position.Block
	}
	ids, err := r.catalog.RecordWritten(ctx, made.Row, job, time.Now(), entries)
	r.must(errors.Join(err, r.catalog.Verified(ctx, ids, time.Now())))
	made = r.tapeOf(made.ID)
	writer := &ontape.Writer{Catalog: r.catalog, Backups: noBackups{}, TempDir: r.t.TempDir(), Program: "by hand"}
	_, err = writer.Write(ctx, v, made, ontape.Collection{ID: "games", Name: "Games", Kind: "archive"})
	r.must(err)
	usage, err := v.Usage()
	r.must(errors.Join(err, v.Unmount(), drive.Eject(), drive.TakeOut()))
	r.must(r.library.Change(ctx, func(t *library.Tx) error {
		if err := t.Written(made.ID, usage); err != nil || m.open {
			return err
		}
		return t.Fill(made.ID)
	}))
	r.old = append(r.old, tp)
	if r.second != nil {
		r.second.r.old = append(r.second.r.old, tp)
	}
	m.on[made.ID] = all
}

// counted says which tapes count for each file.
func (m *moving) counted() map[string]map[int64]int {
	m.t.Helper()
	all := map[string]map[int64]int{}
	for name := range m.has {
		f := m.known(name)
		on := map[int64]int{}
		for _, l := range f.Locations {
			if l.Readable {
				on[l.Tape]++
			}
		}
		all[name] = on
	}
	return all
}

func (m *moving) remember() { m.places = m.counted() }

// wantOld says that nothing has changed for the old tapes: they are the only ones that count.
func (m *moving) wantOld() {
	m.t.Helper()
	for name, was := range m.places {
		if now := m.counted()[name]; !maps.Equal(now, was) {
			m.t.Errorf("%s counts on %v now, and before it did on %v", name, now, was)
		}
	}
	for number := range m.on {
		if t := m.tapeOf(number); t.Condition != library.OK || t.ReplacedBy != "" {
			m.t.Errorf("%s is %s now", number, t.Condition)
		}
	}
}

// blank is a tape to which the collection moves.
func (m *moving) blank() *fake.Tape {
	m.t.Helper()
	tp, err := m.shelf.AddTape(fake.TapeOptions{Generation: m.to, Capacity: capacity})
	m.must(err)
	m.made = append(m.made, tp)
	return tp
}

func (m *moving) start() int64 {
	m.t.Helper()
	j, err := m.engine.Queue(m.t.Context(), MoveRequest{Collection: "games"}.Spec())
	m.must(err)
	return j.ID
}

// bring puts a tape where a job wants it.
func (m *moving) bring(reason job.Reason, number, drive string) {
	m.t.Helper()
	var tp *fake.Tape
	switch reason {
	case job.ReasonTape:
		tp = m.tape(number)
	case job.ReasonBlankTape:
		if tp = m.inside; tp == nil || tp.State().Content != tape.ContentBlank {
			tp = m.blank()
		}
	default:
		return
	}
	if drive == "HU2" && m.other.PoweredOn() { // otherwise the job can have the tape in the other one
		if m.inside == tp {
			m.must(errors.Join(m.fake.Eject(), m.fake.TakeOut()))
			m.inside = nil
		}
		if inside := m.second.r.inside; inside != tp || tp.State().Ejected {
			m.must(errors.Join(m.other.Eject(), m.other.TakeOut()))
			m.second.r.inside = tp
			m.must(m.other.Insert(tp))
		}
		return
	}
	if m.second != nil && m.second.r.inside == tp {
		m.must(m.other.PullOut())
		m.second.r.inside = nil
	}
	if m.inside != tp || tp.State().Ejected {
		m.insert(tp)
	}
}

// serve brings every tape that a job asks for, until it ends or until is true.
func (m *moving) serve(id int64, until func(*job.Job) bool) *job.Job {
	m.t.Helper()
	for range 6_000 {
		j := m.get(id)
		if j.State.Finished() || until != nil && until(j) {
			return j
		}
		switch w := j.Wait; {
		case j.State == job.Stopped:
			_, err := m.engine.Resume(m.t.Context(), id)
			m.must(err)
		case j.State == job.Waiting && w != nil && w.Reason == job.ReasonDecision && w.Otherwise == job.ReasonBlankTape:
			m.bring(w.Otherwise, "", w.Drive)
		case j.State == job.Waiting && w != nil:
			m.bring(w.Reason, w.Tape, cmp.Or(w.Drive, j.Drive))
			if w.Also != nil {
				m.bring(w.Also.Reason, w.Also.Tape, w.Also.Drive)
			}
		}
		m.wait(50 * time.Millisecond)
	}
	m.t.Fatalf("the job does not end: %s", m.says(id))
	return nil
}

func (m *moving) done(id int64) {
	m.t.Helper()
	if j := m.serve(id, nil); j.State != job.Done {
		m.t.Fatalf("the job has not ended well: %s", m.says(id))
	}
}

// wantMoved compares a new tape with the old ones: every file without those in lacks is there and was
// read back, and the list of what the tape lacks has the others.
func (m *moving) wantMoved(number string, old []string, lacks ...string) {
	m.t.Helper()
	t, tp := m.tapeOf(number), m.tape(number)
	if t.Condition != library.Standby || t.Generation != m.to || t.Missing != int64(len(lacks)) {
		m.t.Errorf("the library has %+v", t)
	}
	list, err := tp.Files()
	m.must(err)
	at, empty := map[tape.Position][]byte{}, map[string]bool{}
	for _, f := range list {
		if ontape.Own(f.Path) && !strings.HasPrefix(f.Path, "_tapeshelf/versions/") {
			continue
		}
		if f.Size == 0 {
			empty[ontape.Original(f.Path)] = true
			continue
		}
		at[f.Position], err = tp.ReadFile(f.Path)
		m.must(err)
	}
	var there [][]byte
	used := map[tape.Position]bool{}
	m.must(m.catalog.Recorded(m.t.Context(), t.Row, func(one catalog.Recorded) error {
		p := tape.Position{Partition: one.Partition, Block: one.Block}
		if one.Size == 0 {
			return nil
		}
		if int64(len(at[p])) != one.Size {
			m.t.Errorf("the catalog has %+v on %s, and nothing like that is there", one, number)
		}
		there, used[p] = append(there, at[p]), true
		return nil
	}))
	if len(used) != len(at) {
		m.t.Errorf("%s has %d files, and the catalog knows %d of them", number, len(at), len(used))
	}
	left, err := m.catalog.Unverified(m.t.Context(), t.Row, catalog.Recorded{}, 10)
	m.must(err)
	if len(left) > 0 {
		m.t.Errorf("%d files on %s were not read back", len(left), number)
	}
	for _, name := range old {
		for _, f := range m.on[name] {
			missing := !slices.ContainsFunc(there, func(has []byte) bool { return bytes.Contains(has, f.content) })
			if len(f.content) == 0 && !f.pack {
				missing = !empty[f.path]
			}
			if missing != slices.Contains(lacks, f.path) {
				m.t.Errorf("%s of %s is missing on %s: %v", f.path, name, number, missing)
			}
		}
	}
	page, err := m.catalog.MissingFiles(m.t.Context(), t.Row, paging.Request{Limit: 100})
	m.must(err)
	var listed []string
	for _, f := range page.Items {
		listed = append(listed, f.Path)
	}
	slices.Sort(listed)
	if !slices.Equal(listed, lacks) {
		m.t.Errorf("the list of what %s lacks is %v, want %v", number, listed, lacks)
	}
}

// describe reads what a new tape says about itself, and returns the manifests of old tapes there.
func (m *moving) describe(number string) (ontape.Info, []string) {
	m.t.Helper()
	tp := m.tape(number)
	list, err := tp.Files()
	m.must(err)
	var history []string
	for _, f := range list {
		if name, ok := strings.CutPrefix(f.Path, "_tapeshelf/history/"); ok {
			history = append(history, name)
		}
	}
	if m.inside == tp {
		m.must(errors.Join(m.fake.Eject(), m.fake.TakeOut()))
		m.inside = nil
	}
	m.hands++
	drive, err := m.shelf.AddDrive(fake.DriveOptions{Serial: fmt.Sprint("HAND", m.hands), Generation: m.to, Speed: fake.Instant})
	m.must(err)
	m.must(errors.Join(drive.Insert(tp), drive.Load(m.t.Context())))
	v, err := drive.Mount(m.t.Context(), tape.ReadOnly)
	m.must(err)
	folder, err := ontape.Open(m.t.Context(), v)
	m.must(err)
	m.must(folder.Check(m.t.Context()))
	m.must(errors.Join(v.Unmount(), drive.Eject(), drive.TakeOut()))
	slices.Sort(history)
	return folder.Info, history
}

// moved is what the job says about the old tapes of a new one.
func (m *moving) moved(id int64) *Moved {
	m.t.Helper()
	j, err := m.engine.Record(m.t.Context(), id)
	m.must(err)
	has, err := m.mover.Moved(j)
	m.must(err)
	return has
}

func TestMove(t *testing.T) {
	t.Parallel()
	for _, with := range []struct {
		two   bool
		spool int64
	}{{false, jobtest.Everywhere}, {true, jobtest.Everywhere}, {true, 5_000_000}} {
		two := with.two
		t.Run(fmt.Sprintf("two drives %v, spool %d", two, with.spool), func(t *testing.T) {
			withMovesTo(t, 7, two, with.spool, func(t *testing.T, m *moving) {
				m.three()
				id := m.start()
				m.done(id)
				m.wantMoved("T004", []string{"T001", "T002", "T003"})
				m.wantOld()
				m.wantEmpty()
				tp := m.tapeOf("T004")
				if tp.Name != "Games Vol. 1–3" || tp.Volume != 3 || tp.FirstVolume != 1 || tp.Full {
					t.Errorf("the new tape is %+v", tp)
				}
				info, history := m.describe("T004")
				if info.Incomplete || info.Full || info.FirstVolume != 1 || info.Volume != 3 {
					t.Errorf("the tape says %+v", info)
				}
				if want := []string{"T001.csv.zst", "T002.csv.zst", "T003.csv.zst"}; !slices.Equal(history, want) {
					t.Errorf("the tape has the manifests %v", history)
				}
				for _, s := range m.get(id).Steps {
					if two && s.Name == job.StepRead {
						t.Error("something went through the staging folder")
					}
				}
				m.wantSays(id, "Everything on T001 is on T004: 6 files.", "T004 has everything that is on T001, T002 and T003")
			})
		})
	}
}

// What an old tape cannot give comes from the NAS if that has the same content still. The rest is named.
func TestMoveWithUnreadableFiles(t *testing.T) {
	t.Parallel()
	for _, two := range []bool{false, true} {
		t.Run(fmt.Sprintf("two drives %v", two), func(t *testing.T) {
			withMoves(t, two, func(t *testing.T, m *moving) {
				m.three()
				m.free.Store(1e15) // a little goes through the folder, also with two drives
				m.must(errors.Join(m.tape("T001").MakeUnreadable("a/2", 10), m.tape("T001").Corrupt("c/large", 10), m.tape("T002").MakeUnreadable("d/more", 10)))
				m.put("c/large", []byte("somebody has changed it since the last scan"))
				m.must(os.Remove(filepath.Join(m.nas, "d/more")))
				id := m.start()
				m.done(id)
				m.wantMoved("T004", []string{"T001", "T002", "T003"}, "c/large", "d/more")
				m.wantEmpty()
				m.wantSays(id, "“c/large” on the NAS is not the file any more that was archived, so it was not used.", "“d/more” is nowhere any more.",
					"5 files of T001 are on T004. 1 file came from the NAS. 1 file is missing", "T004 has what could be read of T001, T002 and T003", "2 files are missing")
				from := m.moved(id).Tapes[0].From
				for i, want := range []MovedFrom{{Tape: "T001", Volume: 1, Files: 6, FromNAS: 1, Missing: 1, Changed: 1}, {Tape: "T002", Volume: 2, Files: 5, Missing: 1}, {Tape: "T003", Volume: 3, Files: 2}} {
					if got := from[i]; fmt.Sprint(got) != fmt.Sprint(want) {
						t.Errorf("the job says %+v, want %+v", got, want)
					}
				}
				m.notReplaced(id, Replacement{}, "2 files are missing on the new tapes", map[string]any{"missing_files": int64(2)})
				m.notReplaced(id, Replacement{Missing: 1}, "2 files are missing on the new tapes", map[string]any{"missing_files": int64(2)})
				for number, has := range m.on { // reading has found it, so the old tape is suspect, but it counts
					if now := m.tapeOf(number); now.Condition != library.OK || now.Missing != 0 || len(has) == 0 {
						t.Errorf("%s is %+v", number, now)
					}
				}
				_, err := m.mover.Replace(t.Context(), id, Replacement{Missing: 2})
				m.must(err)
				if tp := m.tapeOf("T004"); tp.Condition != library.OK || tp.Missing != 2 {
					t.Errorf("the new tape is %+v", tp)
				}
			})
		})
	}
}

func (m *moving) refused(code fault.Code, says string) {
	m.t.Helper()
	_, err := m.engine.Queue(m.t.Context(), MoveRequest{Collection: "games"}.Spec())
	if f, ok := errors.AsType[*fault.Error](err); !ok || f.Code != code || !strings.Contains(f.Message, says) {
		m.t.Errorf("the job gets %v, want %s with %q", err, code, says)
	}
}
