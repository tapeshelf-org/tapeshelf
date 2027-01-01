package remote

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"io/fs"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// Everything on the connection is a frame: its kind in one byte, the length of what follows, and a
// CRC-32C of all of it.
//
//	request   arguments, and for a new file its content and the end
//	answer    replies; for an open file also its content and the end; for a list or a mount changes;
//	          for a check what came of each range
//
// The last frame of an answer is a reply with End. Without it, nothing is known about the call.
const (
	arguments = 'A' // JSON
	content   = 'D' // a piece of a file
	whole     = 'E' // the file is complete
	reply     = 'R' // a replyFrame
	change    = 'C' // a volumeChange, or a driveList
	digested  = 'H' // a digestFrame
)

const (
	frameHead     = 9
	largestFrame  = 1 << 20
	mostArguments = 64 << 10 // two paths and some more
	// mostFiles is how many files a volume can have. The main program has them in memory.
	mostFiles    = 10_000_000
	mostDrives   = 64
	longestText  = 200  // of a drive
	longestError = 4000 // bytes
)

var castagnoli = crc32.MakeTable(crc32.Castagnoli)

// seal fills in the head of a frame, for which the first frameHead bytes are left free.
func seal(kind byte, frame []byte) []byte {
	frame[0] = kind
	binary.BigEndian.PutUint32(frame[1:], uint32(len(frame)-frameHead))
	binary.BigEndian.PutUint32(frame[5:], sum(frame[:5], frame[frameHead:]))
	return frame
}

func sum(head, payload []byte) uint32 {
	return crc32.Update(crc32.Checksum(head, castagnoli), castagnoli, payload)
}

// message makes a frame of a value.
func message(kind byte, value any) ([]byte, error) {
	text, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	if len(text) > largestFrame {
		return nil, fmt.Errorf("a message of %d bytes is too long", len(text))
	}
	return seal(kind, append(make([]byte, frameHead, frameHead+len(text)), text...)), nil
}

// frames reads frames. What next returns is valid until the next call.
type frames struct {
	r    io.Reader
	head [frameHead]byte
	buf  []byte
}

// errDamaged means that the two sides do not understand each other any more.
var errDamaged = errors.New("something else arrived than was sent")

func (f *frames) next(most int) (kind byte, payload []byte, err error) {
	if _, err := io.ReadFull(f.r, f.head[:]); err != nil {
		return 0, nil, err
	}
	size := int64(binary.BigEndian.Uint32(f.head[1:]))
	if size > int64(most) {
		return 0, nil, fmt.Errorf("%w: a frame of %d bytes, and the most is %d", errDamaged, size, most)
	}
	if int64(cap(f.buf)) < size {
		f.buf = make([]byte, size)
	}
	payload = f.buf[:size]
	if _, err := io.ReadFull(f.r, payload); err != nil {
		return 0, nil, err
	}
	if sum(f.head[:5], payload) != binary.BigEndian.Uint32(f.head[5:]) {
		return 0, nil, fmt.Errorf("%w: a wrong sum", errDamaged)
	}
	return f.head[0], payload, nil
}

func decode(payload []byte, value any) error {
	if err := json.Unmarshal(payload, value); err != nil {
		return fmt.Errorf("%w: %w", errDamaged, err)
	}
	return nil
}

// replyFrame is what the Agent says about a call.
type replyFrame struct {
	// Ready comes in front of the end: a file is open, a volume is mounted, or an Erase wants to
	// hear whether it may begin.
	Ready bool       `json:"ready,omitempty"`
	End   bool       `json:"end,omitempty"`
	Error *wireError `json:"error,omitempty"`
	// Seen is the number of the last change that the call has made.
	Seen  int64           `json:"seen,omitempty"`
	Value json.RawMessage `json:"value,omitempty"`
}

type wireError struct {
	Codes   []string `json:"codes,omitempty"`
	Message string   `json:"message"`
}

// codes are the errors that a caller can ask for with errors.Is. A test compares them with those of
// package tape.
var codes = []struct {
	code string
	err  error
}{
	{"drive_gone", tape.ErrDriveGone},
	// It never comes without drive_gone, which is all that an older program knows.
	{"program_ended", tape.ErrProgramEnded},
	{"no_tape", tape.ErrNoTape},
	{"busy", tape.ErrBusy},
	// It never comes without busy, which is all that an older program knows.
	{"in_use", tape.ErrInUse},
	{"generation", tape.ErrGeneration},
	{"write_protected", tape.ErrWriteProtected},
	{"not_blank", tape.ErrNotBlank},
	{"no_volume", tape.ErrNoVolume},
	{"wrong_tape", tape.ErrWrongTape},
	{"needs_repair", tape.ErrNeedsRepair},
	// An older program knows only the text. That does no harm, because the Agent refuses the change.
	{"no_end", tape.ErrNoEnd},
	{"media", tape.ErrMedia},
	{"no_space", tape.ErrNoSpace},
	{"read_only", tape.ErrReadOnly},
	{"unmounted", tape.ErrUnmounted},
	{"invalid_path", tape.ErrInvalidPath},
	{"exists", fs.ErrExist},
	{"not_exist", fs.ErrNotExist},
	{"canceled", context.Canceled},
	{"deadline_exceeded", context.DeadlineExceeded},
	{"unexpected_eof", io.ErrUnexpectedEOF},
	// For a drive that cannot do something, such as writing into the chip of a cartridge.
	{"unsupported", errors.ErrUnsupported},
}

func encodeError(err error) *wireError {
	if err == nil {
		return nil
	}
	e := &wireError{Message: fit(err.Error(), longestError)}
	for _, c := range codes {
		if errors.Is(err, c.err) {
			e.Codes = append(e.Codes, c.code)
		}
	}
	return e
}

func (e *wireError) decode() error {
	if e == nil {
		return nil
	}
	got := &agentError{message: fit(e.Message, longestError)}
	for _, c := range codes {
		for _, code := range e.Codes {
			if c.code == code {
				got.is = append(got.is, c.err)
			}
		}
	}
	return got
}

// agentError is an error that has come over the connection.
type agentError struct {
	message string
	is      []error
}

func (e *agentError) Error() string   { return e.message }
func (e *agentError) Unwrap() []error { return e.is }

// fit makes a text short and valid.
func fit(text string, most int) string {
	return strings.ToValidUTF8(tape.Cut(text, most), "\uFFFD")
}

// What the calls need.
type (
	formatArguments struct{ Name, Barcode string }
	eraseArguments  struct{ Cartridge string }
	chipArguments   struct{ Cartridge, Text string }
	// NoEnd is for tape.ReadNoEnd. An older Agent does not know it and mounts the tape as with tape.ReadOnly.
	mountArguments struct {
		Write bool
		NoEnd bool `json:",omitempty"`
	}
	createArguments struct {
		Path string
		Time stamp
	}
	openArguments struct {
		Path           string
		Offset, Length int64
	}
	pathArguments   struct{ Path string }
	renameArguments struct{ From, To string }
	labelArguments  struct{ Text string }
	beginArguments  struct {
		Key     string
		Options tape.SpoolOptions
	}
)

// mounted is what the Agent says about a volume in the first reply.
type mountedVolume struct {
	Number  int64
	Info    tape.VolumeInfo
	Spooled bool
}

// stamp is a time. The text form of package time cannot have every year that a tape can.
type stamp struct {
	Seconds int64 `json:"s"`
	Nanos   int64 `json:"n,omitempty"`
}

func stampOf(t time.Time) stamp { return stamp{t.Unix(), int64(t.Nanosecond())} }

func (s stamp) time() time.Time {
	if s == stampOf(time.Time{}) {
		return time.Time{}
	}
	return time.Unix(s.Seconds, s.Nanos)
}

// wireFile is a tape.File. A tape can have very many of them, so the names are short.
type wireFile struct {
	Path      string `json:"p"`
	Size      int64  `json:"b,omitempty"`
	Time      stamp  `json:"t"`
	Partition string `json:"at,omitempty"`
	Block     int64  `json:"k,omitempty"`
}

func wireFileOf(f tape.File) wireFile {
	return wireFile{f.Path, f.Size, stampOf(f.ModTime), f.Position.Partition, f.Position.Block}
}

func (f wireFile) file() tape.File {
	return tape.File{Path: f.Path, Size: f.Size, ModTime: f.Time.time(), Position: tape.Position{Partition: f.Partition, Block: f.Block}}
}

// volumeChange is what is new on a volume. Number counts them.
type volumeChange struct {
	Number int64
	// Files are new, or have changed. With Begins, they and those of the changes after it are all
	// that there are, up to the one with Complete.
	Files            []wireFile `json:",omitempty"`
	Begins, Complete bool       `json:",omitempty"`
	Removed          string     `json:",omitempty"`
	// Renamed has the old name and the new one.
	Renamed *renameArguments `json:",omitempty"`
	Usage   *tape.Usage      `json:",omitempty"`
	// Unknown is why there is no usage, and Lost why nothing can be read any more.
	Unknown *wireError       `json:",omitempty"`
	Lost    *wireError       `json:",omitempty"`
	Spool   *tape.SpoolState `json:",omitempty"`
}

// driveList is all that the Agent has.
type driveList struct {
	Computer Computer
	Drives   []listedDrive
}

type listedDrive struct {
	Number int64
	Info   tape.DriveInfo
	Spool  int64
	// Without is why there is no spool.
	Without string `json:",omitempty"`
	Work    Work   `json:",omitempty"`
	// Disk is how fast the disk of the spool was read the last time, alone and while files came.
	Disk *DiskSpeed `json:",omitempty"`
}

// DiskSpeed is how fast the disk of a spool was read for the tape, in bytes per second: with
// nothing else to do, and while files arrived. 0 is not known. A spool remembers it for an hour.
type DiskSpeed struct{ Alone, Both int64 }

// Computer is the one with the drives.
type Computer struct {
	Name    string // of the computer
	Version string // of tapeshelf
	LTFS    string // its version
	// Start is another text after each start of the computer. Two that are equal say that no power
	// cut was in between.
	Start string
	// Scheme is that of the address through which it reaches the main program: "http" without TLS,
	// which only it can know, because TLS can end at a proxy. A program from before this field sends "".
	Scheme string
	// Power says that the main program may switch it off, and is nil if the Agent does not allow that
	// or is from before this field. The main program asks only then, so an older Agent never gets a
	// call that it does not know.
	Power *PowerState `json:",omitempty"`
}

// Work is what still runs in a drive because of an earlier connection, or "". The main program does
// not use a drive with any other value, also with one that it does not know.
type Work string

const (
	Loading    Work = "load"
	Ejecting   Work = "eject"
	Formatting Work = "format"
	Erasing    Work = "erase"
	Marking    Work = "chip"
	// Writing means that the tape gets what waited in the spool.
	Writing    Work = "write"
	Unmounting Work = "unmount"
	// PoweringOff means that the computer is being switched off, and nothing begins any more. It is
	// for all connections.
	PoweringOff Work = "poweroff"
)

// check refuses a list that a program of ours would not send, and makes its texts short.
func (l *driveList) check() error {
	if len(l.Drives) > mostDrives {
		return fmt.Errorf("%w: a list of %d drives", errDamaged, len(l.Drives))
	}
	for _, text := range []*string{&l.Computer.Name, &l.Computer.Version, &l.Computer.LTFS, &l.Computer.Start, &l.Computer.Scheme} {
		*text = fit(*text, longestText)
	}
	if p := l.Computer.Power; p != nil {
		p.Broken, p.Failed = fit(p.Broken, longestError), fit(p.Failed, longestError)
	}
	serials := map[string]bool{}
	for i := range l.Drives {
		d := &l.Drives[i]
		if serials[d.Info.Serial] || d.Info.Serial == "" || len(d.Info.Serial) > longestText {
			return fmt.Errorf("%w: a drive with the serial number %q", errDamaged, fit(d.Info.Serial, longestText))
		}
		serials[d.Info.Serial] = true
		for _, text := range []*string{&d.Info.Vendor, &d.Info.Model, &d.Info.Firmware, &d.Info.Device} {
			*text = fit(*text, longestText)
		}
		d.Without = fit(d.Without, longestError)
		d.Spool = max(0, d.Spool)
		if d.Disk != nil {
			d.Disk.Alone, d.Disk.Both = max(0, d.Disk.Alone), max(0, d.Disk.Both)
		}
	}
	return nil
}
