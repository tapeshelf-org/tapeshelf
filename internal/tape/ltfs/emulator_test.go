package ltfs

import (
	"encoding/binary"
	"maps"
	"slices"
	"sync"
	"syscall"

	"github.com/tapeshelf-org/tapeshelf/internal/tape/scsi"
)

// reel is the tape in an emulated drive.
type reel interface {
	// block returns what is at a block: a record, or the sense key and code with which
	// the drive refuses to read one.
	block(partition, number int) ([]byte, sense)
	// attributes returns the cartridge memory of a partition, each value with the five
	// bytes in front of it that READ ATTRIBUTE has.
	attributes(partition int) map[uint16][]byte
	setAttribute(partition int, id uint16, value []byte)
	protected() bool
	// endless reports whether a partition has no end of data.
	endless(partition int) bool
}

// sense is a sense key and its code. The zero value stands for success.
type sense struct {
	key      byte
	code     uint16
	filemark bool
	deferred bool
}

var (
	endOfData    = sense{key: 8, code: 0x0005}
	filemark     = sense{filemark: true, code: 0x0001}
	mediumChange = sense{key: 6, code: 0x2800}
	resetNews    = sense{key: 6, code: 0x2900}
	lostWrite    = sense{key: 3, code: 0x0C00, deferred: true}
	noTape       = sense{key: 2, code: 0x3A00}
	loading      = sense{key: 2, code: 0x0401}
	starting     = sense{key: 2, code: 0x3E00} // for two minutes after a power cut
	locating     = sense{code: 0x0019}
	notLoaded    = sense{key: 2, code: 0x0402}
	cleaning     = sense{key: 2, code: 0x3003}
	unreadable   = sense{key: 3, code: 0x1100}
	unsupported  = sense{key: 5, code: 0x2000}
)

// emulator is an LTO-5 drive, if product and density say nothing else, that answers the SCSI commands of a Drive. It is a
// scsi.Transport.
type emulator struct {
	mu   sync.Mutex
	reel reel // nil without a tape
	// state is the answer to TEST UNIT READY while it is not zero.
	state sense
	// news are reported once each, instead of carrying out a command.
	news []sense
	// refuse has the answer to every command with this operation code.
	refuse map[byte]sense
	// override has attributes that the chip has in place of its own.
	override map[uint16][]byte
	density  byte
	// partitions is the answer to the question for them, -1 that there is none, and 0
	// that the tape decides.
	partitions int
	// onCommand runs before each command, without the lock.
	onCommand func(cdb []byte)

	partition, position int
	alerts              []int
	powerOn, loads      uint32
	cleanings           uint32
	corrected           uint32 // read errors
	celsius, limit      byte   // of page 0Dh, FFh if the drive does not say it

	serial, product string
	unknown         byte // a log page that the drive does not have
	noHours         bool // the drive does not say how long it was switched on
	calibrating     bool // what the page 11h says

	opened int // how often the device was opened
	open   int // how many have it open now
	// busy is true while LTFS has the device.
	busy bool
	// gone is true while the drive is switched off.
	gone bool
}

func newEmulator(r reel) *emulator {
	return &emulator{reel: r, serial: "HU1", product: "Ultrium 5-SCSI", density: 0x58, powerOn: 100, loads: 7, celsius: 31, limit: 0xFF, refuse: map[byte]sense{}, override: map[uint16][]byte{}}
}

// device is the function of a Drive that opens the device.
func (e *emulator) device(writable bool) (*scsi.Device, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.gone {
		return nil, &scsi.Error{Op: "open", Kind: scsi.ErrNoDevice}
	}
	if e.busy || e.open > 0 { // both open it for themselves alone
		return nil, &scsi.Error{Op: "open", Kind: scsi.ErrBusy, Err: syscall.EBUSY}
	}
	e.opened++
	e.open++
	if writable {
		return scsi.NewWritable(e), nil
	}
	return scsi.New(e), nil
}

func (e *emulator) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.open--
	return nil
}

func (e *emulator) set(change func()) {
	e.mu.Lock()
	defer e.mu.Unlock()
	change()
}

// insert puts a tape in, or takes it out.
func (e *emulator) insert(r reel) {
	e.set(func() {
		e.reel, e.state = r, sense{}
		if r != nil {
			e.news = append(e.news, mediumChange)
			e.loads++
		}
		e.partition, e.position = 0, 0
	})
}

func (e *emulator) Do(r scsi.Request) (scsi.Response, error) {
	e.mu.Lock()
	hook := e.onCommand
	e.mu.Unlock()
	if hook != nil {
		hook(r.CDB)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.gone {
		return scsi.Response{Host: 1}, nil
	}
	data, s := e.answer(r)
	if s != (sense{}) {
		return s.response(), nil
	}
	return scsi.Response{Data: data[:min(len(data), r.In)]}, nil
}

func (s sense) response() scsi.Response {
	b := make([]byte, 18)
	b[0], b[2], b[7] = 0x70, s.key, 10
	if s.deferred {
		b[0] = 0x71
	}
	if s.filemark {
		b[2] |= 0x80
	}
	binary.BigEndian.PutUint16(b[12:], s.code)
	return scsi.Response{Status: 2, Sense: b}
}

func (e *emulator) answer(r scsi.Request) ([]byte, sense) {
	op := r.CDB[0]
	if op != 0x12 && len(e.news) > 0 {
		s := e.news[0]
		e.news = e.news[1:]
		return nil, s
	}
	if s, ok := e.refuse[op]; ok {
		return nil, s
	}
	if op == 0x12 { // INQUIRY
		if r.CDB[2] == 0x80 {
			return serialPage(e.serial), sense{}
		}
		return inquiryData(e.product), sense{}
	}
	ready := e.state
	if e.reel == nil && ready == (sense{}) {
		ready = noTape
	}
	switch op {
	case 0x00: // TEST UNIT READY
		return nil, ready
	case 0x1E: // PREVENT ALLOW MEDIUM REMOVAL
		return nil, sense{}
	case 0x1B: // LOAD UNLOAD
		if e.reel == nil {
			return nil, noTape
		}
		if r.CDB[4]&1 == 0 {
			e.state = noTape
		} else if e.state == noTape || e.state == notLoaded {
			e.state = sense{}
			e.news = append(e.news, mediumChange)
			e.loads++
		}
		e.partition, e.position = 0, 0
		return nil, sense{}
	case 0x4D: // LOG SENSE
		return e.logPage(r.CDB[2] & 0x3F)
	}
	// The chip in the cartridge needs no tape in the drive.
	if ready != (sense{}) && (ready.code != 0x3000 || op != 0x8C) {
		return nil, ready
	}
	switch op {
	case 0x5A: // MODE SENSE
		b := make([]byte, 16, 32)
		b[7], b[8] = 8, e.density
		if e.reel.protected() {
			b[3] = 0x80
		}
		if r.CDB[2]&0x3F == 0x11 {
			if e.partitions < 0 {
				return nil, unsupported
			}
			b = append(b, 0x11, 10, 1, byte(e.divided()-1), 0, 0, 0, 0, 0, 0, 0, 0)
		}
		b[1] = byte(len(b) - 2)
		return b, sense{}
	case 0x8C: // READ ATTRIBUTE
		values := maps.Clone(e.reel.attributes(int(r.CDB[7])))
		if r.CDB[7] == 0 {
			maps.Copy(values, e.override)
		}
		b := make([]byte, 4)
		for _, id := range slices.Sorted(maps.Keys(values)) {
			b = append(b, values[id]...)
		}
		binary.BigEndian.PutUint32(b, uint32(len(b)-4))
		return b, sense{}
	case 0x8D: // WRITE ATTRIBUTE
		for rest := r.Out[4:]; len(rest) > 0; {
			end := 5 + int(binary.BigEndian.Uint16(rest[3:]))
			e.reel.setAttribute(int(r.CDB[7]), binary.BigEndian.Uint16(rest), slices.Clone(rest[:end]))
			rest = rest[end:]
		}
		return nil, sense{}
	case 0x92: // LOCATE
		e.partition, e.position = int(r.CDB[3]), int(binary.BigEndian.Uint64(r.CDB[4:]))
		return nil, sense{}
	case 0x08: // READ
		data, s := e.reel.block(e.partition, e.position)
		if s != endOfData {
			e.position++
		}
		return data, s
	}
	return nil, unsupported
}

// divided returns how many partitions the tape has.
func (e *emulator) divided() int {
	if e.partitions != 0 {
		return e.partitions
	}
	if _, s := e.reel.block(1, 0); s != endOfData {
		return 2
	}
	return 1
}

// serialPage is the page 80h of INQUIRY, which sysfs has too.
func serialPage(serial string) []byte {
	return append([]byte{1, 0x80, 0, byte(len(serial))}, serial...)
}

func inquiryData(product string) []byte {
	b := slices.Concat([]byte{1, 0x80, 6, 0x12, 91, 0, 0x10, 2}, padded("HP", 8, ' '), padded(product, 16, ' '), []byte("Z64D"))
	return append(b, make([]byte, 60)...)
}

func (e *emulator) logPage(page byte) ([]byte, sense) {
	b := []byte{page, 0, 0, 0}
	parameter := func(code uint16, value []byte) {
		b = binary.BigEndian.AppendUint16(b, code)
		b = append(append(b, 3, byte(len(value))), value...)
	}
	if page != 0 && page == e.unknown {
		return nil, unsupported
	}
	switch page {
	case 0x00:
		b = append(b, slices.DeleteFunc([]byte{0, 0x03, 0x0D, 0x11, 0x12, 0x14, 0x17}, func(p byte) bool { return p == e.unknown })...)
	case 0x0D:
		parameter(0, []byte{0, e.celsius})
		parameter(1, []byte{0, e.limit})
	case 0x03:
		parameter(3, binary.BigEndian.AppendUint32(nil, e.corrected))
	case 0x12:
		flags := make([]byte, 8)
		for _, a := range e.alerts {
			flags[(a-1)/8] |= 0x80 >> ((a - 1) % 8)
		}
		parameter(0, flags)
	case 0x11:
		activity := byte(0x02) // it loads a tape
		if e.calibrating {
			activity = 0x0B
		}
		parameter(0, []byte{1, 0, activity, 0})
	case 0x17:
		if e.reel == nil {
			break
		}
		var used []byte
		for p := range max(e.divided(), 0) {
			n := uint32(1000)
			if e.reel.endless(p) {
				n = 0xFFFFFFFF
			}
			used = binary.BigEndian.AppendUint32(append(used, 7, 0, 0, byte(p)), n)
		}
		parameter(0, []byte{1})
		parameter(0x0203, used)
	case 0x14:
		for code, n := range []uint32{e.loads, e.cleanings, e.powerOn} {
			if e.noHours && code == 2 {
				continue
			}
			parameter(uint16(code), binary.BigEndian.AppendUint32(nil, n))
		}
	default:
		return nil, unsupported
	}
	binary.BigEndian.PutUint16(b[2:], uint16(len(b)-4))
	return b, sense{}
}

// memoryValue builds a value of the cartridge memory with the bytes in front of it.
func memoryValue(id uint16, format byte, value []byte) []byte {
	b := binary.BigEndian.AppendUint16(nil, id)
	b = append(b, format)
	b = binary.BigEndian.AppendUint16(b, uint16(len(value)))
	return append(b, value...)
}

// padded returns text with the length of an attribute.
func padded(text string, size int, with byte) []byte {
	b := slices.Repeat([]byte{with}, size)
	copy(b, text)
	return b
}
