package scsi

import (
	"bytes"
	"encoding/binary"
	"errors"
	"slices"
	"strings"
	"testing"
)

// drive imitates a drive with a tape as far as labelling needs it.
type drive struct {
	t           testing.TB
	ready, mode Response
	mam         []byte
	write       Response
	forget      bool // accept a write and lose it
	sent        []Request
}

func newDrive(t testing.TB) *drive {
	return &drive{t: t, mode: fixture(t, "mode-hp-lto5").response(), mam: fixture(t, "mam-new-lto5").Data}
}

func (d *drive) Close() error { return nil }

func (d *drive) Do(r Request) (Response, error) {
	d.sent = append(d.sent, r)
	switch r.CDB[0] {
	case 0x00:
		return d.ready, nil
	case 0x5A:
		return d.mode, nil
	case 0x8C:
		return Response{Data: d.mam}, nil
	case 0x8D:
		if d.write.Status == 0 && !d.forget {
			d.mam = append(slices.Clone(d.mam), r.Out[4:]...)
			binary.BigEndian.PutUint32(d.mam, uint32(len(d.mam)-4))
		}
		return d.write, nil
	}
	d.t.Fatalf("unexpected command % X", r.CDB)
	return Response{}, nil
}

func (d *drive) writes() (n int) {
	for _, r := range d.sent {
		if r.CDB[0] == 0x8D {
			n++
		}
	}
	return n
}

func TestWriteLabel(t *testing.T) {
	d := newDrive(t)
	if err := NewWritable(d).WriteLabel("TEST0000002", Label{VolumeName: "Zdjęcia Vol. 1", Barcode: "T00007L5"}); err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(d.sent, func(r Request) bool { return r.CDB[0] == 0x8D })
	got := d.sent[i]

	// 4 bytes of length, then 165, 6 and 37 bytes.
	want := []byte{0, 0, 0, 208}
	want = append(want, 0x08, 0x03, 0x02, 0, 160)
	want = append(want, "Zdj\xc4\x99cia Vol. 1"...)
	want = append(want, make([]byte, 145)...)
	want = append(want, 0x08, 0x05, 0x00, 0, 1, 0x81)
	want = append(want, 0x08, 0x06, 0x01, 0, 32)
	want = append(want, "T00007L5                        "...)
	if !bytes.Equal(got.Out, want) {
		t.Errorf("parameter list\n% X, want\n% X", got.Out, want)
	}
	if cdb := []byte{0x8D, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 212, 0, 0}; !bytes.Equal(got.CDB, cdb) || got.In != 0 {
		t.Errorf("CDB % X, want % X", got.CDB, cdb)
	}
	c, err := New(d).Cartridge(0)
	if err != nil || c.VolumeName != "Zdjęcia Vol. 1" || c.Barcode != "T00007L5" {
		t.Errorf("read back: %+v, %v", c, err)
	}

	// One field alone leaves the other out of the command.
	d = newDrive(t)
	if err := NewWritable(d).WriteLabel("TEST0000002", Label{Barcode: "T00007L5"}); err != nil {
		t.Fatal(err)
	}
	if i := slices.IndexFunc(d.sent, func(r Request) bool { return r.CDB[0] == 0x8D }); len(d.sent[i].Out) != 4+37 {
		t.Errorf("bar code alone: % X", d.sent[i].Out)
	}
}

func TestWriteLabelRefusals(t *testing.T) {
	const serial = "TEST0000002"
	name := Label{VolumeName: "Photos Vol. 1"}
	tests := []struct {
		name   string
		serial string
		label  Label
		setup  func(*drive)
		want   error
	}{
		{"no serial number", "", name, nil, ErrWrongCartridge},
		{"another tape", "TEST0000009", name, nil, ErrWrongCartridge},
		{"chip without a serial number", "", name, func(d *drive) { d.mam = []byte{0, 0, 0, 0} }, ErrWrongCartridge},
		{"cleaning cartridge", "TEST0000003", name, func(d *drive) { d.mam = fixture(t, "mam-cleaning").Data }, ErrWrongCartridge},
		{"write-protected", serial, name, func(d *drive) { d.mode = fixture(t, "mode-hp-lto5-protected").response() }, ErrWriteProtected},
		{"no tape", serial, name, func(d *drive) { d.ready = checkCondition(2, 0x3A, 0) }, ErrNoMedium},
		{"tape just changed", serial, name, func(d *drive) { d.ready = checkCondition(6, 0x28, 0) }, ErrMediumChanged},
		{"nothing to write", serial, Label{}, nil, ErrInvalidLabel},
		{"name too long", serial, Label{VolumeName: strings.Repeat("ę", 81)}, nil, ErrInvalidLabel},
		{"name with a newline", serial, Label{VolumeName: "a\nb"}, nil, ErrInvalidLabel},
		{"name with NUL", serial, Label{VolumeName: "a\x00b"}, nil, ErrInvalidLabel},
		{"name not UTF-8", serial, Label{VolumeName: "a\xff"}, nil, ErrInvalidLabel},
		{"name with a space at the end", serial, Label{VolumeName: "a "}, nil, ErrInvalidLabel},
		{"barcode too long", serial, Label{Barcode: strings.Repeat("T", 33)}, nil, ErrInvalidLabel},
		{"barcode not ASCII", serial, Label{Barcode: "Ę00007L5"}, nil, ErrInvalidLabel},
	}
	for _, tt := range tests {
		d := newDrive(t)
		if tt.setup != nil {
			tt.setup(d)
		}
		if err := NewWritable(d).WriteLabel(tt.serial, tt.label); !errors.Is(err, tt.want) {
			t.Errorf("%s: %v, want %q", tt.name, err, tt.want)
		}
		if d.writes() != 0 {
			t.Errorf("%s: something was written", tt.name)
		}
	}

	d := newDrive(t)
	if err := New(d).WriteLabel(serial, name); !errors.Is(err, ErrReadOnly) || len(d.sent) != 0 {
		t.Errorf("a device opened with Open: %v, %d commands", err, len(d.sent))
	}

	// With a write-protected cartridge, the drive decides.
	for _, refuses := range []bool{false, true} {
		d := newDrive(t)
		d.mode = fixture(t, "mode-hp-lto5-protected").response()
		want := error(nil)
		if refuses {
			d.write, want = checkCondition(7, 0x27, 0), ErrWriteProtected
		}
		if err := NewWritable(d).WriteLabel(serial, Label{VolumeName: "Photos Vol. 1", Protected: true}); !errors.Is(err, want) || d.writes() != 1 {
			t.Errorf("write-protected, and the drive refuses: %v: %v, %d writes", refuses, err, d.writes())
		}
	}

	// Failures of the write itself.
	d = newDrive(t)
	d.forget = true
	if err := NewWritable(d).WriteLabel(serial, name); !errors.Is(err, ErrNotStored) {
		t.Errorf("lost write: %v", err)
	}
	d = newDrive(t)
	d.write = checkCondition(6, 0x28, 0)
	if err := NewWritable(d).WriteLabel(serial, name); !errors.Is(err, ErrMediumChanged) || d.writes() != 1 {
		t.Errorf("tape changed before the write: %v, %d writes", err, d.writes())
	}
}
