package scsi

import (
	"bytes"
	"encoding/binary"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// The bytes are written out from the tables in the manuals, not computed.
func TestCommandBytes(t *testing.T) {
	tests := []struct {
		name string
		call func(*Device)
		cdb  []byte
		in   int
	}{
		{"test unit ready", func(d *Device) { d.TestUnitReady() }, []byte{0, 0, 0, 0, 0, 0}, 0},
		{"inquiry", func(d *Device) { d.Inquiry() }, []byte{0x12, 0, 0, 0, 0x60, 0}, 96},
		{"statistics", func(d *Device) { d.Statistics() }, []byte{0x4D, 0, 0x54, 0, 0, 0, 0, 0x40, 0, 0}, 16384},
		{"cleaning required", func(d *Device) { d.CleaningRequired() }, []byte{0x4D, 0, 0x4C, 0, 0, 0, 0, 0x40, 0, 0}, 16384},
		{"alerts", func(d *Device) { d.TapeAlerts() }, []byte{0x4D, 0, 0x52, 0, 0, 0, 0, 0x40, 0, 0}, 16384},
		{"alerts and clear", func(d *Device) { d.TapeAlertsAndClear() }, []byte{0x4D, 0, 0x6E, 0, 0, 0, 0, 0x40, 0, 0}, 16384},
		{"any log page", func(d *Device) { d.LogPage(0x31) }, []byte{0x4D, 0, 0x71, 0, 0, 0, 0, 0x40, 0, 0}, 16384},
		{"attributes", func(d *Device) { d.Attributes(1) },
			[]byte{0x8C, 0, 0, 0, 0, 0, 0, 1, 0, 0, 0, 0, 0x80, 0, 0, 0}, 32768},
	}
	for _, tt := range tests {
		a := &answer{}
		tt.call(New(a))
		if len(a.sent) != 1 {
			t.Errorf("%s: %d commands, want 1", tt.name, len(a.sent))
			continue
		}
		r := a.sent[0]
		if !bytes.Equal(r.CDB, tt.cdb) || r.In != tt.in || r.Out != nil || r.Timeout != time.Minute {
			t.Errorf("%s: %+v, want CDB % X and %d bytes in", tt.name, r, tt.cdb, tt.in)
		}
	}

	// These are second commands of a method.
	for _, tt := range []struct {
		name      string
		got, want []byte
	}{
		{"serial number", inquiryCDB(0x80, 252), []byte{0x12, 1, 0x80, 0, 0xFC, 0}},
		{"mode sense", modeSenseCDB(64), []byte{0x5A, 0, 0, 0, 0, 0, 0, 0, 0x40, 0}},
		{"write attribute", writeAttributeCDB(1, 0x1234), []byte{0x8D, 0, 0, 0, 0, 0, 0, 1, 0, 0, 0, 0, 0x12, 0x34, 0, 0}},
	} {
		if !bytes.Equal(tt.got, tt.want) {
			t.Errorf("%s: % X, want % X", tt.name, tt.got, tt.want)
		}
	}
}

func TestInquiry(t *testing.T) {
	tests := []struct {
		fixtures []string
		want     Identity
	}{
		{[]string{"inquiry-hp-lto5", "serial-hp-lto5"},
			Identity{Vendor: "HP", Product: "Ultrium 5-SCSI", Firmware: "Z64D", Serial: "HU0000TEST", Tape: true, Generation: LTO5}},
		{[]string{"inquiry-hpe-lto9", "serial-hpe-lto9"},
			Identity{Vendor: "HPE", Product: "Ultrium 9-SCSI", Firmware: "S2S1", Serial: "XXXXXXXXXX", Tape: true, Generation: LTO9}},
		{[]string{"inquiry-hp-lto7", "serial-unsupported"},
			Identity{Vendor: "HP", Product: "Ultrium 7-SCSI", Firmware: "Q387", Tape: true, Generation: LTO7}},
		{[]string{"inquiry-disk", "serial-unsupported"},
			Identity{Vendor: "ACME", Product: "Disk", Firmware: "1.00"}},
	}
	for _, tt := range tests {
		got, err := replayed(t, tt.fixtures...).Inquiry()
		if err != nil || got != tt.want {
			t.Errorf("%v: %+v, %v\nwant %+v", tt.fixtures, got, err, tt.want)
		}
	}
}

func TestGenerations(t *testing.T) {
	for product, want := range map[string]Generation{
		"Ultrium 5-SCSI": LTO5, "Ultrium 9-SCSI  ": LTO9,
		"ULT3580-TD6": LTO6, "ULT3580-HH7": LTO7, "ULTRIUM-TD8": LTO8, "ULTRIUM-HH5": LTO5,
		"HH LTO Gen 6": LTO6, "ULTRIUM 5": LTO5, "ULTRIUM-TDA": LTO10, "Ultrium 10-SCSI": LTO10,
		"Ultrium 11-SCSI": "", "Ultrium 0-SCSI": "", "Ultrium": "", "ULTRIUM-TD": "", "DLT7000": "", "": "",
	} {
		if got := DriveGeneration(product); got != want {
			t.Errorf("DriveGeneration(%q) = %q, want %q", product, got, want)
		}
	}
	for density, want := range map[byte]Generation{
		0x46: LTO4, 0x58: LTO5, 0x5A: LTO6, 0x5C: LTO7, 0x5D: LTOM8, 0x5E: LTO8, 0x60: LTO9, 0: "", 0xFF: "",
	} {
		if got := TapeGeneration(density); got != want {
			t.Errorf("TapeGeneration(%02Xh) = %q, want %q", density, got, want)
		}
	}
}

func TestTapeAlerts(t *testing.T) {
	want := []TapeAlert{4, 9, 20, 36, 55}
	if got, err := replayed(t, "log-12-flags").TapeAlerts(); err != nil || !slices.Equal(got, want) {
		t.Errorf("page 12h: %v, %v", got, err)
	}
	if got, err := replayed(t, "log-2e-flags").TapeAlertsAndClear(); err != nil || !slices.Equal(got, want) {
		t.Errorf("page 2Eh: %v, %v", got, err)
	}
	if got, err := replayed(t, "log-2e-hpe-lto9").TapeAlertsAndClear(); err != nil || len(got) != 0 {
		t.Errorf("page 2Eh of an idle drive: %v, %v", got, err)
	}

	for _, tt := range []struct {
		flag     TapeAlert
		name     string
		severity Severity
	}{
		{4, "Media", Critical},
		{9, "Write-Protect", Critical},
		{20, "Clean Now", Critical},
		{21, "Clean Periodic", Warning},
		{36, "Drive Temperature", Warning},
		{11, "Cleaning Media", Information},
		{44, "TapeAlert 44", Warning},
	} {
		if tt.flag.String() != tt.name || tt.flag.Severity() != tt.severity {
			t.Errorf("flag %d: %q, %s", tt.flag, tt.flag, tt.flag.Severity())
		}
	}
	// The first and the last flag are the outer bits.
	if got := alertsFromBits([]byte{0x80, 0, 0, 0, 0, 0, 0, 1}); !slices.Equal(got, []TapeAlert{1, 64}) {
		t.Errorf("outer bits: %v", got)
	}
	a := &answer{}
	if _, err := New(a).LogPage(0x2E); !errors.Is(err, ErrIllegalRequest) || len(a.sent) != 0 {
		t.Errorf("LogPage must not clear the flags: %v, %d commands", err, len(a.sent))
	}
}

func TestLogPages(t *testing.T) {
	known := func(n uint64) Count { return Count{N: n, Known: true} }
	s, err := replayed(t, "log-14-hp-lto5").Statistics()
	want := Statistics{
		Loads: known(812), Cleanings: known(6), PowerOnHours: known(20411), MotionHours: known(1533),
		MetersOfTape: known(4812077), HoursSinceCleaned: known(57),
	}
	if err != nil || s != want {
		t.Errorf("statistics = %+v, %v", s, err)
	}

	if n, err := replayed(t, "log-03-errors").CorrectedReads(); err != nil || n != known(17) {
		t.Errorf("corrected reads = %v, %v", n, err)
	}
	uncounted := &answer{Response: Response{Data: []byte{0x03, 0, 0, 5, 0, 6, 0, 1, 2}}}
	if n, err := New(uncounted).CorrectedReads(); err != nil || n.Known {
		t.Errorf("corrected reads = %v, %v, want unknown", n, err)
	}

	// The second byte of two is the temperature, and FFh is no temperature.
	page := func(now, limit byte) Response {
		return Response{Data: []byte{0x0D, 0, 0, 12, 0, 0, 0x40, 2, 0, now, 0, 1, 0x40, 2, 0, limit}}
	}
	for _, tt := range []struct {
		answer Response
		want   Temperature
	}{
		{page(52, 0xFF), Temperature{Now: known(52)}},
		{page(52, 60), Temperature{Now: known(52), Limit: known(60)}},
		{page(0, 60), Temperature{Now: known(0), Limit: known(60)}},
		{page(0xFF, 0xFF), Temperature{}},
		{Response{Data: []byte{0x0D, 0, 0, 0}}, Temperature{}},
		{Response{Data: []byte{0x0D, 0, 0, 5, 0, 0, 0x40, 1, 52}}, Temperature{}}, // too short to know which byte it is
	} {
		if got, err := New(&answer{Response: tt.answer}).Temperature(); err != nil || got != tt.want {
			t.Errorf("temperature of % x = %+v, %v, want %+v", tt.answer.Data, got, err, tt.want)
		}
	}
	list := &answer{Response: Response{Data: []byte{0, 0, 0, 3, 0, 0x0D, 0x12, 0xEE}}}
	if got, err := New(list).LogPages(); err != nil || !bytes.Equal(got, []byte{0, 0x0D, 0x12}) {
		t.Errorf("the pages are % x, %v", got, err)
	}
	for _, bad := range [][]byte{{0, 0, 0}, {0x0D, 0, 0, 0}, {0, 0, 0, 4, 1}} {
		if got, err := New(&answer{Response: Response{Data: bad}}).LogPages(); !errors.Is(err, ErrMalformed) {
			t.Errorf("% x has the pages % x, %v", bad, got, err)
		}
	}

	if dirty, err := replayed(t, "log-0c-hpe-lto9").CleaningRequired(); err != nil || dirty {
		t.Errorf("cleaning required = %v, %v", dirty, err)
	}
	soiled := &answer{Response: Response{Data: []byte{0x0C, 0, 0, 5, 1, 0, 0x40, 1, 1}}}
	if dirty, err := New(soiled).CleaningRequired(); err != nil || !dirty {
		t.Errorf("cleaning required = %v, %v, want true", dirty, err)
	}

	// The numbers that sg_logs printed for the same capture.
	params, err := replayed(t, "log-31-hpe-lto9").LogPage(0x31)
	if err != nil || len(params) != 4 || params[0].Uint() != known(0x9E4EEF) || params[2].Uint() != known(0x105EF39) {
		t.Errorf("page 31h: %+v, %v", params, err)
	}
	params, err = replayed(t, "log-17-hpe-lto9").LogPage(0x17)
	i := slices.IndexFunc(params, func(p LogParameter) bool { return p.Code == 0x10 })
	if err != nil || i < 0 || params[i].Uint() != known(7623015) {
		t.Errorf("page 17h, lifetime megabytes written: %v", err)
	}
	if got := (LogParameter{Value: make([]byte, 9)}).Uint(); got.Known || got.String() != "unknown" {
		t.Errorf("9 bytes are not a number: %v", got)
	}
}

// statistics answers the questions of EndOfData. Most of its bytes are built by hand from the tables of [IBM]
// and [HP6]; no drive has sent them.
type statistics struct {
	partitions byte
	pages      []byte
	page       []byte // 17h
	refuse     byte   // the log page that gets an error
	sent       []byte
}

func (s *statistics) Close() error { return nil }

func (s *statistics) Do(r Request) (Response, error) {
	if r.CDB[0] == opModeSense10 {
		return Response{Data: []byte{0, 18, 0, 0, 0, 0, 0, 0, 0x11, 10, 1, s.partitions - 1, 0, 0, 0, 0, 0, 0, 0, 0}}, nil
	}
	page := r.CDB[2] & 0x3F
	s.sent = append(s.sent, page)
	switch {
	case page == s.refuse && s.refuse != 0:
		return checkCondition(5, 0x24, 0), nil
	case page == 0:
		return Response{Data: append([]byte{0, 0, 0, byte(len(s.pages))}, s.pages...)}, nil
	}
	return Response{Data: s.page}, nil
}

func TestEndOfData(t *testing.T) {
	parameter := func(code uint16, value ...byte) []byte {
		return append([]byte{byte(code >> 8), byte(code), 0x03, byte(len(value))}, value...)
	}
	page := func(parameters ...[]byte) []byte {
		b := slices.Concat(parameters...)
		return append([]byte{0x17, 0, byte(len(b) >> 8), byte(len(b))}, b...)
	}
	used := func(partition byte, n uint32) []byte {
		return binary.BigEndian.AppendUint32([]byte{7, 0, 0, partition}, n)
	}
	both := func(first, second uint32) []byte {
		return parameter(0x0203, slices.Concat(used(0, first), used(1, second))...)
	}
	const missing = 0xFFFFFFFF
	valid, invalid := parameter(0, 1), parameter(0, 0)
	marked := []End{EndMarked, EndMarked}
	unknown := []End{EndUnknown, EndUnknown}
	for _, tt := range []struct {
		name string
		page []byte
		want []End
	}{
		{"marked", page(valid, both(37, 86_000)), marked},
		{"nothing written", page(valid, both(0, 0)), marked},
		{"missing on the data partition", page(valid, both(37, missing)), []End{EndMarked, EndMissing}},
		{"missing on the index partition", page(valid, both(missing, 37)), []End{EndMissing, EndMarked}},
		{"missing on both", page(valid, both(missing, missing)), []End{EndMissing, EndMissing}},
		{"the largest number", page(valid, both(37, missing-1)), marked},
		{"no word about whether the page is valid", page(both(37, 86_000)), marked},
		{"an invalid page", page(invalid, both(0, 0)), unknown},
		{"an invalid page, which LTFS believes", page(invalid, both(0, missing)), []End{EndUnknown, EndMissing}},
		{"capacities alone", page(valid, parameter(0x0202, slices.Concat(used(0, missing), used(1, missing))...)), unknown},
		{"no parameters", page(), unknown},
		{"the other order", page(valid, parameter(0x0203, slices.Concat(used(1, missing), used(0, 37))...)), []End{EndMarked, EndMissing}},
		{"one partition is not named", page(valid, parameter(0x0203, used(0, 37)...)), []End{EndMarked, EndUnknown}},
		{"a partition that the tape does not have", page(valid, parameter(0x0203, slices.Concat(used(0, 37), used(2, missing))...)), []End{EndMarked, EndUnknown}},
		{"a descriptor that is cut off", page(valid, parameter(0x0203, slices.Concat(used(0, 37), used(1, missing)[:7])...)), []End{EndMarked, EndUnknown}},
		{"a number of another size", page(valid, parameter(0x0203, 5, 0, 0, 0, 0xFF, 0xFF, 7, 0, 0, 1, 0, 0, 0, 9)), []End{EndUnknown, EndMarked}},
		{"descriptors without a length", page(valid, parameter(0x0203, 0, 0, 0)), unknown},
	} {
		s := &statistics{partitions: 2, pages: []byte{0, 0x17}, page: tt.page}
		if got, err := New(s).EndOfData(); err != nil || !slices.Equal(got, tt.want) {
			t.Errorf("%s: %v, %v, want %v", tt.name, got, err, tt.want)
		}
	}

	// A page that it does not have is not asked for.
	s := &statistics{partitions: 2, pages: []byte{0, 0x12}}
	if got, err := New(s).EndOfData(); err != nil || !slices.Equal(got, unknown) || !bytes.Equal(s.sent, []byte{0}) {
		t.Errorf("a drive without the page: %v, %v after the pages % x", got, err, s.sent)
	}
	s = &statistics{partitions: 2, pages: []byte{0, 0x17}, refuse: 0x17}
	if got, err := New(s).EndOfData(); !errors.Is(err, ErrIllegalRequest) || got != nil {
		t.Errorf("a drive that refuses the page: %v, %v", got, err)
	}
	whole := page(valid, both(37, 86_000))
	for _, n := range []int{0, 3, 10, len(whole) - 1} {
		s = &statistics{partitions: 2, pages: []byte{0, 0x17}, page: whole[:n]}
		if got, err := New(s).EndOfData(); !errors.Is(err, ErrMalformed) || got != nil {
			t.Errorf("%d bytes of the page: %v, %v", n, got, err)
		}
	}

	// A real page, of a tape with one partition.
	s = &statistics{partitions: 1, pages: []byte{0, 0x17}, page: fixture(t, "log-17-hpe-lto9").Data}
	if got, err := New(s).EndOfData(); err != nil || !slices.Equal(got, []End{EndMarked}) {
		t.Errorf("the page of an LTO-9 drive: %v, %v", got, err)
	}

	// What an HP LTO-5 drive has sent after power cuts. Its manual does not have the page.
	pages := fixture(t, "log-00-hp-lto5").Data[4:]
	for name, want := range map[string][]End{
		"log-17-hp-lto5-no-end-1": {EndMarked, EndMissing}, // nothing is used on partition 0, and its end is there
		"log-17-hp-lto5-no-end-0": {EndMissing, EndMarked},
	} {
		s = &statistics{partitions: 2, pages: pages, page: fixture(t, name).Data}
		if got, err := New(s).EndOfData(); err != nil || !slices.Equal(got, want) {
			t.Errorf("%s: %v, %v, want %v", name, got, err, want)
		}
	}
}

func TestMedium(t *testing.T) {
	ready := Response{}
	for name, want := range map[string]Medium{
		"mode-hp-lto5":           {Density: 0x58, Generation: LTO5},
		"mode-hp-lto5-protected": {Density: 0x46, Generation: LTO4, WriteProtected: true},
	} {
		x := fixture(t, name)
		d := newDrive(t)
		d.ready, d.mode = ready, x.response()
		if got, err := New(d).Medium(); err != nil || got != want {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
		if got := d.sent[1]; !bytes.Equal(got.CDB, x.CDB) || got.In != x.In {
			t.Errorf("%s: sent %+v", name, got)
		}
	}
	if got, err := parseMode([]byte{0, 6, 0, 0x80, 0, 0, 0, 0}); err != nil || got != (Medium{WriteProtected: true}) {
		t.Errorf("without a block descriptor: %+v, %v", got, err)
	}

	// The write protection means nothing without a tape, so it is not asked for.
	d := newDrive(t)
	d.ready = checkCondition(2, 0x3A, 0)
	if _, err := New(d).Medium(); !errors.Is(err, ErrNoMedium) || len(d.sent) != 1 {
		t.Errorf("without a tape: %v, %d commands", err, len(d.sent))
	}
}

func TestAttributes(t *testing.T) {
	as, err := replayed(t, "mam-ltfs-lto5").Attributes(0)
	if err != nil {
		t.Fatal(err)
	}
	if len(as) != 34 {
		t.Errorf("%d attributes, want 34", len(as))
	}
	// One of each format.
	for _, want := range []Attribute{
		{ID: AttrLoadCount, ReadOnly: true, Format: FormatBinary, Value: []byte{0, 0, 0, 0, 0, 0, 0, 37}},
		{ID: AttrManufacturer, ReadOnly: true, Format: FormatASCII, Value: []byte("FUJIFILM")},
		{ID: AttrUserLabel, Format: FormatText, Value: append([]byte("Zdjęcia Vol. 1"), make([]byte, 145)...)},
	} {
		if got, ok := as.Find(want.ID); !ok || !reflect.DeepEqual(got, want) {
			t.Errorf("attribute %04Xh = %+v, want %+v", uint16(want.ID), got, want)
		}
	}
	for id, want := range map[AttributeID]uint64{
		AttrRemainingCapacity: 1426101, AttrInitializationCount: 1, AttrMediumLength: 846,
		AttrMediumDensity: 0x58, AttrCleaningCycles: 0, AttrTextEncoding: 0x81,
	} {
		if got := as.Uint(id); got != (Count{want, true}) {
			t.Errorf("attribute %04Xh = %v, want %d", uint16(id), got, want)
		}
	}
	if _, ok := as.Find(0x0999); ok || as.Text(0x0999) != "" || as.Uint(0x0999).Known {
		t.Error("an attribute that is missing must look missing")
	}
}

func TestAttributeText(t *testing.T) {
	text := func(encoding []byte, f Format, value string) string {
		as := Attributes{{ID: AttrUserLabel, Format: f, Value: []byte(value)}}
		if encoding != nil {
			as = append(as, Attribute{ID: AttrTextEncoding, Value: encoding})
		}
		return as.Text(AttrUserLabel)
	}
	for _, tt := range []struct {
		encoding    []byte
		format      Format
		value, want string
	}{
		{[]byte{0x81}, FormatText, "Zdjęcia\x00\x00", "Zdjęcia"},
		{[]byte{0x00}, FormatText, "Photos  ", "Photos"},
		{nil, FormatText, "Zdjęcia", "Zdjęcia"},
		{[]byte{0x02}, FormatText, "Zdj\xeacia", "Zdj\uFFFDcia"}, // ISO 8859-2
		{[]byte{0x81}, FormatText, "Zdj\xeacia", "Zdj\uFFFDcia"}, // not what it claims
		{[]byte{0x81}, FormatText, "a\x1b[2Jb", "a\uFFFD[2Jb"},
		{nil, FormatASCII, "T7\x1b ", "T7\uFFFD"},
	} {
		if got := text(tt.encoding, tt.format, tt.value); got != tt.want {
			t.Errorf("%q with encoding % X = %q, want %q", tt.value, tt.encoding, got, tt.want)
		}
	}
}

func TestCartridge(t *testing.T) {
	known := func(n uint64) Count { return Count{N: n, Known: true} }
	d := newDrive(t)
	d.mam = fixture(t, "mam-ltfs-lto5").Data
	got, err := New(d).Cartridge(0)
	if err != nil {
		t.Fatal(err)
	}
	got.Attributes = nil
	want := Cartridge{
		Kind: KindData, Generation: LTO5, Serial: "TEST0000001", Manufacturer: "FUJIFILM", ManufactureDate: "20190314",
		VolumeName: "Zdjęcia Vol. 1", Barcode: "T00007L5", Application: "IBM LTFS 2.4.5",
		CapacityMiB: known(1426101), RemainingMiB: known(1426101), LoadCount: known(37),
		WrittenMiB: known(5123456), ReadMiB: known(2987654), MemoryFree: known(3026),
		PreviousAlerts: []TapeAlert{20},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}

	d.mam = fixture(t, "mam-new-lto5").Data
	if got, err = New(d).Cartridge(0); err != nil || got.VolumeName != "" || got.Barcode != "" || got.Application != "" || got.Kind != KindData {
		t.Errorf("new tape: %+v, %v", got, err)
	}

	// An LTO-7 cartridge in M8 format, and WORM.
	m8 := newCartridge(Attributes{
		{ID: AttrFormattedDensity, Value: []byte{0x5D}}, {ID: AttrMediumDensity, Value: []byte{0x5C}},
		{ID: AttrMediumType, Value: []byte{0x80}},
	})
	if m8.Generation != LTOM8 || m8.Kind != KindWORM {
		t.Errorf("M8 and WORM: %+v", m8)
	}
	if c := newCartridge(nil); c.Kind != KindUnknown || c.Generation != "" || c.CapacityMiB.Known {
		t.Errorf("without attributes: %+v", c)
	}
}

func TestCartridgePresence(t *testing.T) {
	// A cleaning cartridge is never ready, but its chip can be read.
	d := newDrive(t)
	d.ready = fixture(t, "sense-cleaning").response()
	d.mam = fixture(t, "mam-cleaning").Data
	c, err := New(d).Cartridge(0)
	if err != nil || c.Kind != KindCleaning || c.Serial != "TEST0000003" || c.Attributes.Uint(AttrCleaningCycles).N != 50 {
		t.Errorf("cleaning cartridge: %+v, %v", c, err)
	}
	d.mam = nil
	if c, err = New(d).Cartridge(0); err == nil || c.Kind != KindCleaning {
		t.Errorf("cleaning cartridge with an unreadable chip: %+v, %v", c, err)
	}

	// The chip can be accessed although the tape is not threaded.
	d = newDrive(t)
	d.ready = checkCondition(2, 0x3A, 4)
	if _, err := New(d).Cartridge(0); err != nil {
		t.Errorf("tape not threaded: %v", err)
	}

	// An IBM drive would return the chip of the previous tape here.
	for _, tt := range []struct {
		ready Response
		want  error
	}{
		{checkCondition(2, 0x3A, 0), ErrNoMedium},
		{checkCondition(2, 0x04, 1), ErrBecomingReady},
		{checkCondition(6, 0x28, 0), ErrMediumChanged},
	} {
		d := newDrive(t)
		d.ready = tt.ready
		if c, err := New(d).Cartridge(0); !errors.Is(err, tt.want) || c.Serial != "" || len(d.sent) != 1 {
			t.Errorf("%v: %+v, %v, %d commands", tt.want, c, err, len(d.sent))
		}
	}
}

// TestCalibrating has page 11h as the table 245 of [IBM] describes it. No drive was recorded
// yet (tapeshelf-ebk.9).
func TestCalibrating(t *testing.T) {
	page := func(value ...byte) Response {
		b := append([]byte{0, 0, 3, byte(len(value))}, value...)
		return Response{Data: append([]byte{0x11, 0, 0, byte(len(b))}, b...)}
	}
	for _, tt := range []struct {
		name string
		page Response
		want bool
		err  error
	}{
		{"calibrating", page(0x21, 0, 0x0B, 0), true, nil},
		{"loading", page(0x21, 0, 0x02, 0), false, nil},
		{"the drive starts", page(0x20, 0, 0x0B, 0), false, nil},
		{"too short", page(0x21, 0), false, ErrMalformed},
		{"a drive without the page", checkCondition(5, 0x24, 0), false, ErrIllegalRequest},
	} {
		a := &answer{Response: tt.page}
		if got, err := New(a).Calibrating(); got != tt.want || !errors.Is(err, tt.err) {
			t.Errorf("%s: %t, %v", tt.name, got, err)
		}
		if len(a.sent) != 1 || a.sent[0].CDB[0] != 0x4D || a.sent[0].CDB[2]&0x3F != 0x11 {
			t.Errorf("%s: sent %+v, want one LOG SENSE for page 11h", tt.name, a.sent)
		}
	}
}

// Every way to damage an answer must give an error and not a wrong value.
func TestDamagedAnswers(t *testing.T) {
	for _, name := range []string{"mam-ltfs-lto5", "log-2e-flags", "log-12-flags", "log-14-hp-lto5", "serial-hp-lto5", "mode-hp-lto5"} {
		x := fixture(t, name)
		parse := parserFor(t, x)
		for n := range len(x.Data) {
			if err := parse(x.Data[:n]); !errors.Is(err, ErrMalformed) {
				t.Fatalf("%s cut to %d of %d bytes: %v", name, n, len(x.Data), err)
			}
		}
		// Adapters that do not report a residual return the whole buffer.
		if err := parse(append(slices.Clone(x.Data), make([]byte, 500)...)); err != nil {
			t.Errorf("%s with trailing zeros: %v", name, err)
		}
	}
	for name, err := range map[string]error{
		"inquiry cut":            second(parseInquiry(fixture(t, "inquiry-hp-lto5").Data[:35])),
		"inquiry declared short": second(parseInquiry(make([]byte, 96))),
		"another inquiry page":   second(parseSerial([]byte{1, 0x83, 0, 0})),
		"another log page":       second(parseLogPage(0x12, []byte{0x2E, 0, 0, 0})),
		"log parameter too long": second(parseLogPage(0x12, []byte{0x12, 0, 0, 5, 0, 0, 0x40, 2, 1})),
		"attribute too long":     second(parseAttributes([]byte{0, 0, 0, 6, 0, 0, 0, 0xFF, 0xFF, 1})),
		"huge attribute list":    second(parseAttributes([]byte{0xFF, 0xFF, 0xFF, 0xFF, 0})),
		"mode header empty":      second(parseMode(make([]byte, 64))),
		"alert bitmap short":     second(New(&answer{Response: Response{Data: []byte{0x12, 0, 0, 5, 0, 0, 0, 1, 0xFF}}}).TapeAlerts()),
		"no alert flags":         second(New(&answer{Response: Response{Data: []byte{0x2E, 0, 0, 0}}}).TapeAlertsAndClear()),
		"no cleaning parameter":  second(New(&answer{Response: Response{Data: []byte{0x0C, 0, 0, 0}}}).CleaningRequired()),
	} {
		if !errors.Is(err, ErrMalformed) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func second[T any](_ T, err error) error { return err }

func parserFor(t testing.TB, x Exchange) func([]byte) error {
	switch x.CDB[0] {
	case opInquiry:
		return func(b []byte) error { return second(parseSerial(b)) }
	case opLogSense:
		return func(b []byte) error { return second(parseLogPage(x.CDB[2]&0x3F, b)) }
	case opModeSense10:
		return func(b []byte) error { return second(parseMode(b)) }
	case opReadAttribute:
		return func(b []byte) error { return second(parseAttributes(b)) }
	}
	t.Fatalf("no parser for %s", x.Command)
	return nil
}

func FuzzParsers(f *testing.F) {
	for _, name := range []string{
		"inquiry-hp-lto5", "serial-hp-lto5", "log-12-flags", "log-2e-flags", "log-17-hpe-lto9", "mode-hp-lto5", "mam-ltfs-lto5",
	} {
		x := fixture(f, name)
		f.Add([]byte(x.CDB), []byte(x.Data))
	}
	f.Add([]byte{0x70}, []byte{0x70, 0, 2, 0, 0, 0, 0, 0x10, 0, 0, 0, 0, 0x30, 3})
	f.Add([]byte{0x72}, []byte{0x72, 2, 0x30, 3})
	f.Fuzz(func(t *testing.T, cdb, b []byte) {
		before := slices.Clone(b)
		parseInquiry(b)
		parseSerial(b)
		parseMode(b)
		parseSense(b)
		if len(b) > 0 {
			if params, err := parseLogPage(b[0]&0x3F, b); err == nil {
				parseStatistics(params)
				parseEnds(params, 2)
			}
		}
		if as, err := parseAttributes(b); err == nil {
			newCartridge(as)
			// Reading and encoding are the reverse of each other.
			if n := 4 + int(binary.BigEndian.Uint32(b)); !slices.ContainsFunc(as, func(a Attribute) bool { return a.ReadOnly }) {
				again, err := parseAttributes(parameterList(as))
				if err != nil || !reflect.DeepEqual(again, as) {
					t.Errorf("% X does not survive encoding", b[:n])
				}
			}
		}
		if !bytes.Equal(b, before) {
			t.Error("a parser changed its input")
		}
		x := Redact(Exchange{CDB: cdb, Data: b, Out: b, Sense: b})
		if len(x.Data) != len(b) || !bytes.Equal(b, before) {
			t.Error("Redact must keep the length and not touch the original")
		}
		if !reflect.DeepEqual(Redact(x), x) {
			t.Error("Redact finds something in its own result")
		}
	})
}

// checkCondition is an answer with fixed sense data as the sg driver passes it.
func checkCondition(key, asc, ascq byte) Response {
	sense := make([]byte, 24)
	sense[0], sense[2], sense[7], sense[12], sense[13] = 0x70, key, 0x10, asc, ascq
	return Response{Status: 2, Driver: 8, Sense: sense}
}

func TestErrors(t *testing.T) {
	deferred := checkCondition(3, 0x0C, 0)
	deferred.Sense[0] = 0xF1 // deferred, with the valid bit
	deferredRecovered := checkCondition(1, 0, 0)
	deferredRecovered.Sense[0] = 0x71
	descriptor := func(b ...byte) Response { return Response{Status: 2, Driver: 8, Sense: b} }

	tests := []struct {
		name string
		r    Response
		want error
		also error
		text string
	}{
		{"good", Response{}, nil, nil, ""},
		{"good with sense", Response{Driver: 8}, nil, nil, ""},
		{"recovered", checkCondition(1, 0x5D, 0), nil, nil, ""},
		{"operation in progress", checkCondition(0, 0, 0x16), ErrMoving, nil, "sense 0/0016h"},
		{"erasing", checkCondition(0, 0, 0x18), ErrMoving, nil, ""},
		{"rewinding", checkCondition(0, 0, 0x1A), ErrMoving, nil, ""},
		// From a recording of an HP LTO-5 drive: TEST UNIT READY, with the progress in the last bytes.
		{"locating", descriptor(0x70, 0, 0, 0, 0, 0, 0, 0x10, 0, 0, 0, 0, 0, 0x19, 0, 0x80, 0x19, 0xFD, 0, 0, 0, 0, 0, 0), ErrMoving, nil, "sense 0/0019h"},
		{"no sense", checkCondition(0, 0, 0), nil, nil, ""},
		{"no tape", checkCondition(2, 0x3A, 0), ErrNoMedium, ErrNotReady, "sense 2/3A00h"},
		{"loading", checkCondition(2, 0x04, 1), ErrBecomingReady, ErrNotReady, ""},
		{"starting", checkCondition(2, 0x3E, 0), ErrBecomingReady, ErrNotReady, "sense 2/3E00h"},
		{"a unit that has failed", checkCondition(2, 0x3E, 1), ErrNotReady, nil, ""},
		{"not loaded", checkCondition(2, 0x04, 2), ErrNotLoaded, ErrNotReady, ""},
		{"unloading", checkCondition(2, 0x04, 0), ErrNotReady, nil, ""},
		{"another kind of cartridge", checkCondition(2, 0x30, 0), ErrIncompatible, nil, "2/3000h"},
		{"another format", checkCondition(3, 0x30, 2), ErrIncompatible, nil, ""},
		{"cleaning cartridge", fixture(t, "sense-cleaning").response(), ErrCleaningCartridge, ErrNotReady, ""},
		{"tape changed", checkCondition(6, 0x28, 0), ErrMediumChanged, ErrUnitAttention, "sense 6/2800h"},
		{"reset", checkCondition(6, 0x29, 1), ErrReset, ErrUnitAttention, ""},
		{"other attention", checkCondition(6, 0x2A, 1), ErrUnitAttention, nil, ""},
		{"medium", checkCondition(3, 0x11, 0), ErrMedium, nil, ""},
		{"chip unreadable", checkCondition(3, 0x11, 0x12), ErrCartridgeMemory, nil, ""},
		{"chip not accessible", checkCondition(3, 0x04, 0x10), ErrCartridgeMemory, nil, ""},
		{"chip full", checkCondition(5, 0x55, 6), ErrCartridgeMemory, nil, ""},
		{"hardware", checkCondition(4, 0x44, 0), ErrHardware, nil, ""},
		{"unsupported", checkCondition(5, 0x24, 0), ErrIllegalRequest, nil, ""},
		{"write-protected", checkCondition(7, 0x27, 0), ErrWriteProtected, nil, ""},
		{"aborted", checkCondition(0xB, 0, 0), ErrFailed, nil, ""},
		{"deferred", deferred, ErrDeferred, nil, "deferred 3/0C00h"},
		{"deferred and recovered", deferredRecovered, ErrDeferred, nil, ""},
		{"descriptor format", descriptor(0x72, 2, 0x3A, 0, 0, 0, 0, 0), ErrNoMedium, nil, "2/3A00h"},
		{"descriptor, deferred", descriptor(0x73, 3, 0x0C, 0, 0, 0, 0, 0), ErrDeferred, nil, ""},
		{"descriptor, key only", descriptor(0x72, 4), ErrHardware, nil, ""},
		{"fixed, key only", descriptor(0x70, 0, 6), ErrUnitAttention, nil, ""},
		// Byte 7 says that bytes 12 and 13 are not valid.
		{"fixed, short", descriptor(0x70, 0, 2, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0x3A, 0), ErrNotReady, nil, "2/0000h"},
		{"no sense data", Response{Status: 2}, ErrFailed, nil, "CHECK CONDITION"},
		{"unknown sense", descriptor(0x7F, 0, 2, 0), ErrFailed, nil, ""},
		{"sense wins over host status", func() Response { r := checkCondition(2, 0x3A, 0); r.Host = 0x10; return r }(), ErrNoMedium, nil, ""},
		{"busy", Response{Status: 0x08}, ErrBusy, nil, ""},
		{"queue full", Response{Status: 0x28}, ErrBusy, nil, ""},
		{"reserved", Response{Status: 0x18}, ErrReserved, nil, ""},
		{"aborted by another", Response{Status: 0x40}, ErrFailed, nil, ""},
		{"odd status", Response{Status: 0x30}, ErrFailed, nil, "30h"},
		{"host: gone", Response{Host: 1}, ErrNoDevice, nil, ""},
		{"host: timeout", Response{Host: 3}, ErrTimeout, nil, ""},
		{"host: reserved", Response{Host: 0x11}, ErrReserved, nil, ""},
		{"host: other", Response{Host: 7}, ErrTransport, nil, "host status 07h"},
		{"driver: timeout", Response{Driver: 6}, ErrTimeout, nil, ""},
		{"driver: other", Response{Driver: 0x25}, ErrTransport, nil, "driver status 05h"},
	}
	for _, tt := range tests {
		err := New(&answer{Response: tt.r}).TestUnitReady()
		if tt.want == nil {
			if err != nil {
				t.Errorf("%s: %v", tt.name, err)
			}
			continue
		}
		var e *Error
		if !errors.As(err, &e) || e.Kind != tt.want || !errors.Is(err, tt.want) {
			t.Errorf("%s: %v, want kind %q", tt.name, err, tt.want)
			continue
		}
		if tt.also != nil && !errors.Is(err, tt.also) {
			t.Errorf("%s: must also match %q", tt.name, tt.also)
		}
		if !strings.HasPrefix(err.Error(), "TEST UNIT READY: ") || !strings.Contains(err.Error(), tt.text) {
			t.Errorf("%s: message %q, want %q in it", tt.name, err, tt.text)
		}
	}

	cause := errors.New("cable on fire")
	if err := New(&answer{err: cause}).TestUnitReady(); !errors.Is(err, ErrTransport) || !errors.Is(err, cause) {
		t.Errorf("error of the transport: %v", err)
	}
	d := New(&answer{})
	for range 2 {
		if err := d.Close(); err != nil {
			t.Errorf("Close must work twice: %v", err)
		}
	}
	if err := d.TestUnitReady(); !errors.Is(err, ErrNoDevice) {
		t.Errorf("after Close: %v", err)
	}
}
