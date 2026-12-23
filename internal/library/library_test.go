package library_test

import (
	"errors"
	"fmt"
	"reflect"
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
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/label"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/problem"
	"github.com/tapeshelf-org/tapeshelf/internal/settings"
	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	"github.com/tapeshelf-org/tapeshelf/internal/store/storetest"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// shelf is a library with the collections ps5 and docs, and shortcuts for what
// jobs do. Both want two copies.
type shelf struct {
	*testing.T
	*library.Library
	store    *store.Store
	settings *settings.Service
	catalog  *catalog.Catalog
	events   *events.Subscription
	jobs     int64 // the last one
	ps5      int64
}

func newShelf(t *testing.T) *shelf {
	t.Helper()
	st := storetest.New(t)
	cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	current, err := settings.Open(t.Context(), cfg, st)
	if err != nil {
		t.Fatal(err)
	}
	bus := events.New()
	s := &shelf{T: t, Library: library.New(st, bus, current), store: st, settings: current, catalog: catalog.New(st), events: bus.Subscribe()}
	t.Cleanup(s.events.Close)
	for _, c := range []catalog.Collection{{Slug: "ps5", LabelName: "PS5"}, {Slug: "docs", LabelName: "Documents"}} {
		c.Name, c.Kind, c.Copies, c.CreatedAt = c.LabelName, "archive", 2, catalogtest.Now
		id, err := s.catalog.AddCollection(t.Context(), c)
		s.must(err)
		s.ps5 = id
	}
	s.ps5--
	return s
}

func (s *shelf) must(err error) {
	if err != nil {
		s.Helper()
		s.Fatal(err)
	}
}

func (s *shelf) do(f func(t *library.Tx) error) {
	s.Helper()
	s.must(s.Change(s.Context(), f))
}

// set changes a setting.
func (s *shelf) set(name string, value any) {
	s.Helper()
	now, err := s.settings.Get(s.Context())
	s.must(err)
	_, err = s.settings.Update(s.Context(), now.Version, settings.Changes{name: value}, nil)
	s.must(err)
}

func ps5(volume, copy int) library.Target {
	return library.Target{Collection: "ps5", Volume: volume, Copy: copy}
}

// reserve queues a new job for a tape.
func (s *shelf) reserve(target library.Target) (job int64, id string) {
	s.Helper()
	s.jobs++
	s.do(func(t *library.Tx) error {
		r, err := t.Reserve(s.jobs, target)
		id = r.ID
		return err
	})
	return s.jobs, id
}

func (s *shelf) release(job int64) {
	s.Helper()
	s.do(func(t *library.Tx) error { return t.Release(job) })
}

var empty = tape.Usage{Capacity: 1000, Free: 900}

func (s *shelf) begin(job int64, cartridge string) library.Tape {
	s.Helper()
	var begun library.Tape
	s.do(func(t *library.Tx) (err error) {
		begun, err = t.Begin(job, tape.Tape{Cartridge: cartridge, Generation: 5})
		return err
	})
	return begun
}

func (s *shelf) formatted(job int64, barcode string) library.Tape {
	s.Helper()
	var made library.Tape
	s.do(func(t *library.Tx) (err error) {
		made, err = t.Formatted(job, tape.VolumeInfo{UUID: "uuid of " + barcode, Barcode: barcode}, empty)
		return err
	})
	return made
}

// write does everything up to a formatted tape.
func (s *shelf) write(target library.Target) string {
	s.Helper()
	job, _ := s.reserve(target)
	begun := s.begin(job, fmt.Sprint("cartridge ", job))
	return s.formatted(job, begun.Barcode).ID
}

func (s *shelf) tape(id string) library.Tape {
	s.Helper()
	one, err := s.Tape(s.Context(), id)
	s.must(err)
	return one
}

func (s *shelf) want(what, got, want string) {
	s.Helper()
	if got != want {
		s.Errorf("%s: %s, want %s", what, got, want)
	}
}

// volume describes a volume, such as "open T001 written, T101 queued".
func (s *shelf) volume(number int) string {
	s.Helper()
	volumes, err := s.Volumes(s.Context(), "ps5")
	s.must(err)
	for _, v := range volumes {
		if v.Number == number {
			var copies []string
			for _, c := range v.Copies {
				copies = append(copies, strings.TrimSpace(c.Tape+" "+string(c.State)))
			}
			return string(v.State) + " " + strings.Join(copies, ", ")
		}
	}
	return "none"
}

func wantFault(t *testing.T, err error, code fault.Code, message string) {
	t.Helper()
	f, ok := errors.AsType[*fault.Error](err)
	if !ok || f.Code != code || !strings.Contains(f.Message, message) {
		t.Errorf("error %v, want %s with %q", err, code, message)
	}
}

func TestFromReservationToTape(t *testing.T) {
	t.Parallel()
	s := newShelf(t)
	job, id := s.reserve(ps5(0, 1))
	s.want("number", id, "T001")
	s.want("volume", s.volume(1), "planned T001 queued, planned")
	if all, err := s.Tapes(t.Context()); err != nil || len(all) != 0 {
		t.Errorf("a reserved number is the tape %+v, %v", all, err)
	}
	_, err := s.Tape(t.Context(), id)
	wantFault(t, err, fault.NotFound, "T001")

	// The same question again, as after a restart.
	s.do(func(t *library.Tx) error {
		again, err := t.Reserve(job, ps5(1, 1))
		s.want("reserved again", again.ID, "T001")
		return err
	})
	begun := s.begin(job, "C1")
	s.want("barcode", begun.Barcode, "T00001L5")
	s.want("name", begun.Name, "PS5 Vol. 1")
	made := s.formatted(job, begun.Barcode)
	want := library.Tape{
		ID: "T001", Row: made.Row, Barcode: "T00001L5", Generation: 5, Cartridge: "C1", UUID: "uuid of T00001L5",
		Collection: "ps5", Volume: 1, Copy: 1, Name: "PS5 Vol. 1", State: library.StateOpen, Condition: library.OK, Place: "home", Usage: empty,
		FormattedAt: made.FormattedAt, NextCheckAt: made.NextCheckAt, Version: 1,
	}
	if got := s.tape("T001"); !reflect.DeepEqual(got, want) || !reflect.DeepEqual(got, made) {
		t.Errorf("the tape is\n%+v, want\n%+v", got, want)
	}
	s.want("volume", s.volume(1), "open T001 written, planned")

	numbers, err := s.Numbers(t.Context(), []string{"uuid of T00001L5", "another"})
	if err != nil || len(numbers) != 1 || numbers["uuid of T00001L5"] != "T001" {
		t.Errorf("numbers = %v, %v", numbers, err)
	}
	_, err = s.Volumes(t.Context(), "nothing")
	wantFault(t, err, fault.NotFound, "nothing")
}

func TestANumberIsUsedFromBeginOn(t *testing.T) {
	t.Parallel()
	s := newShelf(t)
	first, _ := s.reserve(ps5(0, 1))
	second, id := s.reserve(library.Target{Collection: "docs", Copy: 1})
	s.want("the second job", id, "T002")

	// Nothing was begun, so the next job gets the number and the volume.
	s.release(first)
	s.want("volume", s.volume(1), "none")
	first, id = s.reserve(ps5(0, 1))
	s.want("after a cancelled job", id, "T001")

	// A format that failed is repeated with the same number, on the same cartridge.
	s.want("begun", s.begin(first, "C1").ID, "T001")
	s.want("begun again", s.begin(first, "C1").ID, "T001")
	s.want("on another cartridge", s.begin(first, "C2").ID, "T003")
	s.want("volume", s.volume(1), "planned T003 queued, planned")
	s.want("without a serial number", s.begin(first, "").ID, "T004")
	s.want("without a serial number, again", s.begin(first, "").ID, "T005")
	s.release(first)
	s.release(first)
	_, id = s.reserve(ps5(0, 1))
	s.want("after begun tapes", id, "T006")

	// The settings change, but not what was promised.
	s.set("numbering.digits", 4)
	s.want("with four digits now", s.begin(second, "C3").ID, "T002")
	_, id = s.reserve(ps5(2, 1))
	s.want("a new number", id, "T0007")
	s.set("numbering.prefix", "AB")
	_, id = s.reserve(ps5(3, 1))
	s.want("another prefix", id, "AB0001")
	s.set("numbering.prefix", "T")
	s.set("numbering.digits", 3)
	_, id = s.reserve(ps5(4, 1))
	s.want("the old prefix", id, "T008")
}

func TestVolumesHaveNoGaps(t *testing.T) {
	t.Parallel()
	s := newShelf(t)
	first, _ := s.reserve(ps5(0, 1))
	s.reserve(ps5(0, 1))
	s.release(first)
	s.do(func(t *library.Tx) error {
		for i, want := range []int{1, 3} {
			got, err := t.Reserve(int64(90+i), ps5(0, 1))
			if err != nil || got.Volume != want {
				s.Errorf("the next volume is %d, %v, want %d", got.Volume, err, want)
			}
		}
		return nil
	})
}

func TestNextNumbers(t *testing.T) {
	t.Parallel()
	s := newShelf(t)
	next := func(n int) string {
		t.Helper()
		ids, err := s.NextNumbers(t.Context(), n)
		s.must(err)
		return strings.Join(ids, " ")
	}
	s.want("of an empty library", next(2), "T001 T002")
	s.write(ps5(0, 1))
	s.write(ps5(1, 2))
	waiting, _ := s.reserve(ps5(0, 1))
	s.want("with one that waits", next(3), "T002 T003 T004")
	s.set("numbering.digits", 4)
	s.want("with another number of digits", next(2), "T002 T0003")
	s.begin(waiting, "C")
	s.want("with one that was begun", next(1), "T0003")
	ids, err := s.NextNumbers(t.Context(), 99)
	s.must(err)
	s.want("behind the first hundred", ids[97]+" "+ids[98], "T0100 T0301")
}

// Many can read at once, and nobody waits for a second connection while holding one.
func TestReadingNeedsOneConnection(t *testing.T) {
	t.Parallel()
	s := newShelf(t)
	storetest.WithOneReader(t, s.store, func() {
		if _, err := s.Tapes(t.Context()); err != nil {
			t.Error(err)
		}
	})
}

// No tape may ever get a number of somebody else, whatever else goes on.
func TestJobsAtTheSameTime(t *testing.T) {
	t.Parallel()
	s := newShelf(t)
	const jobs = 24
	ids := make([]string, jobs)
	var wait sync.WaitGroup
	for i := range jobs {
		wait.Go(func() {
			job := int64(i + 1)
			err := s.Change(t.Context(), func(t *library.Tx) error {
				_, err := t.Reserve(job, ps5(0, 1))
				return err
			})
			if err == nil {
				err = s.Change(t.Context(), func(t *library.Tx) error {
					if i%3 == 0 {
						return t.Release(job)
					}
					begun, err := t.Begin(job, tape.Tape{Cartridge: fmt.Sprint(job), Generation: 5})
					ids[i] = begun.ID
					return err
				})
			}
			if err != nil {
				t.Error(err)
			}
		})
	}
	wait.Wait()
	ids = slices.DeleteFunc(ids, func(id string) bool { return id == "" })
	slices.Sort(ids)
	if unique := slices.Compact(slices.Clone(ids)); len(ids) != jobs*2/3 || len(unique) != len(ids) {
		t.Errorf("the numbers are %q", ids)
	}
}

func TestCopyNumbers(t *testing.T) {
	t.Parallel()
	s := newShelf(t)
	s.want("original", s.write(ps5(0, 1)), "T001")
	s.want("copy 2", s.write(ps5(1, 2)), "T101")
	s.want("copy 3", s.write(ps5(1, 3)), "T201")
	s.want("the next original", s.write(ps5(0, 1)), "T002")

	// A copy looks like its original, whatever the settings are now.
	s.set("numbering.prefix", "AB")
	s.set("numbering.digits", 4)
	s.do(func(tx *library.Tx) error {
		id, err := tx.Preview(ps5(2, 2))
		s.want("preview", id, "T102")
		return err
	})
	s.want("a copy of an old tape", s.write(ps5(2, 2)), "T102")
	s.set("numbering.prefix", "T")
	s.set("numbering.digits", 3)

	s.set("numbering.copy_scheme", config.CopyNextFree)
	s.want("next free", s.write(ps5(2, 3)), "T003")
	s.want("an original after it", s.write(ps5(0, 1)), "T004")
	s.set("numbering.copy_scheme", config.CopyPlus100)
	s.want("+100 again", s.write(ps5(3, 2)), "T104")

	// T101 is lost. Its number is used, so the new copy gets the next one.
	s.do(func(t *library.Tx) error { return t.Lose("T101") })
	s.want("a second copy 2", s.write(ps5(1, 2)), "T005")
	// The original is lost, and the copy still belongs to it.
	s.do(func(t *library.Tx) error { return t.Lose("T004") })
	s.want("a copy of a lost tape", s.write(ps5(3, 3)), "T204")

	for _, refused := range []library.Target{ps5(1, 1), ps5(1, 2)} {
		err := s.Change(t.Context(), func(t *library.Tx) error {
			_, err := t.Reserve(99, refused)
			return err
		})
		wantFault(t, err, fault.Conflict, "already")
	}
	for _, wrong := range []library.Target{ps5(9, 1), ps5(1, 4), ps5(1, 0), {Collection: "nothing", Copy: 1}} {
		err := s.Change(t.Context(), func(t *library.Tx) error {
			_, err := t.Reserve(99, wrong)
			return err
		})
		if err == nil {
			t.Errorf("a tape was reserved for %+v", wrong)
		}
	}
}

func TestBeginAndFormattedCheckTheTape(t *testing.T) {
	t.Parallel()
	s := newShelf(t)
	s.write(ps5(0, 1)) // on "cartridge 1"
	job, _ := s.reserve(ps5(0, 1))
	begin := func(loaded tape.Tape) error {
		return s.Change(t.Context(), func(t *library.Tx) error {
			_, err := t.Begin(job, loaded)
			return err
		})
	}
	wantFault(t, begin(tape.Tape{Cartridge: "cartridge 1", Generation: 5}), fault.Conflict, "This cartridge is T001")
	wantFault(t, begin(tape.Tape{Cartridge: "C"}), fault.Conflict, "generation")
	formatted := func(v tape.VolumeInfo) error {
		return s.Change(t.Context(), func(t *library.Tx) error {
			_, err := t.Formatted(job, v, empty)
			return err
		})
	}
	if formatted(tape.VolumeInfo{UUID: "x", Barcode: "T00002L5"}) == nil {
		t.Error("a tape that was not begun was formatted")
	}

	// The cartridge of a tape that nobody needs becomes another tape.
	s.do(func(t *library.Tx) error { return t.Retire("T001") })
	s.must(begin(tape.Tape{Cartridge: "cartridge 1", Generation: 5}))
	for _, wrong := range []tape.VolumeInfo{{Barcode: "T00002L5"}, {UUID: "x", Barcode: "T00009L5"}} {
		if formatted(wrong) == nil {
			t.Errorf("%+v became T002", wrong)
		}
	}
	s.want("before the format", string(s.tape("T001").State), "retired")
	s.must(formatted(tape.VolumeInfo{UUID: "x", Barcode: "T00002L5"}))
	s.want("after the format", string(s.tape("T001").State), "destroyed")
	s.want("the new tape", s.tape("T002").Cartridge, "cartridge 1")
}

// actions are all changes of the condition of a tape, with what they lead to
// from each condition. "" is refused.
var actions = map[string]struct {
	do func(*library.Tx, string) error
	to map[library.Condition]library.Condition
}{
	"lose":    {(*library.Tx).Lose, conditions{library.OK: library.Lost}},
	"find":    {(*library.Tx).Find, conditions{library.Lost: library.OK}},
	"damage":  {(*library.Tx).Damage, conditions{library.OK: library.Damaged, library.Lost: library.Damaged}},
	"repair":  {(*library.Tx).Repair, conditions{library.Damaged: library.OK}},
	"destroy": {(*library.Tx).Destroy, conditions{library.OK: library.Destroyed, library.Lost: library.Destroyed, library.Damaged: library.Destroyed, library.Replaced: library.Destroyed, library.Retired: library.Destroyed}},
	"retire":  {(*library.Tx).Retire, conditions{library.OK: library.Retired, library.Damaged: library.Retired, library.Replaced: library.Retired}},
	"keep":    {func(t *library.Tx, id string) error { return t.Keep(id, 3) }, conditions{library.Replaced: library.OK}},
	"replace": {func(t *library.Tx, id string) error { return t.Replace(id, "T002") }, conditions{
		library.OK: library.Replaced, library.Lost: library.Replaced, library.Damaged: library.Replaced,
		library.Destroyed: library.Destroyed, // the other tape is remembered
	}},
}

type conditions = map[library.Condition]library.Condition

func TestConditions(t *testing.T) {
	t.Parallel()
	reach := map[library.Condition]string{library.OK: "", library.Lost: "lose", library.Damaged: "damage", library.Destroyed: "destroy", library.Replaced: "replace", library.Retired: "retire"}
	s := newShelf(t)
	s.write(ps5(0, 1))
	s.write(ps5(0, 1))
	undo := errors.New("undo")
	for from, first := range reach {
		for name, action := range actions {
			err := s.Change(t.Context(), func(tx *library.Tx) error {
				if first != "" {
					if err := actions[first].do(tx, "T001"); err != nil {
						return err
					}
				}
				before, err := tx.Tape("T001")
				if err != nil || before.Condition != from {
					return fmt.Errorf("the tape is %s, %w, want %s", before.Condition, err, from)
				}
				err = action.do(tx, "T001")
				after, _ := tx.Tape("T001")
				if to := action.to[from]; to != "" {
					if err != nil || after.Condition != to {
						t.Errorf("%s from %s: %s, %v, want %s", name, from, after.Condition, err, to)
					}
				} else {
					wantFault(t, err, fault.Conflict, "T001")
					if !reflect.DeepEqual(after, before) {
						t.Errorf("a refused %s from %s changed the tape to %+v", name, from, after)
					}
				}
				return undo
			})
			if !errors.Is(err, undo) {
				t.Errorf("%s from %s: %v", name, from, err)
			}
		}
	}
}

// onTape writes a file of 5 bytes to a tape and reads it back.
func (s *shelf) onTape(id, path string) {
	s.Helper()
	ctx := s.Context()
	scan, err := s.catalog.StartScan(ctx, catalogtest.Now)
	s.must(err)
	found := catalog.Found{Path: path, Size: 5, ModTime: catalogtest.Now, SHA256: catalogtest.Hash(path)}
	_, err = s.catalog.RecordScan(ctx, catalog.Batch{Scan: scan, Collection: s.ps5, Found: []catalog.Found{found}})
	s.must(err)
	s.entry(s.tape(id).Row, catalog.Written{Size: 5, Content: &catalog.WrittenContent{
		File: 1, Size: 5, ModTime: catalogtest.Now, SHA256: *found.SHA256,
	}})
}

func (s *shelf) entry(row int64, w catalog.Written) {
	s.Helper()
	ids, err := s.catalog.RecordWritten(s.Context(), row, 1, catalogtest.Now, []catalog.Written{w})
	s.must(err)
	s.must(s.catalog.Verified(s.Context(), ids, catalogtest.Now))
}

func (s *shelf) archived() int64 {
	s.Helper()
	all, err := s.catalog.Statistics(s.Context(), s.ps5)
	s.must(err)
	return all.OnTapeBytes
}

func TestAFoundTapeIsWhatItWas(t *testing.T) {
	t.Parallel()
	s := newShelf(t)
	s.write(ps5(0, 1))
	s.onTape("T001", "games/a")
	s.do(func(t *library.Tx) error {
		return errors.Join(t.Written("T001", tape.Usage{Capacity: 1000, Free: 100}), t.Fill("T001"), t.Checked("T001"), t.SetPrinted("T001", label.Cartridge))
	})
	before := s.tape("T001")
	if before.State != library.StateFull || before.WrittenAt == nil || before.CheckedAt == nil || !before.LabelPrinted || before.Usage.Used() != 900 {
		t.Errorf("the tape is %+v", before)
	}
	s.want("volume", s.volume(1), "closed T001 written, planned")
	if got := s.archived(); got != 5 {
		t.Errorf("%d bytes are archived, want 5", got)
	}
	s.do(func(t *library.Tx) error { return t.Lose("T001") })
	if lost := s.tape("T001"); lost.State != "lost" || lost.NextCheckAt != nil || s.archived() != 0 {
		t.Errorf("the lost tape is %+v, and %d bytes are archived", lost, s.archived())
	}
	s.want("volume", s.volume(1), "closed T001 lost, planned")
	for name, change := range map[string]func(*library.Tx) error{
		"written": func(t *library.Tx) error { return t.Written("T001", empty) },
		"filled":  func(t *library.Tx) error { return t.Fill("T001") },
		"checked": func(t *library.Tx) error { return t.Checked("T001") },
	} {
		err := s.Change(t.Context(), change)
		wantFault(t, err, fault.Conflict, "T001 is lost")
		if err == nil {
			t.Errorf("a lost tape was %s", name)
		}
	}
	s.do(func(t *library.Tx) error { return t.Find("T001") })
	before.Version += 2
	if after := s.tape("T001"); !reflect.DeepEqual(after, before) || s.archived() != 5 {
		t.Errorf("the found tape is\n%+v, want\n%+v", after, before)
	}
	wantFault(t, s.Change(t.Context(), func(t *library.Tx) error { return t.Written("T001", empty) }), fault.Conflict, "full")
}

func TestRebuild(t *testing.T) {
	t.Parallel()
	s := newShelf(t)
	s.write(ps5(0, 1))
	s.onTape("T001", "games/a")
	s.do(func(t *library.Tx) error { return t.Damage("T001") })
	job, id := s.reserve(ps5(1, 1))
	s.want("the number of the new tape", id, "T002")
	s.want("volume", s.volume(1), "closed T002 queued, planned")
	err := s.Change(t.Context(), func(t *library.Tx) error {
		_, err := t.Reserve(99, ps5(1, 1))
		return err
	})
	wantFault(t, err, fault.Conflict, "T002 is already being made as copy 1 of PS5 Vol. 1")

	s.formatted(job, s.begin(job, "C2").Barcode)
	s.want("what it replaces", s.tape("T002").Replaces, "T001")
	s.want("while it is written", s.volume(1), "closed T002 queued, planned")
	// Until the new tape is complete, the old one can come back and be lost again.
	s.do(func(t *library.Tx) error { return t.Repair("T001") })
	s.want("with the old tape again", s.volume(1), "open T001 written, planned")
	s.do(func(t *library.Tx) error { return t.Lose("T001") })
	// So can the new one.
	s.do(func(t *library.Tx) error { return t.Lose("T002") })
	s.want("without both", s.volume(1), "closed T001 lost, planned")
	s.do(func(t *library.Tx) error { return t.Find("T002") })

	s.entry(s.tape("T002").Row, catalog.Written{CopyOf: 1})
	s.do(func(t *library.Tx) error { return t.Complete("T002") })
	s.want("the new volume", s.volume(1), "open T002 written, planned")
	old := s.tape("T001")
	if old.State != "replaced" || old.ReplacedBy != "T002" || s.tape("T002").Replaces != "" || s.archived() != 5 {
		t.Errorf("the old tape is %+v", old)
	}
	wantFault(t, s.Change(t.Context(), func(t *library.Tx) error { return t.Find("T001") }), fault.Conflict, "T001 is replaced")
	wantFault(t, s.Change(t.Context(), func(t *library.Tx) error { return t.Keep("T001", 1) }), fault.Conflict, "T002 is already copy 1")
	s.do(func(t *library.Tx) error { return t.Complete("T002") }) // nothing is left to do
}

// Two tapes move to a larger one, as with a new drive.
func TestMigration(t *testing.T) {
	t.Parallel()
	s := newShelf(t)
	s.write(ps5(0, 1))
	s.do(func(t *library.Tx) error { return t.Fill("T001") })
	s.write(ps5(0, 1))
	target := ps5(2, 1)
	target.Instead = true
	s.want("the new tape", s.write(target), "T003")
	s.want("before it is complete", s.volume(2), "open T002 written, planned")
	s.do(func(t *library.Tx) error { return errors.Join(t.Replace("T001", "T003"), t.Complete("T003")) })
	s.want("the first volume", s.volume(1), "replaced planned, planned")
	s.want("the second volume", s.volume(2), "open T003 written, planned")
	s.do(func(t *library.Tx) error { return t.Keep("T002", 2) })
	s.want("with the old tape as copy 2", s.volume(2), "open T003 written, T002 written")
	if kept := s.tape("T002"); kept.Copy != 2 || kept.ReplacedBy != "" {
		t.Errorf("the old tape is %+v", kept)
	}
	job, _ := s.reserve(library.Target{Collection: "docs", Copy: 1})
	other := s.formatted(job, s.begin(job, "C").Barcode).ID
	wantFault(t, s.Change(t.Context(), func(t *library.Tx) error { return t.Replace("T003", other) }), fault.Conflict, "another collection")
	wantFault(t, s.Change(t.Context(), func(t *library.Tx) error { return t.Replace("T003", "T003") }), fault.Conflict, "cannot take")
}

func TestCheckDue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newShelf(t)
		defer s.events.Close()
		s.write(ps5(0, 1))
		start := time.Now().UTC().Truncate(time.Second)
		due := func(want time.Time) {
			t.Helper()
			if got := s.tape("T001").NextCheckAt; got == nil || !got.Equal(want) {
				t.Errorf("the next check is %v, want %v", got, want)
			}
		}
		due(start.AddDate(1, 0, 0))
		time.Sleep(time.Until(start.AddDate(1, 0, 0)) - time.Second)
		s.want("a second before", string(s.tape("T001").State), "open")
		time.Sleep(time.Second)
		s.want("after a year", string(s.tape("T001").State), "check_due")
		s.want("its volume", s.volume(1), "open T001 written, planned")
		// New files do not read the old ones.
		s.do(func(t *library.Tx) error { return t.Written("T001", empty) })
		s.want("after a write", string(s.tape("T001").State), "check_due")
		s.do(func(t *library.Tx) error { return t.Checked("T001") })
		s.want("after a check", string(s.tape("T001").State), "open")
		s.set("checks.every_months", 6)
		due(start.AddDate(1, 6, 0))
	})
}

// A check closes a tape in which it finds something wrong, and the problem of it is over as soon
// as the tape is right again or nobody relies on it any more.
func TestResultsOfChecks(t *testing.T) {
	t.Parallel()
	s := newShelf(t)
	defer s.events.Close()
	s.write(ps5(0, 1))
	open := func(tape string) func() bool {
		t.Helper()
		var id int64
		s.must(s.store.WriteTx(t.Context(), func(q *gen.Queries) (err error) {
			id, err = problem.Open(t.Context(), q, 0, problem.New{Kind: problem.TapeCheck, Tape: tape, Message: "T", Facts: problem.CheckFacts{}}, time.Now())
			return err
		}))
		return func() bool {
			p, err := problem.Get(t.Context(), s.store.Read(), id)
			s.must(err)
			return p.ResolvedAt == nil
		}
	}
	pass := func(tape string) (counts bool) {
		t.Helper()
		s.do(func(t *library.Tx) (err error) { counts, err = t.CheckPassed(tape); return err })
		return counts
	}
	s.do(func(t *library.Tx) error { return t.CheckFailed("T001") })
	if got := s.tape("T001"); !got.Suspect || !got.Full || got.State != library.StateCheckDue {
		t.Errorf("after a failed check, the tape is %+v", got)
	}
	isOpen := open("T001")
	if counts := pass("T001"); !counts || isOpen() {
		t.Errorf("after a good check, the tape counts: %v, and its problem is open: %v", counts, isOpen())
	}
	s.want("after a good check", string(s.tape("T001").State), "full")

	// A damaged tape counts again, unless another one has taken its place.
	s.mark("T001", library.Damaged)
	s.do(func(t *library.Tx) error { return t.CheckFailed("T001") })
	s.want("a damaged tape that has failed", string(s.tape("T001").State), "damaged")
	if counts := pass("T001"); !counts {
		t.Error("a damaged tape does not count after a good check")
	}
	s.want("a damaged tape that is right", string(s.tape("T001").State), "full")
	s.mark("T001", library.Damaged)
	second := s.write(ps5(1, 1)) // in place of T001, but it is damaged before it is complete
	s.mark(second, library.Damaged)
	other := s.write(ps5(1, 1))
	s.do(func(t *library.Tx) error { return t.Complete(other) })
	isOpen = open(second)
	if counts := pass(second); counts || s.tape(second).State != "damaged" || isOpen() {
		t.Errorf("a tape whose place is taken counts again: %+v, and its problem is open: %v", s.tape(second), isOpen())
	}

	isOpen = open(other)
	s.mark(other, library.Lost)
	if isOpen() {
		t.Error("the check of a lost tape is still a problem")
	}
}

// A suspect tape still counts, but its check is due at once, and only that makes it a normal
// tape again.
func TestSuspect(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := newShelf(t)
		defer s.events.Close()
		s.write(ps5(0, 1))
		time.Sleep(time.Hour)
		begun := time.Now().UTC().Truncate(time.Second)
		suspect := func(t *library.Tx) error { return t.Suspect("T001") }
		s.do(suspect)
		time.Sleep(time.Hour)
		s.do(suspect) // the first time counts
		s.do(func(t *library.Tx) error { return errors.Join(t.Written("T001", empty), t.Fill("T001")) })
		got := s.tape("T001")
		if !got.Suspect || got.State != library.StateCheckDue || got.Condition != library.OK || got.NextCheckAt == nil || !got.NextCheckAt.Equal(begun) {
			t.Errorf("the suspect tape is %+v", got)
		}
		s.do(func(t *library.Tx) error { return t.Checked("T001") })
		if got = s.tape("T001"); got.Suspect || got.State != library.StateFull || !got.NextCheckAt.After(time.Now().AddDate(0, 11, 0)) {
			t.Errorf("after its check, the tape is %+v", got)
		}
		if err := s.Change(t.Context(), func(t *library.Tx) error { return t.Suspect("T099") }); err == nil {
			t.Error("a tape that does not exist is suspect")
		}
	})
}

func TestEdit(t *testing.T) {
	t.Parallel()
	s := newShelf(t)
	s.write(ps5(0, 1))
	s.do(func(t *library.Tx) error {
		_, err := t.AddPlace(library.PlaceChanges{Name: new("Family house")})
		return err
	})
	s.published()
	edit := func(version int64, set library.Changes) (library.Tape, error) {
		return s.Edit(t.Context(), "T001", version, set)
	}
	got, err := edit(1, library.Changes{Place: new("family-house"), Note: new(" in the\nblue box ")})
	if err != nil || got.Place != "family-house" || got.Note != "in the\nblue box" || got.Version != 2 || got.PlacedAt == nil {
		t.Errorf("edited to %+v, %v", got, err)
	}
	s.want("events", s.published(), "T001 ps5")
	_, err = edit(1, library.Changes{Note: new("")})
	wantFault(t, err, fault.Conflict, "changed in the meantime")
	_, err = edit(0, library.Changes{Note: new("")})
	wantFault(t, err, fault.BadRequest, "version")
	for _, wrong := range []library.Changes{
		{Place: new("Family house")}, {Place: new("")},
		{Note: new(strings.Repeat("a", 2001))}, {Note: new("a\x00b")}, {Note: new("\xff")},
	} {
		_, err = edit(2, wrong)
		wantFault(t, err, fault.BadRequest, "must be")
	}
	if same, err := edit(2, library.Changes{Place: new("family-house")}); err != nil || same.Version != 2 {
		t.Errorf("the same again: %+v, %v", same, err)
	}
	s.want("events of the rest", s.published(), "")
	_, err = s.Edit(t.Context(), "T01", 1, library.Changes{})
	wantFault(t, err, fault.NotFound, "T01")
}

// published returns the tapes and collections of the events since the last call.
func (s *shelf) published() string {
	var ids []string
	for {
		select {
		case m := <-s.events.C:
			switch e := m.Event.(type) {
			case events.TapeUpdated:
				ids = append(ids, e.Tape)
			case events.CollectionUpdated:
				ids = append(ids, e.Collection)
			case events.TripUpdated:
				ids = append(ids, fmt.Sprint("trip ", e.Trip))
			case events.PlacesChanged:
				ids = append(ids, "places")
			case events.BlankTapesChanged:
				ids = append(ids, "blank")
			}
		default:
			return strings.Join(ids, " ")
		}
	}
}

func TestMissingCopies(t *testing.T) {
	t.Parallel()
	copies := func(states ...library.CopyState) (all []library.Copy) {
		for i, s := range states {
			all = append(all, library.Copy{Number: i + 1, State: s})
		}
		return all
	}
	const written, planned, queued, lost = library.CopyWritten, library.CopyPlanned, library.CopyQueued, library.CopyLost
	for _, tt := range []struct {
		name  string
		state library.VolumeState
		all   []library.Copy
		want  []int
	}{
		{"all there", library.VolumeClosed, copies(written, written), nil},
		{"copy 2 of a full volume", library.VolumeClosed, copies(written, planned), []int{2}},
		{"copy 2 of an open volume comes later", library.VolumeOpen, copies(written, planned), nil},
		{"a job makes it", library.VolumeClosed, copies(written, queued), nil},
		{"a lost one, also of an open volume", library.VolumeOpen, copies(lost, written, planned), []int{1}},
		{"two", library.VolumeClosed, copies(written, lost, planned), []int{2, 3}},
		{"nothing is left to copy", library.VolumeClosed, copies(lost, lost), nil},
		{"replaced", library.VolumeReplaced, copies(written, planned), nil},
		{"not written yet", library.VolumePlanned, copies(queued, planned), nil},
	} {
		var got []int
		for _, c := range (library.Volume{State: tt.state, Copies: tt.all}).MissingCopies() {
			got = append(got, c.Number)
		}
		if !slices.Equal(got, tt.want) {
			t.Errorf("%s: %v, want %v", tt.name, got, tt.want)
		}
	}
}

// TestAnEmptyTapeIsNoCopy: a job formats a tape, and only its first sync makes a copy of it.
// Until then the volume says who is going to make one, also if nobody is.
func TestAnEmptyTapeIsNoCopy(t *testing.T) {
	t.Parallel()
	s := newShelfWithPlaces(t)
	var formatted bool
	job := func(state string, tapes ...string) (id int64) {
		t.Helper()
		s.must(s.store.WriteTx(t.Context(), func(q *gen.Queries) (err error) {
			id, err = q.AddJob(t.Context(), gen.AddJobParams{Kind: "write", Tapes: `["` + strings.Join(tapes, `","`) + `"]`, Params: "{}", State: state, Access: "new"})
			return err
		}))
		return id
	}
	is := func(when, want string) {
		t.Helper()
		all, err := s.Volumes(t.Context(), "ps5")
		s.must(err)
		var got []string
		for _, c := range all[0].Copies {
			text := string(c.State)
			for _, has := range []struct {
				is   bool
				text string
			}{{c.Incomplete, "incomplete"}, {c.Empty, "empty"}, {c.Job != 0, fmt.Sprint("job ", c.Job)}, {c.Works, "works"}} {
				if has.is {
					text += " " + has.text
				}
			}
			got = append(got, text)
		}
		s.want(when, strings.Join(got, ", "), want)
		if empty := all[0].Empty(); (empty != nil) != formatted {
			t.Errorf("%s: the copy that gets the first files is %+v", when, empty)
		}
	}
	now := func(id int64, state string) {
		t.Helper()
		s.must(s.store.WriteTx(t.Context(), func(q *gen.Queries) error {
			j := gen.UpdateJobParams{ID: id, State: state, StartedAt: new(int64(1))}
			if slices.Contains([]string{"cancelled", "failed", "done"}, state) {
				j.FinishedAt = new(int64(2))
			}
			return q.UpdateJob(t.Context(), j)
		}))
	}

	reserved, _ := s.reserve(ps5(0, 1))
	writes := job("running", "T001")
	is("before the format", "queued, planned")
	s.formatted(reserved, s.begin(reserved, "c1").Barcode)
	formatted = true
	is("formatted", fmt.Sprintf("written incomplete empty job %d works, planned", writes))
	s.exposed("0/0 after 0")
	now(writes, "waiting")
	is("the job waits", fmt.Sprintf("written incomplete empty job %d, planned", writes))
	now(writes, "cancelled")
	is("the job was cancelled", "written incomplete empty, planned")
	again := job("queued", "T001")
	is("another job is in the queue", fmt.Sprintf("written incomplete empty job %d, planned", again))
	now(again, "running")
	s.do(func(tx *library.Tx) error { return tx.Written("T001", tape.Usage{Capacity: 1000, Free: 600}) })
	formatted = false
	is("the first files are there", "written, planned")
	s.exposed("1/1 home=1 after 1")
	s.do(func(tx *library.Tx) error { return tx.Fill("T001") })
	now(again, "done")

	second := s.write(ps5(1, 2))
	copies := job("running", "T001", second)
	is("the second copy begins", fmt.Sprintf("written, written incomplete empty job %d works", copies))
	s.do(func(tx *library.Tx) error { return tx.Written(second, empty) })
	now(copies, "paused")
	is("it is paused in the middle", fmt.Sprintf("written, written incomplete job %d", copies))
	now(copies, "failed")
	is("it has failed", "written, written incomplete")
	s.do(func(tx *library.Tx) error { return tx.Fill(second) })
	is("both are there", "written, written")
}

// A copy counts when everything on it was read back. Until then, the volume has one copy, as
// long as there is any tape.
func TestGoodCopies(t *testing.T) {
	t.Parallel()
	s := newShelfWithPlaces(t)
	good := func(when string, want int) {
		t.Helper()
		all, err := s.Volumes(t.Context(), "ps5")
		s.must(err)
		if got := all[0].GoodCopies(); got != want {
			t.Errorf("%s: %d good copies, want %d: %+v", when, got, want, all[0])
		}
	}
	job, _ := s.reserve(ps5(0, 1))
	good("only a job", 0)
	s.formatted(job, s.begin(job, "c1").Barcode)
	good("an empty tape", 0)
	s.do(func(tx *library.Tx) error { return errors.Join(tx.Written("T001", empty), tx.Fill("T001")) })
	good("one full tape", 1)
	second := s.write(ps5(1, 2))
	good("while copy 2 is being written", 1)
	begun := func(when, want string) {
		t.Helper()
		all, err := s.Volumes(t.Context(), "ps5")
		s.must(err)
		var got []string
		for _, one := range all[0].Unfinished() {
			got = append(got, one.Tape)
		}
		if missing := all[0].MissingCopies(); strings.Join(got, " ") != want || len(missing) != 0 {
			t.Errorf("%s: nobody finishes %q, want %q, and %+v are missing", when, got, want, missing)
		}
	}
	begun("no job writes it", second)
	s.do(func(tx *library.Tx) error { return tx.Written(second, empty) })
	good("with a part of copy 2", 1)
	begun("no job goes on with it", second)
	s.do(func(tx *library.Tx) error { return tx.Fill(second) })
	good("with both", 2)
	begun("with both", "")
	s.do(func(tx *library.Tx) error { return tx.Damage("T001") })
	good("with a damaged one", 1)
	s.do(func(tx *library.Tx) error { return tx.Lose(second) })
	good("with none", 0)
}
