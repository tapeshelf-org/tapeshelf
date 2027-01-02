package scsi

import (
	"bytes"
	"encoding/binary"
	"fmt"
)

// LogParameter is one value of a log page. What it means depends on the page
// and the maker of the drive.
type LogParameter struct {
	Code  uint16
	Value []byte
}

// Uint returns the value as an unsigned big-endian number.
func (p LogParameter) Uint() Count { return number(p.Value) }

// Count is a number that the drive may not have reported.
type Count struct {
	N     uint64
	Known bool
}

func (c Count) String() string {
	if !c.Known {
		return "unknown"
	}
	return fmt.Sprint(c.N)
}

// number reads 1 to 8 bytes. Lengths differ between drives for the same value,
// so it takes the length that the drive declares.
func number(b []byte) Count {
	if len(b) == 0 || len(b) > 8 {
		return Count{}
	}
	var full [8]byte
	copy(full[8-len(b):], b)
	return Count{N: binary.BigEndian.Uint64(full[:]), Known: true}
}

const (
	pageSupported         = 0x00
	pageReadErrors        = 0x03
	pageSequentialAccess  = 0x0C
	pageTemperature       = 0x0D
	pageDeviceStatus      = 0x11
	pageTapeAlertResponse = 0x12
	pageDeviceStatistics  = 0x14
	pageVolumeStatistics  = 0x17
	pageTapeAlert         = 0x2E

	logLength = 16 << 10
)

// LogPage reads the cumulative values of a log page, for counters that differ
// between makers. Page 2Eh is refused; use TapeAlertsAndClear for it.
func (d *Device) LogPage(page byte) ([]LogParameter, error) {
	if page == pageTapeAlert {
		return nil, &Error{Op: "LOG SENSE", Kind: ErrIllegalRequest, Detail: "reading page 2Eh clears the TapeAlert flags"}
	}
	return d.logPage(page)
}

func (d *Device) logPage(page byte) ([]LogParameter, error) {
	b, err := d.do(Request{CDB: logSenseCDB(page, logLength), In: logLength})
	if err != nil {
		return nil, err
	}
	return parseLogPage(page, b)
}

// LogPages returns the codes of the log pages that the drive has. A page that it lacks must not
// be read through a mounted LTFS, which would report an error and, with an IBM drive, make the
// drive write a dump (_take_dump in sg_tape.c).
func (d *Device) LogPages() ([]byte, error) {
	b, err := d.do(Request{CDB: logSenseCDB(pageSupported, logLength), In: logLength})
	if err != nil {
		return nil, err
	}
	if len(b) < 4 || b[0]&0x3F != pageSupported || int(binary.BigEndian.Uint16(b[2:])) > len(b)-4 {
		return nil, malformed("LOG SENSE page 00h", "no list of log pages")
	}
	return bytes.Clone(b[4 : 4+int(binary.BigEndian.Uint16(b[2:]))]), nil
}

// Temperature is what a drive says about its temperature, in degrees Celsius.
type Temperature struct {
	Now Count
	// Limit is up to where the drive may work all the time, as its maker says.
	Limit Count
}

// Temperature reads log page 0Dh. It works without a tape.
func (d *Device) Temperature() (Temperature, error) {
	params, err := d.logPage(pageTemperature)
	if err != nil {
		return Temperature{}, err
	}
	// The value is the second byte of two. FFh means that the drive does not say it (SPC-4,
	// "Temperature log page").
	degrees := func(p LogParameter) Count {
		if len(p.Value) != 2 || p.Value[1] == 0xFF {
			return Count{}
		}
		return number(p.Value[1:])
	}
	var t Temperature
	for _, p := range params {
		switch p.Code {
		case 0x0000:
			t.Now = degrees(p)
		case 0x0001: // the reference temperature
			t.Limit = degrees(p)
		}
	}
	return t, nil
}

// logSenseCDB asks for the current cumulative values (page control 01b), from
// the first parameter on, and saves nothing ([HP5] p. 64, [IBM] table 54).
func logSenseCDB(page byte, length uint16) []byte {
	return []byte{opLogSense, 0, 0x40 | page&0x3F, 0, 0, 0, 0, byte(length >> 8), byte(length), 0}
}

// parseLogPage splits a page into its parameters ([HP5] p. 65).
func parseLogPage(page byte, b []byte) ([]LogParameter, error) {
	op := fmt.Sprintf("LOG SENSE page %02Xh", page)
	if len(b) < 4 {
		return nil, malformed(op, "%d bytes, want at least 4", len(b))
	}
	// Bit 7 (DS) and bit 6 (SPF, the page has a subpage) are not part of the code.
	if got := b[0] & 0x3F; got != page {
		return nil, malformed(op, "the drive returned page %02Xh", got)
	}
	n := int(binary.BigEndian.Uint16(b[2:]))
	if n > len(b)-4 {
		return nil, malformed(op, "%d bytes announced, %d received", n, len(b)-4)
	}
	var params []LogParameter
	for rest := b[4 : 4+n]; len(rest) > 0; {
		// Code (2), control byte (1), length (1), value.
		if len(rest) < 4 || len(rest) < 4+int(rest[3]) {
			return nil, malformed(op, "the last parameter is cut off")
		}
		end := 4 + int(rest[3])
		params = append(params, LogParameter{Code: binary.BigEndian.Uint16(rest), Value: rest[4:end:end]})
		rest = rest[end:]
	}
	return params, nil
}

// Statistics says how much the drive has worked in its life.
type Statistics struct {
	Loads             Count
	Cleanings         Count
	PowerOnHours      Count
	MotionHours       Count // the time that tape moved
	MetersOfTape      Count
	HoursSinceCleaned Count // motion hours since the last successful cleaning
}

// Statistics reads log page 14h. It works without a tape.
func (d *Device) Statistics() (Statistics, error) {
	params, err := d.logPage(pageDeviceStatistics)
	if err != nil {
		return Statistics{}, err
	}
	return parseStatistics(params), nil
}

func parseStatistics(params []LogParameter) Statistics {
	var s Statistics
	for _, p := range params {
		// [HP5] p. 79 and 80, [IBM] page 14h.
		switch p.Code {
		case 0x0000:
			s.Loads = p.Uint()
		case 0x0001:
			s.Cleanings = p.Uint()
		case 0x0002:
			s.PowerOnHours = p.Uint()
		case 0x0003:
			s.MotionHours = p.Uint()
		case 0x0004:
			s.MetersOfTape = p.Uint()
		case 0x0008:
			s.HoursSinceCleaned = p.Uint()
		}
	}
	return s
}

// CorrectedReads reads from log page 03h how many read errors the drive has corrected on
// the tape that is in it. The counter begins again with every load ([HP5] p. 68, [IBM]
// table 229). [HP5] counts blocks that needed another attempt, [IBM] those that needed
// the second level of the error correction, so the numbers of two makers do not compare.
//
// The other interesting counter, 0006h, is not used: for [HP5] it has what could not be
// read at all, which the reader gets as an error, but for [IBM] what could.
func (d *Device) CorrectedReads() (Count, error) {
	params, err := d.logPage(pageReadErrors)
	if err != nil {
		return Count{}, err
	}
	for _, p := range params {
		if p.Code == 0x0003 {
			return p.Uint(), nil
		}
	}
	return Count{}, nil
}

// End is what a drive says about the end of the data on a partition, the mark that it writes
// behind the last block.
type End int

const (
	EndUnknown End = iota // the drive does not say it
	EndMarked
	EndMissing
)

func (e End) String() string {
	switch e {
	case EndUnknown:
		return "unknown"
	case EndMarked:
		return "marked"
	case EndMissing:
		return "missing"
	}
	return fmt.Sprintf("End(%d)", int(e))
}

// EndOfData says for each partition of the tape whether its end of data is there, from log page 17h. It
// writes nothing. That it does not move the tape either, and that the answer is right after a power cut
// during a write, was measured only with an HP LTO-5 drive.
//
// Call it after a command that has moved the tape, as LTFS does, which has read the labels before. A tape
// must be ready. Every end is EndUnknown if the drive does not have the page or the parameter.
func (d *Device) EndOfData() ([]End, error) {
	partitions, err := d.Partitions()
	if err != nil {
		return nil, err
	}
	pages, err := d.LogPages()
	if err != nil {
		return nil, err
	}
	if !bytes.Contains(pages, []byte{pageVolumeStatistics}) {
		return make([]End, partitions), nil
	}
	params, err := d.logPage(pageVolumeStatistics)
	if err != nil {
		return nil, err
	}
	return parseEnds(params, partitions), nil
}

// parseEnds reads the parameter 0203h, the approximate used native capacity of each partition, from its
// beginning to the end of the data ([IBM] table 274, [HP6] p. 83; [HP5] does not have the page, but an HP LTO-5
// drive sends it like this). [IBM] says only that FFFFFFFFh stands for an unknown capacity. That the end is missing then is what
// sg_get_eod_status of [LTFS] makes of it.
//
// It differs from [LTFS] where that takes an end for good without a number for it: a partition that the
// parameter does not name, and a page that the drive calls invalid.
func parseEnds(params []LogParameter, partitions int) []End {
	const (
		pageValid    = 0x0000 // zero if the other values mean nothing ([IBM] 6.4.14)
		usedCapacity = 0x0203
		missing      = 0xFFFFFFFF
	)
	ends := make([]End, partitions)
	valid := true
	for _, p := range params {
		if p.Code == pageValid {
			n := p.Uint()
			valid = !n.Known || n.N != 0
		}
	}
	for _, p := range params {
		if p.Code != usedCapacity {
			continue
		}
		// Each descriptor has the number of bytes that follow, a reserved byte, the number of the
		// partition (2), and the capacity (4) ([IBM] table 278).
		for rest := p.Value; len(rest) > 0 && len(rest) > int(rest[0]); rest = rest[1+int(rest[0]):] {
			if rest[0] != 7 {
				continue
			}
			partition := int(binary.BigEndian.Uint16(rest[2:]))
			switch used := binary.BigEndian.Uint32(rest[4:]); {
			case partition >= partitions:
				// Some drives may name a partition that the tape does not have.
			case used == missing:
				ends[partition] = EndMissing
			case valid:
				ends[partition] = EndMarked
			}
		}
	}
	return ends
}

// CleaningRequired reads from log page 0Ch whether the drive wants to be
// cleaned.
func (d *Device) CleaningRequired() (bool, error) {
	params, err := d.logPage(pageSequentialAccess)
	if err != nil {
		return false, err
	}
	for _, p := range params {
		if p.Code == 0x0100 { // [HP5] and [IBM] page 0Ch: not zero if required
			if v := p.Uint(); v.Known {
				return v.N != 0, nil
			}
		}
	}
	return false, malformed("LOG SENSE page 0Ch", "no parameter 0100h (cleaning required)")
}

// Calibrating reports whether the drive is measuring a new LTO-9 tape at this moment, which
// the makers call media optimization. It reads log page 11h, which changes nothing, works
// before the tape is ready, and is not allowed to take longer than a minute ([IBM] 5.2.9 and
// annex on timeouts). A drive without the page returns ErrIllegalRequest.
//
// Until it is done, the drive answers everything that needs the tape with 2/0401h, which is
// ErrBecomingReady and says nothing about the reason ([IBM] 4.1 and E.3, and "Behavior During
// LTO9 Tape Calibration" in the Oracle SL4000 SCSI Reference Guide).
func (d *Device) Calibrating() (bool, error) {
	params, err := d.logPage(pageDeviceStatus)
	if err != nil {
		return false, err
	}
	return parseCalibrating(params)
}

func parseCalibrating(params []LogParameter) (bool, error) {
	const (
		veryHighFrequency = 0x0000 // the VHF data descriptor, [IBM] table 245
		initialized       = 0x01   // DINIT in its first byte: the rest is valid
		calibratingMedium = 0x0B   // DT DEVICE ACTIVITY, its third byte
	)
	for _, p := range params {
		if p.Code == veryHighFrequency && len(p.Value) >= 4 {
			return p.Value[0]&initialized != 0 && p.Value[2] == calibratingMedium, nil
		}
	}
	return false, malformed("LOG SENSE page 11h", "no parameter 0000h (VHF data)")
}
