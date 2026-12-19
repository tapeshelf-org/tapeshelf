package scsi

import (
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
	pageSequentialAccess  = 0x0C
	pageTapeAlertResponse = 0x12
	pageDeviceStatistics  = 0x14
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
