package scsi

import (
	"bytes"
	"errors"
	"testing"
	"time"
)

func TestMotionCommands(t *testing.T) {
	for _, tt := range []struct {
		name  string
		call  func(*Device) error
		cdb   []byte
		in    int
		limit time.Duration
	}{
		{"locate", func(d *Device) error { return d.Locate(1, 0x0102030405) },
			[]byte{0x92, 2, 0, 1, 0, 0, 0, 1, 2, 3, 4, 5, 0, 0, 0, 0}, 0, 70 * time.Minute},
		{"read", func(d *Device) error { _, err := d.ReadBlock(64 << 10); return err },
			[]byte{0x08, 2, 1, 0, 0, 0}, 64 << 10, 70 * time.Minute},
		{"read too much", func(d *Device) error { _, err := d.ReadBlock(1 << 30); return err },
			[]byte{0x08, 2, 0x10, 0, 0, 0}, 1 << 20, 70 * time.Minute},
		{"load", (*Device).Load, []byte{0x1B, 1, 0, 0, 1, 0}, 0, 20 * time.Minute},
		{"unload", (*Device).Unload, []byte{0x1B, 0, 0, 0, 0, 0}, 0, 20 * time.Minute},
		{"allow removal", (*Device).AllowRemoval, []byte{0x1E, 0, 0, 0, 0, 0}, 0, time.Minute},
	} {
		a := &answer{}
		if err := tt.call(New(a)); err != nil || len(a.sent) != 1 {
			t.Errorf("%s: %v, %d commands", tt.name, err, len(a.sent))
			continue
		}
		if r := a.sent[0]; !bytes.Equal(r.CDB, tt.cdb) || r.In != tt.in || r.Out != nil || r.Timeout != tt.limit {
			t.Errorf("%s: %+v, want CDB % X, %d bytes in, %v", tt.name, r, tt.cdb, tt.in, tt.limit)
		}
	}
}

func TestReadBlock(t *testing.T) {
	filemark := checkCondition(0, 0, 1)
	filemark.Sense[2] |= 0x80
	longer := checkCondition(0, 0, 0) // the block is longer than what was asked for
	longer.Sense[2] |= 0x20
	longer.Data = []byte("VOL1")
	stream := Response{Status: 2, Sense: []byte{0x72, 0, 0, 1, 0, 0, 0, 8, 0x00, 2, 0, 0, 0x04, 2, 0, 0x80}}
	for _, tt := range []struct {
		name string
		r    Response
		want error
		data string
	}{
		{"block", Response{Data: []byte("VOL1")}, nil, "VOL1"},
		{"longer block", longer, nil, "VOL1"},
		{"file mark", filemark, ErrFilemark, ""},
		{"file mark in a descriptor", stream, ErrFilemark, ""},
		{"blank", checkCondition(8, 0, 5), ErrEndOfData, ""},
		// Neither of these proves that the tape is blank.
		{"void tape", checkCondition(8, 0x14, 1), ErrMedium, ""},
		{"no end of data", checkCondition(8, 0x14, 3), ErrMedium, ""},
		{"blank check alone", checkCondition(8, 0, 0), ErrMedium, ""},
		{"unreadable", checkCondition(3, 0x11, 0), ErrMedium, ""},
	} {
		data, err := New(&answer{Response: tt.r}).ReadBlock(4)
		if !errors.Is(err, tt.want) || (tt.want == nil) != (err == nil) || string(data) != tt.data {
			t.Errorf("%s: %q, %v; want %q, %v", tt.name, data, err, tt.data, tt.want)
		}
	}
}

func TestPartitions(t *testing.T) {
	page := func(descriptor byte, rest ...byte) []byte {
		b := make([]byte, 8+int(descriptor))
		b[1], b[7] = byte(len(b)+len(rest)-2), descriptor
		return append(b, rest...)
	}
	for _, tt := range []struct {
		name string
		data []byte
		want int
	}{
		{"one", page(8, 0x11, 10, 1, 0), 1},
		{"two", page(8, 0x11, 10, 1, 1), 2},
		{"no block descriptor", page(0, 0x91, 10, 1, 1), 2},
		{"another page", page(8, 0x10, 10, 1, 1), 0},
		{"cut off", page(8, 0x11), 0},
		{"empty", nil, 0},
	} {
		got, err := New(&answer{Response: Response{Data: tt.data}}).Partitions()
		if got != tt.want || (err != nil) != (tt.want == 0) {
			t.Errorf("%s: %d, %v; want %d", tt.name, got, err, tt.want)
		}
	}
}

func TestCoherency(t *testing.T) {
	// What mkltfs 2.4.9.0 wrote with its directory backend.
	value := append([]byte{
		8, 0, 0, 0, 0, 0, 0, 0, 7, 0, 0, 0, 0, 0, 0, 0, 3, 0, 0, 0, 0, 0, 0, 0, 5, 0, 43,
	}, "LTFS\x0083850c7f-3fc3-4e41-9977-049beee964d4\x00\x01"...)
	want := Coherency{VolumeChange: 7, Generation: 3, Block: 5, UUID: "83850c7f-3fc3-4e41-9977-049beee964d4"}
	if got, ok := (Attributes{{ID: AttrCoherency, Value: value}}).Coherency(); got != want || !ok {
		t.Errorf("Coherency = %+v, %t", got, ok)
	}
	// As LTFS 2.4.9.0 has written it to a virtual drive: what was in its memory is behind "LTFS".
	dirty := bytes.Replace(value, []byte("LTFS\x00"), []byte("LTFSi"), 1)
	if got, ok := (Attributes{{ID: AttrCoherency, Value: dirty}}).Coherency(); got != want || !ok {
		t.Errorf("without the NUL behind LTFS, Coherency = %+v, %t", got, ok)
	}
	for name, as := range map[string]Attributes{
		"none":           nil,
		"cut off":        {{ID: AttrCoherency, Value: value[:60]}},
		"another length": {{ID: AttrCoherency, Value: append([]byte{4}, value[1:]...)}},
		"version 0":      {{ID: AttrCoherency, Value: append(value[:69:69], 0)}},
		"not LTFS":       {{ID: AttrCoherency, Value: bytes.Replace(value, []byte("LTFS"), []byte("XXXX"), 1)}},
	} {
		if got, ok := as.Coherency(); ok {
			t.Errorf("%s: %+v", name, got)
		}
	}
}
