package library_test

import (
	"errors"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

func TestOwnVolume(t *testing.T) {
	ours := tape.Tape{Content: tape.ContentVolume, Generation: 5, Volume: tape.VolumeInfo{Name: "PS5 Vol. 12", Barcode: "T00007L5"}}
	if !library.OwnVolume(&ours) {
		t.Error("it does not look like one of ours")
	}
	for name, change := range map[string]func(*tape.Tape){
		"blank":              func(t *tape.Tape) { t.Content = tape.ContentBlank },
		"no barcode":         func(t *tape.Tape) { t.Volume.Barcode = "" },
		"another barcode":    func(t *tape.Tape) { t.Volume.Barcode = "ABC123L5" },
		"no prefix":          func(t *tape.Tape) { t.Volume.Barcode = "000007L5" },
		"another generation": func(t *tape.Tape) { t.Volume.Barcode = "T00007L6" },
		"another name":       func(t *tape.Tape) { t.Volume.Name = "BACKUP" },
		"no volume":          func(t *tape.Tape) { t.Volume.Name = "PS5 Vol. " },
		"no number":          func(t *tape.Tape) { t.Volume.Name = "PS5 Vol. x" },
	} {
		other := ours
		if change(&other); library.OwnVolume(&other) {
			t.Errorf("%s: it looks like one of ours", name)
		}
	}
}

func TestValidLabel(t *testing.T) {
	for label, want := range map[[2]string]bool{
		{"T007", "T00007L5"}: true, {"AB0001", "AB0001L6"}: true, {"T7", "T00007L5"}: true,
		{"T007", "T00008L5"}: false, {"T007", ""}: false, {"", "T00007L5"}: false, {"T000", "T00000L5"}: false,
		{"007", "000007L5"}: false, {"t007", "t00007L5"}: false, {"T../", "T../07L5"}: false, {"T0000007", "T0000007L5"}: false,
	} {
		if got := library.ValidLabel(label[0], label[1]); got != want {
			t.Errorf("%q: %t", label, got)
		}
	}
}

// describe adds a tape as one that says this about itself.
func (s *shelf) describe(d library.Described) (library.Tape, error) {
	s.Helper()
	var made library.Tape
	err := s.Change(s.Context(), func(t *library.Tx) (err error) {
		if made, err = t.Describe(d); err != nil {
			return err
		}
		return t.CloseDescribed(d)
	})
	if err != nil {
		return made, err
	}
	return s.tape(d.ID), nil
}

func TestDescribe(t *testing.T) {
	s := newShelf(t)
	s.write(ps5(0, 1)) // T001, Vol. 1
	at := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	d := library.Described{
		ID: "T007", Barcode: "T00007L5", Generation: 5, Cartridge: "HU7", UUID: "seven", Collection: "ps5", Volume: 3, Copy: 2,
		FormattedAt: at, WrittenAt: at.AddDate(0, 1, 0), Usage: tape.Usage{Capacity: 1000, Free: 400}, OwnBytes: 51,
	}
	for range 2 { // the second time, nothing changes
		got, err := s.describe(d)
		s.must(err)
		if got.Volume != 3 || got.Copy != 2 || got.Collection != "ps5" || got.UUID != "seven" || got.Full || got.Usage.Used() != 600 ||
			!got.FormattedAt.Equal(at) || got.WrittenAt == nil || !got.WrittenAt.Equal(d.WrittenAt) || got.OwnBytes == nil || *got.OwnBytes != 51 || got.Barcode != "T00007L5" || got.Cartridge != "HU7" {
			t.Errorf("the tape is %+v", got)
		}
	}
	d.Full = true
	if got, err := s.describe(d); err != nil || !got.Full {
		t.Errorf("the tape is %+v, %v", got, err)
	}
	for name, change := range map[string]func(*library.Described){
		"another volume has the number": func(d *library.Described) { d.UUID = "other" },
		"another number":                func(d *library.Described) { d.ID, d.Barcode = "T008", "T00008L5" },
		"another collection":            func(d *library.Described) { d.Collection = "docs" },
		"another volume number":         func(d *library.Described) { d.Volume = 4 },
		"no such copy":                  func(d *library.Described) { d.ID, d.Barcode, d.UUID, d.Copy = "T009", "T00009L5", "nine", 9 },
		"no volume":                     func(d *library.Described) { d.ID, d.Barcode, d.UUID = "T009", "T00009L5", "" },
	} {
		other := d
		change(&other)
		if _, err := s.describe(other); !errors.Is(err, library.ErrNotOurs) {
			t.Errorf("%s: %v", name, err)
		}
	}

	// A new tape in the place of one that is there takes it.
	next := d
	next.ID, next.Barcode, next.UUID, next.Cartridge, next.Full = "T010", "T00010L5", "ten", "HU10", false
	if got, err := s.describe(next); err != nil || got.Replaces != "T007" && s.tape("T007").ReplacedBy != "T010" {
		t.Errorf("the tape is %+v, %v, and T007 is %+v", got, err, s.tape("T007"))
	}
	if err := s.Change(s.Context(), func(t *library.Tx) error { return t.CloseDescribed(library.Described{UUID: "unknown"}) }); err == nil {
		t.Error("a tape that nobody knows was closed")
	}
}
