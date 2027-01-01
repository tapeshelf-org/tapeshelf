package marking_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog/catalogtest"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/events"
	"github.com/tapeshelf-org/tapeshelf/internal/job/jobtest"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/drives"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/fake"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/marking"
)

const (
	serial   = "HU1"
	capacity = 100_000_000
	data     = "games/a"
	content  = "what nobody may touch"
)

// device is the drive. It counts what is done with it, and its cartridges can refuse a text.
type device struct {
	*fake.Drive
	mu      sync.Mutex
	mounts  []tape.MountMode
	chips   int
	refuses error
	onMount func(tape.MountMode)
}

func (d *device) Mount(ctx context.Context, mode tape.MountMode) (tape.Volume, error) {
	d.mu.Lock()
	d.mounts = append(d.mounts, mode)
	f := d.onMount
	d.mu.Unlock()
	if f != nil {
		f(mode)
	}
	return d.Drive.Mount(ctx, mode)
}

func (d *device) on(mount func(tape.MountMode)) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.onMount = mount
}

func (d *device) WriteChip(ctx context.Context, cartridge, text string) error {
	d.mu.Lock()
	d.chips++
	err := d.refuses
	d.mu.Unlock()
	if err != nil {
		return err
	}
	return d.Drive.WriteChip(ctx, cartridge, text)
}

// used returns what was done since the last call.
func (d *device) used() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	text := strings.TrimSpace(fmt.Sprint(d.mounts, " chip ", d.chips))
	d.mounts, d.chips = nil, 0
	return text
}

type rig struct {
	*testing.T
	shelf   *fake.Shelf
	drive   *device
	old     *fake.Tape // T001
	store   *store.Store
	library *library.Library
	drives  *drives.Registry
	stop    func()
}

// with runs f in a bubble. T001 is full, and T002 is the new tape that has not taken its place yet.
func with(t *testing.T, f func(*testing.T, *rig)) {
	t.Helper()
	withDrive(t, false, f)
}

// withDrive is with. A silent drive cannot say whether a tape has its end of data.
func withDrive(t *testing.T, silent bool, f func(*testing.T, *rig)) {
	t.Helper()
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := &rig{T: t, store: storetest.New(t)}
		var err error
		r.shelf, err = fake.Open(t.TempDir())
		r.must(err)
		drive, err := r.shelf.AddDrive(fake.DriveOptions{Serial: serial, Generation: 5, Speed: 100, EndUnknown: silent})
		r.must(err)
		r.drive = &device{Drive: drive}
		r.start()
		defer func() { r.stop() }()
		_, err = catalog.New(r.store).AddCollection(t.Context(), catalog.Collection{Slug: "games", Name: "Games", Kind: "archive", LabelName: "Games", Copies: 1, CreatedAt: catalogtest.Now})
		r.must(err)
		r.old = r.write(1, library.Target{Collection: "games", Volume: 1, Copy: 1})
		r.write(2, library.Target{Collection: "games", Volume: 1, Copy: 1, Instead: true, Moves: true, From: 1})
		r.drive.used()
		f(t, r)
	})
}

func (r *rig) start() {
	r.Helper()
	log, bus := slog.New(slog.DiscardHandler), events.New()
	cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + r.TempDir()})
	r.must(err)
	current, err := settings.Open(r.Context(), cfg, r.store)
	r.must(err)
	r.library = library.New(r.store, bus, current)
	r.drives, err = drives.Open(r.Context(), log, r.store, bus, func(context.Context) ([]tape.Drive, error) { return []tape.Drive{r.drive}, nil })
	r.must(err)
	r.drives.Recognize(r.library.Numbers)
	marker := marking.New(marking.Config{Log: log, Store: r.store, Bus: bus, Library: r.library, Drives: r.drives, Catalog: catalog.New(r.store), Ready: func(context.Context) (bool, error) { return true, nil }})
	ctx, cancel := context.WithCancel(r.Context())
	var running sync.WaitGroup
	running.Go(func() { r.drives.Run(ctx) })
	running.Go(func() { marker.Run(ctx) })
	r.stop = func() {
		cancel()
		running.Wait()
	}
	r.wait(enough)
}

func (r *rig) must(err error) {
	r.Helper()
	if err != nil {
		r.Fatal(err)
	}
}

// enough is how long everything takes that has begun, on the fake clock.
const enough = 10 * time.Minute

func (r *rig) wait(d time.Duration) {
	time.Sleep(d)
	synctest.Wait()
}

// write makes a tape with one file, in a drive of its own.
func (r *rig) write(job int64, target library.Target) *fake.Tape {
	r.Helper()
	tp, err := r.shelf.AddTape(fake.TapeOptions{Generation: 5, Capacity: capacity})
	r.must(err)
	h := jobtest.NewTape(r, r.shelf, tp, r.library, job, target, 0)
	for _, name := range []string{data, "_tapeshelf/README.txt"} {
		h.Put(name, catalogtest.Now, []byte(content))
	}
	h.End()
	r.change(func(t *library.Tx) error {
		return errors.Join(t.Written(h.Made.ID, tape.Usage{Capacity: capacity, Free: capacity / 2}), t.Fill(h.Made.ID), t.Complete(h.Made.ID))
	})
	return tp
}

func (r *rig) change(f func(*library.Tx) error) {
	r.Helper()
	r.must(r.library.Change(r.Context(), f))
}

// replace is the button. T001 becomes copy 2 if the collection keeps it.
func (r *rig) replace() {
	r.Helper()
	r.change(func(t *library.Tx) error { return t.TakePlace("T002", false) })
}

func (r *rig) insert() {
	r.Helper()
	r.must(r.drive.Insert(r.old))
	r.wait(enough)
}

func (r *rig) takeOut() {
	r.Helper()
	r.must(errors.Join(r.drive.Eject(), r.drive.TakeOut()))
	r.wait(enough)
}

func (r *rig) tape() library.Tape {
	r.Helper()
	t, err := r.library.Tape(r.Context(), "T001")
	r.must(err)
	return t
}

// is compares the note in the library, in the chip and on the tape with what they should be. Whatever
// happens, the other files stay.
func (r *rig) is(when, state, chip string, file bool) {
	r.Helper()
	m := r.tape().Mark
	if got := strings.TrimSpace(fmt.Sprint(m.State, " ", strings.Join(m.Missing, ","))); got != state {
		r.Errorf("%s: the library says %q, want %q", when, got, state)
	}
	status, err := r.drive.Status(r.Context())
	if r.must(err); status.Tape == nil {
		r.Fatalf("%s: there is no tape in the drive", when)
	}
	if got := status.Tape.Label; got != chip {
		r.Errorf("%s: the chip says %q, want %q", when, got, chip)
	}
	var names []string
	files, err := r.old.Files()
	r.must(err)
	for _, f := range files {
		names = append(names, f.Path)
	}
	slices.Sort(names)
	want := []string{"_tapeshelf/README.txt", data}
	if file {
		want = slices.Insert(want, 1, marking.File)
	}
	if !slices.Equal(names, want) {
		r.Errorf("%s: the tape has %v, want %v", when, names, want)
	}
	for _, name := range []string{data, "_tapeshelf/README.txt"} {
		if got, err := r.old.ReadFile(name); err != nil || string(got) != content {
			r.Errorf("%s: %s is %q, %v", when, name, got, err)
		}
	}
}

func TestMark(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.insert()
		if got := r.drive.used(); got != "[] chip 0" || r.tape().Mark != nil {
			t.Errorf("a tape that counts was used: %s", got)
		}
		// It is in a drive already when another one takes its place.
		r.replace()
		r.wait(enough)
		r.is("at once", "done", "Games Vol. 1 · replaced by T002", true)
		if got, want := r.drive.used(), fmt.Sprint([]tape.MountMode{tape.ReadOnly, tape.ReadWrite}, " chip 1"); got != want {
			t.Errorf("the drive did %s, want %s", got, want)
		}
		text, err := r.old.ReadFile(marking.File)
		r.must(err)
		want := `T001 - REPLACED BY T002

This is an old tape of the program tapeshelf. Another one has taken its place:
T002, Games Vol. 1.

This tape does not count any more. Its files are still on it.
Nothing else on it was changed, and README.txt says how to read it.
`
		if string(text) != want {
			t.Errorf("the file says\n%s\nwant\n%s", text, want)
		}
		r.takeOut()
		r.insert()
		if got := r.drive.used(); got != "[] chip 0" {
			t.Errorf("a tape that has its note was used: %s", got)
		}
		// The tape becomes something else, so the note changes.
		_, err = r.library.Decide(t.Context(), "T001", library.Keep, "", library.Discarded{})
		r.must(err)
		r.wait(enough)
		// Its check is due, and nothing is written to the tape before that.
		r.is("when it is kept", "partly file", "Games Vol. 1 · copy 2 of T002", true)
		r.change(func(t *library.Tx) error { return t.Checked("T001") })
		r.wait(enough)
		r.is("after its check", "done", "Games Vol. 1 · copy 2 of T002", true)
		if text, err = r.old.ReadFile(marking.File); err != nil || !strings.HasPrefix(string(text), "T001 - COPY 2 OF T002\n") {
			t.Errorf("the file says %q, %v", text, err)
		}
	})
}

// The file with the note is no reason to put the only copy of something at risk, and nobody is asked for it. A tape for
// which the owner has agreed gets it.
func TestMarkOfTheOnlyCopy(t *testing.T) {
	t.Parallel()
	for _, agreed := range []bool{false, true} {
		t.Run(fmt.Sprint("agreed ", agreed), func(t *testing.T) {
			with(t, func(t *testing.T, r *rig) {
				r.change(func(tx *library.Tx) error {
					if agreed {
						return tx.AgreeToAdd("T001")
					}
					return nil
				})
				r.records(data)
				r.replace()
				r.insert()
				if agreed {
					r.is("after the agreement", "done", "Games Vol. 1 · replaced by T002", true)
					return
				}
				r.is("without an agreement", "partly file", "Games Vol. 1 · replaced by T002", false)
				if got := r.drive.used(); got != "[] chip 1" {
					t.Errorf("the drive did %s", got)
				}
				// It is tried again when the tape is inserted the next time, and then the NAS has the file again.
				r.takeOut()
				catalogtest.Scan(t, catalog.New(r.store), catalog.Batch{Collection: 1, Found: []catalog.Found{catalogtest.Found(data, []byte(content))}})
				r.insert()
				r.is("when it is on the NAS", "done", "Games Vol. 1 · replaced by T002", true)
			})
		})
	}
}

// records puts a file on T001 into the catalog that is not on the NAS any more.
func (r *rig) records(name string) {
	r.Helper()
	c, found := catalog.New(r.store), catalogtest.Found(name, []byte(content))
	catalogtest.Scan(r, c, catalog.Batch{Collection: 1, Found: []catalog.Found{found}})
	f := catalogtest.FileAt(r, c, 1, name)
	tape := r.tape().Row
	r.must(r.store.WriteTx(r.Context(), func(q *gen.Queries) error {
		tx, err := r.library.In(r.Context(), q)
		if err != nil {
			return err
		}
		return tx.Reopened("T001", func() error {
			files := catalog.In(r.Context(), q)
			ids, err := files.RecordWritten(tape, 1, catalogtest.Now, []catalog.Written{{Size: f.Size, Content: &catalog.WrittenContent{File: f.ID, Size: f.Size, ModTime: f.ModTime, SHA256: *found.SHA256}}})
			if err != nil {
				return err
			}
			return files.Verified(ids, catalogtest.Now)
		})
	}))
	catalogtest.Scan(r, c, catalog.Batch{Collection: 1, Gone: []int64{f.ID}})
}

// Somebody has moved the tab of the cartridge, as everybody should with an old tape.
func TestMarkOfAProtectedTape(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.old.SetWriteProtected(true)
		r.replace()
		r.insert()
		r.is("with the tab set", "partly file", "Games Vol. 1 · replaced by T002", false)
		if got := r.drive.used(); got != "[] chip 1" {
			t.Errorf("the drive did %s", got)
		}
		r.wait(enough)
		if got := r.drive.used(); got != "[] chip 0" {
			t.Errorf("it tries again in the same stay: %s", got)
		}
		r.takeOut()
		r.old.SetWriteProtected(false)
		r.insert()
		r.is("after the tab was moved back", "done", "Games Vol. 1 · replaced by T002", true)
	})
}

func TestMarkWithoutTheChip(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.drive.refuses = tape.ErrWriteProtected
		r.old.SetWriteProtected(true)
		r.replace()
		r.insert()
		r.is("a cartridge that takes nothing", "partly chip,file", "Games Vol. 1", false)
	})
}

// Writing to a tape with errors could make it worse.
func TestMarkOfABadTape(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.change(func(t *library.Tx) error { return t.Damage("T001") })
		r.replace()
		r.insert()
		r.is("a damaged tape", "partly file", "Games Vol. 1 · replaced by T002", false)
		if got := r.drive.used(); got != "[] chip 1" {
			t.Errorf("the drive did %s", got)
		}
	})
}

func TestMarkOfATapeThatCannotBeWritten(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.old.FailWritesAt(1)
		r.replace()
		r.insert()
		r.is("writing fails", "partly file", "Games Vol. 1 · replaced by T002", false)
		// The next one who wants to read it can do so, without a repair.
		r.must(r.drives.Use(t.Context(), serial, 1, func(d tape.Drive) error {
			v, err := d.Mount(t.Context(), tape.ReadOnly)
			if err != nil {
				return err
			}
			return v.Unmount()
		}))
	})
}

func TestMarkOfAFullTape(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.insert()
		v, err := r.drive.Mount(t.Context(), tape.ReadOnly)
		r.must(err)
		usage, err := v.Usage()
		r.must(errors.Join(err, v.Unmount(), r.old.Shrink(usage.Used()+100)))
		r.drive.used()
		r.replace()
		r.wait(enough)
		r.is("a tape without room", "partly file", "Games Vol. 1 · replaced by T002", false)
		if got, want := r.drive.used(), fmt.Sprint([]tape.MountMode{tape.ReadOnly}, " chip 1"); got != want {
			t.Errorf("the drive did %s, want %s", got, want)
		}
	})
}

// An attempt that ends before the tape was mounted for writing is no reason to do that without a look:
// the next one finds out that the tape is full, and leaves it alone.
func TestMarkOfAFullTapeAfterABreak(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.insert()
		v, err := r.drive.Mount(t.Context(), tape.ReadOnly)
		r.must(err)
		usage, err := v.Usage()
		r.must(errors.Join(err, v.Unmount(), r.old.Shrink(usage.Used()+100)))
		r.drive.used()
		r.drive.on(func(tape.MountMode) { r.drive.PowerOff() })
		r.replace()
		r.wait(enough)
		if m := r.tape().Mark; m.State != library.MarkWriting {
			t.Fatalf("after the break, the note is %+v", m)
		}
		r.stop()
		r.drive.on(nil)
		r.drive.PowerOn()
		r.start()
		r.is("after the break", "partly file", "Games Vol. 1 · replaced by T002", false)
		if got, want := r.drive.used(), fmt.Sprint([]tape.MountMode{tape.ReadOnly, tape.ReadOnly}, " chip 1"); got != want {
			t.Errorf("the drive did %s, want %s", got, want)
		}
	})
}

func TestMarkLater(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.insert()
		r.change(func(tx *library.Tx) error {
			if err := tx.TakePlace("T002", false); err != nil {
				return err
			}
			_, err := tx.MarkLater("T001", r.drives.List()[0].Loaded.Stay, 0)
			return err
		})
		r.wait(enough)
		r.is("during this stay", "later", "Games Vol. 1", false)
		r.takeOut()
		r.insert()
		r.is("the next time", "done", "Games Vol. 1 · replaced by T002", true)
	})
}

func TestDriveThatOnlyReadsWritesNoNote(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		role := func(role drives.Role) {
			_, err := r.drives.SetRole(serial, r.drives.List()[0].Version, role, func(save drives.Store) error {
				return r.store.WriteTx(t.Context(), func(q *gen.Queries) error { return save(t.Context(), q) })
			})
			r.must(err)
			r.wait(enough)
		}
		role(drives.RoleReadOnly)
		r.replace()
		r.insert()
		r.is("with this role", "waiting", "Games Vol. 1", false)
		role(drives.RoleFinishVolumes)
		r.is("with another one", "done", "Games Vol. 1 · replaced by T002", true)
	})
}

// A job that needs the tape or the drive goes first.
func TestMarkWaitsForJobs(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		var id int64
		r.must(r.store.WriteTx(t.Context(), func(q *gen.Queries) (err error) {
			id, err = q.AddJob(t.Context(), gen.AddJobParams{Kind: "x", Tapes: `["T001"]`, Params: "{}", State: "queued", Rank: 1, Access: "read"})
			return err
		}))
		r.replace()
		r.insert()
		r.is("while a job needs the tape", "waiting", "Games Vol. 1", false)
		r.must(r.store.WriteTx(t.Context(), func(q *gen.Queries) error { return q.DeleteJob(t.Context(), id) }))
		_, err := r.library.Edit(t.Context(), "T001", r.tape().Version, library.Changes{Note: new("blue")}) // an event
		r.must(err)
		r.wait(enough)
		r.is("afterwards", "done", "Games Vol. 1 · replaced by T002", true)
	})
}

// The power fails at every moment of the writing. The old files are there afterwards, and the note is
// written as soon as the tape is inserted again.
func TestPowerCutWhileMarking(t *testing.T) {
	t.Parallel()
	for _, phase := range []fake.SyncPhase{fake.BeforeIndex, fake.AfterIndex} {
		t.Run(fmt.Sprint(phase), func(t *testing.T) {
			with(t, func(t *testing.T, r *rig) {
				r.drive.PowerOffAtSync(1, phase)
				r.replace()
				r.insert()
				if m := r.tape().Mark; m.State != library.MarkWriting {
					t.Fatalf("the note is %+v", m)
				}
				r.stop()
				r.drive.PowerOn()
				r.start()
				r.wait(enough)
				r.is("after the power cut", "done", "Games Vol. 1 · replaced by T002", true)
				r.must(r.drives.Use(t.Context(), serial, 1, func(d tape.Drive) error {
					v, err := d.Mount(t.Context(), tape.ReadOnly)
					if err != nil {
						return err
					}
					return v.Unmount()
				}))
			})
		})
	}
}

// Nothing is written to a tape without an end of data, neither the file nor the chip.
func TestNoNoteOnATapeWithoutAnEnd(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name          string
		silent, known bool
		does          string
	}{
		{"the drive says it", false, false, "[] chip 0"},
		{"the library knows it", true, true, "[] chip 0"},
		{"LTFS finds it out", true, false, fmt.Sprint([]tape.MountMode{tape.ReadOnly}, " chip 0")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			withDrive(t, tt.silent, func(t *testing.T, r *rig) {
				jobtest.LoseEnd(t, r.shelf, r.old)
				r.replace()
				if tt.known {
					r.change(func(tx *library.Tx) error { return tx.NoEnd("T001") })
				}
				sum := jobtest.Checksum(t, r.old)
				r.insert()
				if m := r.tape().Mark; m.State != library.MarkPartly || !slices.Equal(m.Missing, []string{library.MarkChip, library.MarkFile}) {
					t.Errorf("the note is %+v", m)
				}
				if got := r.drive.used(); got != tt.does {
					t.Errorf("the drive did %s, want %s", got, tt.does)
				}
				if jobtest.Checksum(t, r.old) != sum {
					t.Error("the tape has changed")
				}
			})
		})
	}
}

// The power fails while the note is written, and takes the end of the data. A drive that cannot say that gets no
// mount that would repair the tape, also if the end is still there.
func TestThePowerCutWhileMarkingTakesTheEnd(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name          string
		silent, keeps bool
	}{{"the drive says it", false, false}, {"the drive cannot say it", true, false}, {"the drive cannot say that the end is there", true, true}} {
		t.Run(tt.name, func(t *testing.T) {
			withDrive(t, tt.silent, func(t *testing.T, r *rig) {
				if !tt.keeps {
					r.drive.LoseEnd()
				}
				r.drive.PowerOffAtSync(1, fake.BeforeIndex)
				r.replace()
				r.insert()
				if m := r.tape().Mark; m.State != library.MarkWriting || r.old.State().NoEnd == tt.keeps {
					t.Fatalf("the note is %+v, and the tape %+v", m, r.old.State())
				}
				r.stop()
				r.drive.PowerOn()
				r.drive.used()
				r.start()
				r.wait(enough)
				for _, when := range []string{"after the power cut", "inserted again"} {
					if m := r.tape().Mark; m.State != library.MarkPartly || !slices.Contains(m.Missing, library.MarkFile) {
						t.Errorf("%s: the note is %+v", when, m)
					}
					writes := slices.Contains(r.drive.mounts, tape.ReadWrite)
					if got := r.drive.used(); writes || !tt.keeps && !strings.HasSuffix(got, "chip 0") {
						t.Errorf("%s: the drive did %s", when, got)
					}
					r.takeOut()
					r.insert()
				}
			})
		})
	}
}

// The power fails while the note is written, and then a check learns files from the tape. To go on with the note would
// begin with a repair, so the tape stays as it is.
func TestNoRepairForTheNoteAfterACheck(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.drive.PowerOffAtSync(1, fake.BeforeIndex)
		r.replace()
		r.insert()
		if m := r.tape().Mark; m.State != library.MarkWriting {
			t.Fatalf("the note is %+v", m)
		}
		r.stop()
		r.drive.PowerOn()
		r.change(func(tx *library.Tx) error { return tx.CloseForGood("T001") })
		r.drive.used()
		r.start()
		r.wait(enough)
		for _, when := range []string{"after the check", "inserted again"} {
			if m := r.tape().Mark; m.State != library.MarkPartly || !slices.Contains(m.Missing, library.MarkFile) {
				t.Errorf("%s: the note is %+v", when, m)
			}
			// Only the note in the chip is written, and that is not on the tape.
			if slices.Contains(r.drive.mounts, tape.ReadWrite) || !r.old.State().Mounted {
				t.Errorf("%s: the drive did %s, and the tape is %+v", when, r.drive.used(), r.old.State())
			}
			r.takeOut()
			r.insert()
		}
	})
}

// If the tape cannot be brought back after an interruption, it is not tried again while the tape stays in
// the drive, and Mark.Rests says so. The pages tell the user to insert it again.
func TestInterruptedMarkRests(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		r.drive.PowerOffAtSync(1, fake.BeforeIndex)
		r.replace()
		r.insert()
		if m := r.tape().Mark; m.State != library.MarkWriting {
			t.Fatalf("the note is %+v", m)
		}
		r.must(r.old.FailMounts())
		r.drive.PowerOn()
		r.wait(enough)
		if m := r.tape().Mark; m.State != library.MarkWriting || !m.Rests(r.drives.List()[0].Loaded.Stay) {
			t.Fatalf("after the second interruption, the note is %+v", m)
		}
		r.must(r.old.ClearFaults())
		r.drive.used()
		r.wait(time.Hour)
		if got := r.drive.used(); got != "[] chip 0" {
			t.Errorf("it tries again in the same stay: %s", got)
		}
		r.takeOut()
		r.insert()
		r.is("inserted again", "done", "Games Vol. 1 · replaced by T002", true)
	})
}

// Whoever wants the drive meanwhile hears what is going on.
func TestWhoWantsTheDriveWhileMarking(t *testing.T) {
	with(t, func(t *testing.T, r *rig) {
		var refused error
		r.drive.onMount = func(mode tape.MountMode) {
			if mode == tape.ReadOnly {
				refused = r.drives.Use(t.Context(), serial, 1, func(tape.Drive) error { return nil })
			}
		}
		r.replace()
		r.insert()
		if refused == nil || !strings.Contains(refused.Error(), "writing a note to the old tape") {
			t.Errorf("the job gets %v", refused)
		}
	})
}

// A job that begins within 15 minutes goes first, whether it needs the tape or only the drive. One that
// begins later does not.
func TestMarkWaitsForAJobThatBeginsSoon(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name  string
		tapes string
		in    time.Duration
		note  bool
	}{
		{"the tape in 10 minutes", `["T001"]`, 10 * time.Minute, false},
		{"the drive in 10 minutes", `["T002"]`, 10 * time.Minute, false},
		{"the tape in 20 minutes", `["T001"]`, 20 * time.Minute, true},
		{"the drive in 20 minutes", `["T002"]`, 20 * time.Minute, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			with(t, func(t *testing.T, r *rig) {
				r.must(r.store.WriteTx(t.Context(), func(q *gen.Queries) error {
					_, err := q.AddJob(t.Context(), gen.AddJobParams{Kind: "x", Tapes: tt.tapes, Params: "{}", State: "scheduled", Rank: 1, Access: "read",
						ScheduledAt: new(time.Now().Add(tt.in).Unix())})
					return err
				}))
				r.replace()
				r.must(r.drive.Insert(r.old))
				r.wait(time.Minute) // the tape is ready, and the job is 9 or 19 minutes ahead
				if tt.note {
					r.is("before the job", "done", "Games Vol. 1 · replaced by T002", true)
				} else {
					r.is("before the job", "waiting", "Games Vol. 1", false)
				}
			})
		})
	}
}

// The note on a first copy that a recovery of the catalog has kept does not say that the new tape has all
// of it.
func TestTheNoteOfAnOlderCopy(t *testing.T) {
	for number, want := range map[int]string{
		1: "This tape is still good, and it is still needed: tapeshelf does not know of every\nfile of it on the new one.\n",
		2: "This tape is still good. It is an older copy: the new one has everything that is\non it, and maybe more.\n",
	} {
		one := library.Tape{ID: "T001", Copy: number, Condition: library.OK, PartOf: "T012", Mark: &library.Mark{Main: "T012", MainName: "Games Vol. 1–2"}}
		if got := marking.Text(one); !strings.Contains(got, want) {
			t.Errorf("copy %d: %s", number, got)
		}
	}
}
