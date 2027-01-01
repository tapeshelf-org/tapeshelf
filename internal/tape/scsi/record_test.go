package scsi

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestRecord(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "recorded")
	for range 2 { // the second run adds to the first
		d := replayed(t, "inquiry-hp-lto5", "serial-hp-lto5", "sense-cleaning")
		if err := d.Record(dir); err != nil {
			t.Fatal(err)
		}
		if _, err := d.Inquiry(); err != nil {
			t.Fatal(err)
		}
		if err := d.TestUnitReady(); !errors.Is(err, ErrCleaningCartridge) {
			t.Fatal(err)
		}
		if err := d.Close(); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	want := []string{
		"0001-inquiry.json", "0002-inquiry.json", "0003-test-unit-ready.json",
		"0004-inquiry.json", "0005-inquiry.json", "0006-test-unit-ready.json",
	}
	if !slices.Equal(names, want) {
		t.Errorf("files %v, want %v", names, want)
	}
	for file, name := range map[string]string{"0002-inquiry.json": "serial-hp-lto5", "0003-test-unit-ready.json": "sense-cleaning"} {
		got, err := ReadExchange(filepath.Join(dir, file))
		want := fixture(t, name)
		want.Source, want.Synthetic = "", false
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s = %+v, %v\nwant %+v", file, got, err, want)
		}
	}
	if info, err := os.Stat(filepath.Join(dir, names[0])); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("the files must be private: %v, %v", info.Mode(), err)
	}
}

func TestRecordTrouble(t *testing.T) {
	cause := errors.New("no answer")
	dir := t.TempDir()
	d := New(&answer{err: cause})
	if err := d.Record(dir); err != nil {
		t.Fatal(err)
	}
	if err := d.TestUnitReady(); !errors.Is(err, cause) {
		t.Errorf("the recorder must pass errors on: %v", err)
	}
	if x, err := ReadExchange(filepath.Join(dir, "0001-test-unit-ready.json")); err != nil || x.Error != "no answer" {
		t.Errorf("recorded %+v, %v", x, err)
	}

	// The files cannot be written, but the drive works.
	d = New(&answer{})
	gone := filepath.Join(t.TempDir(), "gone")
	if err := d.Record(gone); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	if err := d.TestUnitReady(); err != nil {
		t.Errorf("trouble with the files reported as trouble with the drive: %v", err)
	}
	if err := d.Close(); err == nil {
		t.Error("Close must report that the recording failed")
	}
	if err := d.Record(dir); !errors.Is(err, ErrNoDevice) {
		t.Errorf("Record after Close: %v", err)
	}
}

// What a drive says about the end of the data must still be there in a fixture.
func TestRedactKeepsTheEndOfData(t *testing.T) {
	page := []byte{0x17, 0, 0, 34,
		0x00, 0x40, 3, 10, '2', '0', '1', '2', '3', '4', '5', '6', '7', '8',
		0x02, 0x03, 3, 16, 7, 0, 0, 0, 0, 0, 0x21, 0x22, 7, 0, 0, 1, 0xFF, 0xFF, 0xFF, 0xFF}
	red := Redact(Exchange{CDB: logSenseCDB(0x17, 100), Data: page})
	params, err := parseLogPage(0x17, red.Data)
	if err != nil {
		t.Fatal(err)
	}
	if ends := parseEnds(params, 2); !slices.Equal(ends, []End{EndMarked, EndMissing}) || !bytes.Equal(red.Data[22:], page[22:]) {
		t.Errorf("%v from % X", ends, red.Data)
	}
	if bytes.Contains(red.Data, []byte("2012")) {
		t.Errorf("a serial number is still there: % X", red.Data)
	}
	// The same numbers in another shape can be anything.
	page[22] = 6
	if red := Redact(Exchange{CDB: logSenseCDB(0x17, 100), Data: page}); bytes.Contains(red.Data, []byte{0x21, 0x22}) {
		t.Errorf("an unknown shape stays: % X", red.Data)
	}
}

func TestRedact(t *testing.T) {
	x := fixture(t, "mam-ltfs-lto5")
	red := Redact(x)
	for _, secret := range []string{"TEST0000001", "HU0000TEST", "Zdj", "cia Vol", "T00007L5", "20190314"} {
		if !bytes.Contains(x.Data, []byte(secret)) {
			t.Fatalf("the fixture lacks %q", secret)
		}
		if bytes.Contains(red.Data, []byte(secret)) {
			t.Errorf("%q is still there", secret)
		}
	}
	before, _ := parseAttributes(x.Data)
	after, err := parseAttributes(red.Data)
	if err != nil || len(after) != len(before) {
		t.Fatalf("the redacted answer does not parse: %v", err)
	}
	for i := range after {
		if after[i].ID != before[i].ID || len(after[i].Value) != len(before[i].Value) {
			t.Errorf("attribute %04Xh changed its size", uint16(before[i].ID))
		}
	}
	if c := newCartridge(after); c.Serial != "XXXXXXXXXXX" || c.LoadCount.N != 37 || c.Manufacturer != "FUJIFILM" {
		t.Errorf("redacted cartridge: %+v", c)
	}

	ibm := append(bytes.Repeat([]byte{' '}, 36), "2012345678"...) // IBM puts the serial number here
	sense := append([]byte{0x70, 0, 3, 1, 2, 3, 4, 0x3A, 0, 0, 0, 0, 0x11, 0, 0, 0, 0, 0}, "VOL001"...)
	for name, x := range map[string]Exchange{
		"inquiry":         {CDB: []byte{0x12, 0, 0, 0, 96, 0}, Data: ibm},
		"device id page":  {CDB: []byte{0x12, 1, 0x83, 0, 96, 0}, Data: append([]byte{1, 0x83, 0, 10}, "2012345678"...)},
		"log page":        {CDB: logSenseCDB(0x17, 100), Data: append([]byte{0x17, 0, 0, 14, 0, 0x40, 0, 10}, "2012345678"...)},
		"log, padded":     {CDB: logSenseCDB(0x17, 100), Data: append([]byte{0x17, 0, 0, 12, 0, 0x40, 0, 8}, "2012345\x00"...)},
		"log, cut off":    {CDB: logSenseCDB(0x17, 100), Data: append([]byte{0x17, 0, 0, 99, 0, 0x40, 0, 99}, "2012345678"...)},
		"after the page":  {CDB: logSenseCDB(0x17, 100), Data: append([]byte{0x17, 0, 0, 0}, "2012345678"...)},
		"after the list":  {CDB: readAttributeCDB(0, 100), Data: append([]byte{0, 0, 0, 0}, "2012345678"...)},
		"written":         {CDB: writeAttributeCDB(0, 100), Out: append([]byte{0, 0, 0, 15, 8, 6, 1, 0, 10}, "2012345678"...)},
		"mode page":       {CDB: modeSenseCDB(64), Data: ibm},
		"unknown command": {CDB: []byte{0x83}, Data: ibm, Out: ibm},
		"read a block":    {CDB: []byte{0x08, 2, 0, 0, 100, 0}, Data: ibm},
		"no command":      {Data: ibm, Out: ibm},
		"sense":           {CDB: make([]byte, 6), Sense: sense},
	} {
		x.CDB = slices.Clone(x.CDB)
		red := Redact(x)
		all := strings.Join([]string{string(red.Data), string(red.Out), string(red.Sense)}, "|")
		if strings.Contains(all, "12345") || strings.Contains(all, "VOL001") {
			t.Errorf("%s: %q", name, all)
		}
	}
	// The spaces between the words would tell something about a text.
	if red := Redact(Exchange{CDB: []byte{0x08, 2, 0, 0, 100, 0}, Data: []byte("two words")}); !bytes.Equal(red.Data, make([]byte, 9)) {
		t.Errorf("redacted block: %q", red.Data)
	}
	if s, _ := parseSense(Redact(Exchange{Sense: sense}).Sense); s != (Sense{Key: 3, ASC: 0x11}) {
		t.Errorf("redacted sense: %v", s)
	}
}
