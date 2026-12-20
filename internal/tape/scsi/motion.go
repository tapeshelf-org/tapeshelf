package scsi

import (
	"encoding/binary"
	"time"
)

// Limits of the commands that move the tape. They are longer than the longest ones that
// [LTFS] gives to a drive of any generation (the tables timeout_lto5 to timeout_lto10_hh in
// ibm_tape.c): 3,940 s for LOCATE on LTO-10, 2,340 s for READ from LTO-7 on, and 1,020 s for
// LOAD UNLOAD on LTO-5 and LTO-6. A limit that is too long only delays the news of a broken
// drive, and one that is too short makes Linux reset a healthy one. They are not measured:
// the first run on a real drive has to show that they are enough (tapeshelf-7yd.6).
//
// Calibrating a new LTO-9 tape takes longer than any of them. Load does not wait for it, and
// no command that needs the tape is sent before the drive is ready.
const (
	moveTimeout = 70 * time.Minute // LOCATE, READ
	loadTimeout = 20 * time.Minute // LOAD UNLOAD
)

// MaxBlock is the most that ReadBlock can ask for.
const MaxBlock = 1 << 20

// Locate moves the tape to a block of a partition. ReadBlock reads that block
// next. On a tape with one partition, partition 1 is an ErrIllegalRequest.
func (d *Device) Locate(partition uint8, block uint64) error {
	// LOCATE(16) as in sg_locate of [LTFS]. The CP bit makes the drive change the
	// partition.
	cdb := make([]byte, 16)
	cdb[0], cdb[1], cdb[3] = opLocate16, 0x02, partition
	binary.BigEndian.PutUint64(cdb[4:], block)
	_, err := d.do(Request{CDB: cdb, Timeout: moveTimeout})
	return err
}

// ReadBlock reads the next block, or its first limit bytes. It fails with
// ErrFilemark when a file mark is there instead, and the tape is behind it then.
// It fails with ErrEndOfData only when the drive says that nothing was written
// here; any other failure leaves open what is on the tape.
func (d *Device) ReadBlock(limit int) ([]byte, error) {
	limit = min(limit, MaxBlock)
	// READ(6) as in _cdb_read of [LTFS]: one block of any length. The SILI bit
	// accepts a shorter one than asked for.
	cdb := []byte{opRead6, 0x02, byte(limit >> 16), byte(limit >> 8), byte(limit), 0}
	return d.do(Request{CDB: cdb, In: limit, Timeout: moveTimeout})
}

// Partitions returns how many partitions the tape has, from the medium partition
// page. A tape must be ready.
func (d *Device) Partitions() (int, error) {
	const length = 64
	cdb := modeSenseCDB(length)
	cdb[2] = pageMediumPartition
	b, err := d.do(Request{CDB: cdb, In: length})
	if err != nil {
		return 0, err
	}
	return parsePartitions(b)
}

// parsePartitions reads the mode page 11h, with the layout that tape_format in
// [LTFS] libltfs/tape.c relies on: the header, the block descriptor, the page.
func parsePartitions(b []byte) (int, error) {
	const op = "MODE SENSE page 11h"
	if len(b) < 8 {
		return 0, malformed(op, "%d bytes, want at least 8", len(b))
	}
	start := 8 + int(binary.BigEndian.Uint16(b[6:]))
	if len(b) < start+4 {
		return 0, malformed(op, "the page is cut off")
	}
	page := b[start:]
	if code := page[0] & 0x3F; code != pageMediumPartition {
		return 0, malformed(op, "the drive returned page %02Xh", code)
	}
	// Byte 3 counts the partitions besides the first one.
	return int(page[3]) + 1, nil
}

const pageMediumPartition = 0x11

// Load pulls in a tape that was ejected and not taken out. It returns at once, and
// TestUnitReady tells when the tape is ready. A loaded tape stays loaded.
func (d *Device) Load() error {
	// LOAD UNLOAD as in _cdb_load_unload of [LTFS], but with the Immed bit (SSC).
	_, err := d.do(Request{CDB: []byte{opLoadUnload, 0x01, 0, 0, 0x01, 0}, Timeout: loadTimeout})
	return err
}

// Unload writes what the drive still has in its buffer, rewinds the tape and
// ejects it. It returns when the tape is out.
func (d *Device) Unload() error {
	_, err := d.do(Request{CDB: []byte{opLoadUnload, 0, 0, 0, 0, 0}, Timeout: loadTimeout})
	return err
}

// AllowRemoval unlocks the eject button, which LTFS locks while it runs. An LTFS
// that was killed leaves it locked.
func (d *Device) AllowRemoval() error {
	_, err := d.do(Request{CDB: []byte{opPreventAllow, 0, 0, 0, 0, 0}})
	return err
}
