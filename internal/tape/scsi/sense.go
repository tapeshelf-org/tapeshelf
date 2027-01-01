package scsi

import "fmt"

// Sense is the reason that a drive gives for a CHECK CONDITION.
type Sense struct {
	Key       byte // sense key, 0 to 15
	ASC, ASCQ byte // additional sense code and its qualifier
	Deferred  bool // about an earlier command, not this one
	Filemark  bool // READ met a file mark instead of a block
}

func (s Sense) String() string {
	deferred := ""
	if s.Deferred {
		deferred = "deferred "
	}
	return fmt.Sprintf("%s%X/%02X%02Xh", deferred, s.Key, s.ASC, s.ASCQ)
}

// Sense keys ([HP5] p. 213).
const (
	keyNoSense        = 0x0
	keyRecovered      = 0x1
	keyNotReady       = 0x2
	keyMedium         = 0x3
	keyHardware       = 0x4
	keyIllegalRequest = 0x5
	keyUnitAttention  = 0x6
	keyDataProtect    = 0x7
	keyBlankCheck     = 0x8
	keyAborted        = 0xB
)

// parseSense reads fixed (70h, 71h) and descriptor (72h, 73h) sense data
// ([HP5] p. 205 to 209). Codes that were cut off are zero. It returns false if
// not even the sense key is in it.
func parseSense(b []byte) (Sense, bool) {
	if len(b) == 0 {
		return Sense{}, false
	}
	var s Sense
	switch code := b[0] & 0x7F; code {
	case 0x70, 0x71:
		if len(b) < 3 {
			return Sense{}, false
		}
		s.Deferred = code == 0x71
		s.Key = b[2] & 0x0F
		s.Filemark = b[2]&0x80 != 0
		// Byte 7 counts the bytes after it.
		if len(b) >= 14 && b[7] >= 6 {
			s.ASC, s.ASCQ = b[12], b[13]
		}
	case 0x72, 0x73:
		if len(b) < 2 {
			return Sense{}, false
		}
		s.Deferred = code == 0x73
		s.Key = b[1] & 0x0F
		if len(b) >= 4 {
			s.ASC, s.ASCQ = b[2], b[3]
		}
		s.Filemark = descriptorFilemark(b)
	default:
		return Sense{}, false
	}
	return s, true
}

// descriptorFilemark looks for the stream commands descriptor (type 04h, SPC-4)
// behind the eight bytes of the header.
func descriptorFilemark(b []byte) bool {
	for i := 8; i+3 < len(b); i += 2 + int(b[i+1]) {
		if b[i] == 0x04 {
			return b[i+3]&0x80 != 0
		}
	}
	return false
}

// kind maps sense data to one of the Err variables, or to nil if the command
// was carried out. The codes are from [HP5] p. 213 to 220 and [IBM] annex B.
func (s Sense) kind() error {
	// The current command was not executed, whatever the key says.
	if s.Deferred {
		return ErrDeferred
	}
	code := uint16(s.ASC)<<8 | uint16(s.ASCQ)
	switch code {
	case 0x0410, // auxiliary memory not accessible
		0x1112, // auxiliary memory read error
		0x0C0B, // auxiliary memory write error (SPC-4; not in [HP5])
		0x5506, // auxiliary memory out of space
		0x5509: // MAM not accessible (SPC-4; not in [HP5])
		return ErrCartridgeMemory
	case 0x3003: // cleaning cartridge installed
		return ErrCleaningCartridge
	}
	if s.Filemark {
		return ErrFilemark
	}
	switch s.Key {
	case keyNoSense:
		switch code {
		// An operation, an erasure, a locate or a rewind is in progress (SPC-4). A recording of an
		// HP LTO-5 drive has 0019h as the answer to TEST UNIT READY.
		case 0x0016, 0x0018, 0x0019, 0x001A:
			return ErrMoving
		}
		return nil
	case keyRecovered:
		return nil
	case keyBlankCheck:
		// Nothing but "end-of-data detected" proves that nothing was written. 1401h
		// and 1403h say that something expected was not found.
		if code == 0x0005 {
			return ErrEndOfData
		}
		return ErrMedium
	case keyNotReady, keyMedium:
		// Incompatible medium installed, and cannot read medium, incompatible format: [IBM]
		// table B.4. A tape of another generation gets this answer.
		if code == 0x3000 || code == 0x3002 {
			return ErrIncompatible
		}
		if s.Key == keyMedium {
			return ErrMedium
		}
		switch {
		case s.ASC == 0x3A:
			return ErrNoMedium
		case code == 0x0401:
			// Also for the two hours in which a drive calibrates a new LTO-9 tape: no sense
			// code of its own says that. See Device.Calibrating.
			return ErrBecomingReady
		case code == 0x3E00:
			// Logical unit has not self-configured yet. An HP LTO-5 drive answers this for about two
			// minutes after it was switched on with a tape inside. Then it is ready.
			return ErrBecomingReady
		case code == 0x0402: // initializing command required
			return ErrNotLoaded
		}
		return ErrNotReady
	case keyHardware:
		return ErrHardware
	case keyIllegalRequest:
		return ErrIllegalRequest
	case keyUnitAttention:
		switch s.ASC {
		case 0x28:
			return ErrMediumChanged
		case 0x29:
			return ErrReset
		}
		return ErrUnitAttention
	case keyDataProtect:
		if s.ASC == 0x27 {
			return ErrWriteProtected
		}
		return ErrFailed
	case keyAborted:
		return ErrFailed
	}
	return ErrFailed
}
