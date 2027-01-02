package ltfs

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/text/unicode/norm"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/scsi"
)

// cartridge is a tape in memory, with what a drive reads from it and what LTFS makes of
// it. The layout of the blocks and of the chip is the one that the programs of LTFS
// 2.4.9.0 wrote with their directory backend; see "layout" in hw_drive_test.go, which
// checks that against the real ones.
type cartridge struct {
	mu      sync.Mutex
	serial  string
	blocks  [2][]any // a []byte, a sense, or nil for a file mark
	chip    [2]map[uint16][]byte
	tab     bool    // the write-protect tab
	noEnd   [2]bool // the partitions without an end of data
	changes uint32  // the volume change reference

	capacity int // bytes; 0 means that the tape never ends
	used     int

	last                *content // the last index, or nil without a volume
	index               [2]int   // the block of the last index of each partition
	serial6, uuid, name string
}

// content is an index of LTFS.
type content struct {
	files   map[string]*stored
	folders map[string]bool
	next    uint64
	// written is the volume change reference after this index.
	written uint32
}

type stored struct {
	data   []byte
	time   time.Time
	number uint64
	block  int64
	placed bool // the data is in blocks, from block on
}

func (c *content) clone() *content {
	n := &content{files: map[string]*stored{}, folders: maps.Clone(c.folders), next: c.next, written: c.written}
	for name, f := range c.files {
		copied := *f
		n.files[name] = &copied
	}
	return n
}

func newCartridge(serial string) *cartridge {
	c := &cartridge{serial: serial}
	c.chip[0] = map[uint16][]byte{
		0x0401: memoryValue(0x0401, 0x81, padded(serial, 32, ' ')),
		0x0408: memoryValue(0x0408, 0x80, []byte{0}),
	}
	c.chip[1] = map[uint16][]byte{}
	return c
}

func (c *cartridge) block(partition, number int) ([]byte, sense) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if number >= len(c.blocks[partition]) {
		return nil, endOfData
	}
	switch b := c.blocks[partition][number].(type) {
	case []byte:
		return b, sense{}
	case sense:
		return nil, b
	}
	return nil, filemark
}

func (c *cartridge) attributes(partition int) map[uint16][]byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return maps.Clone(c.chip[partition])
}

func (c *cartridge) setAttribute(partition int, id uint16, value []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.chip[partition][id] = value
}

func (c *cartridge) set(change func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	change()
}

func (c *cartridge) protected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.tab
}

func (c *cartridge) endless(partition int) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.noEnd[partition]
}

// write notes that the tape was written, as a drive does. It needs mu.
func (c *cartridge) write() {
	c.changes++
	c.chip[0][0x0009] = memoryValue(0x0009, 0x80, binary.BigEndian.AppendUint32(nil, c.changes))
}

// vouch notes in the chip that a partition has the last index. It needs mu.
func (c *cartridge) vouch(partition int, generation uint64) {
	v := []byte{8}
	v = binary.BigEndian.AppendUint64(v, uint64(c.changes))
	v = binary.BigEndian.AppendUint64(v, generation)
	v = binary.BigEndian.AppendUint64(v, uint64(c.index[partition]))
	v = append(v, 0, 43)
	v = append(v, "LTFS\x00"+c.uuid+"\x00\x01"...)
	c.chip[partition][0x080C] = memoryValue(0x080C, 0, v)
}

// clean needs mu.
func (c *cartridge) clean() bool {
	vouched := func(partition int) uint64 {
		if v := c.chip[partition][0x080C]; v != nil {
			return binary.BigEndian.Uint64(v[6:])
		}
		return 0
	}
	return vouched(0) == uint64(c.changes) && vouched(1) == uint64(c.changes)
}

func label(uuid, partition string) []byte {
	return fmt.Appendf(nil, `<?xml version="1.0" encoding="UTF-8"?>
<ltfslabel version="2.4.0">
    <creator>IBM LTFS 2.4.9.0 (Prelim) - Linux - mkltfs</creator>
    <formattime>2026-12-19T16:01:40.683642382Z</formattime>
    <volumeuuid>%s</volumeuuid>
    <location>
        <partition>%s</partition>
    </location>
    <partitions>
        <index>a</index>
        <data>b</data>
    </partitions>
    <blocksize>524288</blocksize>
    <compression>true</compression>
</ltfslabel>
`, uuid, partition)
}

func firstIndex(uuid, name string) []byte {
	return indexOf(uuid, name, "a", 5, 1, &content{})
}

// indexOf writes the elements of an index that LTFS needs to mount a tape.
func indexOf(uuid, name, partition string, block int, generation uint64, c *content) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, `<?xml version="1.0" encoding="UTF-8"?>
<ltfsindex version="2.4.0">
<creator>IBM LTFS 2.4.9.0 (Prelim) - Linux - mkltfs - Format</creator>
<volumeuuid>%s</volumeuuid>
<generationnumber>%d</generationnumber>
<updatetime>2026-12-19T16:01:40.683642382Z</updatetime>
<location>
<partition>%s</partition>
<startblock>%d</startblock>
</location>
<directory>
<name>`, uuid, generation, partition, block)
	xml.EscapeText(&b, []byte(name))
	b.WriteString("</name>\n")
	c.writeFolder(&b, ".")
	b.WriteString("</directory>\n</ltfsindex>\n")
	return b.Bytes()
}

// writeFolder writes what is in a folder.
func (c *content) writeFolder(b *bytes.Buffer, folder string) {
	name := func(file string) {
		b.WriteString(`<name percentencoded="true">`)
		xml.EscapeText(b, []byte(strings.ReplaceAll(path.Base(file), "%", "%25")))
		b.WriteString("</name>\n")
	}
	b.WriteString("<contents>\n")
	for _, below := range slices.Sorted(maps.Keys(c.folders)) {
		if path.Dir(below) == folder {
			b.WriteString("<directory>\n")
			name(below)
			c.writeFolder(b, below)
			b.WriteString("</directory>\n")
		}
	}
	for _, file := range slices.Sorted(maps.Keys(c.files)) {
		if path.Dir(file) != folder {
			continue
		}
		f := c.files[file]
		b.WriteString("<file>\n")
		name(file)
		fmt.Fprintf(b, "<length>%d</length>\n<modifytime>%s</modifytime>\n<fileuid>%d</fileuid>\n",
			len(f.data), f.time.UTC().Format(time.RFC3339Nano), f.number)
		if f.placed {
			fmt.Fprintf(b, `<extentinfo>
<extent>
<fileoffset>0</fileoffset>
<partition>b</partition>
<startblock>%d</startblock>
<byteoffset>0</byteoffset>
<bytecount>%d</bytecount>
</extent>
</extentinfo>
`, f.block, len(f.data))
		}
		b.WriteString("</file>\n")
	}
	b.WriteString("</contents>\n")
}

// place writes the data that has no blocks yet to the data partition, after the last index. It needs mu.
func (c *cartridge) place(now *content) {
	for _, f := range slices.SortedFunc(maps.Values(now.files), func(a, b *stored) int { return cmp.Compare(a.number, b.number) }) {
		if f.placed || len(f.data) == 0 {
			continue
		}
		f.block, f.placed = int64(len(c.blocks[1])), true
		for data := range slices.Chunk(f.data, tapeBlock) {
			c.blocks[1] = append(c.blocks[1], slices.Clone(data))
		}
	}
}

// putIndex writes an index to a partition: after everything in the data partition, and over the last one in the
// index partition. So do the programs of LTFS. It needs mu.
func (c *cartridge) putIndex(partition int, now *content) {
	before := 5
	if partition == 1 {
		if c.blocks[1][len(c.blocks[1])-1] != nil {
			c.blocks[1] = append(c.blocks[1], nil)
		}
		before = len(c.blocks[1])
	}
	c.index[partition] = before
	c.blocks[partition] = append(c.blocks[partition][:before:before],
		indexOf(c.uuid, c.name, string(rune('a'+partition)), before, now.next, now), nil)
}

func vol1(serial string) []byte {
	return []byte(fmt.Sprintf("VOL1%-6sL", serial) + strings.Repeat(" ", 13) + "LTFS" + strings.Repeat(" ", 51) + "4")
}

// format makes the volume that mkltfs would make.
func (c *cartridge) format(name, serial string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.uuid = fmt.Sprintf("%08x-3fc3-4e41-9977-049beee964d4", c.changes+1)
	c.name, c.serial6 = name, serial
	for p, letter := range []string{"a", "b"} {
		c.blocks[p] = []any{vol1(serial), nil, label(c.uuid, letter), nil, nil, firstIndex(c.uuid, name), nil}
	}
	c.used, c.index = 0, [2]int{5, 5}
	c.write()
	c.last = &content{files: map[string]*stored{}, folders: map[string]bool{}, next: 2, written: c.changes}
	c.vouch(0, 1)
	c.vouch(1, 1)
	c.chip[0][0x0803] = memoryValue(0x0803, 2, padded(tape.FitLabel(name), 160, 0))
	c.chip[0][0x0805] = memoryValue(0x0805, 0, []byte{0x81})
	c.chip[0][0x0806] = memoryValue(0x0806, 1, padded(serial, 32, ' '))
	return c.uuid
}

// fakeLTFS runs the programs on the tape in an emulated drive, without a process.
type fakeLTFS struct {
	drive *emulator

	mu    sync.Mutex
	calls []string
	// before runs before each program and each call for the mounted tape, and may wait
	// or fail. what is such as "mount" or "write path".
	before func(what string) error
	// within runs while mkltfs is writing.
	within  func()
	session *fakeSession // the last one
	last    MountOptions
	wrote   string   // what the last call for a write brought
	links   []string // paths on the tape that are neither files nor folders
	formats []FormatOptions
}

func (l *fakeLTFS) hook(what string) error {
	l.mu.Lock()
	l.calls = append(l.calls, what)
	before := l.before
	l.mu.Unlock()
	if before != nil {
		return before(what)
	}
	return nil
}

// on sets before.
func (l *fakeLTFS) on(before func(what string) error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.before = before
}

// called returns the calls since the last one, except for those of the files.
func (l *fakeLTFS) called() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	calls := slices.DeleteFunc(l.calls, func(c string) bool { return strings.Contains(c, " ") })
	l.calls = nil
	return calls
}

// occupy opens the device as LTFS does, for itself alone.
func (l *fakeLTFS) occupy() (*cartridge, error) {
	e := l.drive
	e.mu.Lock()
	defer e.mu.Unlock()
	switch {
	case e.gone:
		return nil, tape.ErrDriveGone
	case e.open > 0:
		return nil, errors.New("the Drive has left the device open for LTFS")
	case e.busy:
		return nil, tape.ErrInUse
	case e.reel == nil || e.state != sense{}:
		return nil, tape.ErrNoTape
	}
	e.busy, e.news = true, nil // LTFS takes the news
	return e.reel.(*cartridge), nil
}

func (l *fakeLTFS) leave() { l.drive.set(func() { l.drive.busy = false }) }

// mkltfs is what Format and Wipe have in common.
func (l *fakeLTFS) mkltfs(ctx context.Context, what string, f func(*cartridge) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := l.hook(what); err != nil {
		return err
	}
	c, err := l.occupy()
	if err != nil {
		return err
	}
	defer l.leave()
	if c.protected() {
		return tape.ErrWriteProtected
	}
	if l.within != nil {
		l.within()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return f(c)
}

func (l *fakeLTFS) Format(ctx context.Context, opts FormatOptions) (uuid string, err error) {
	err = l.mkltfs(ctx, "format", func(c *cartridge) error {
		l.formats = append(l.formats, opts)
		if c.last != nil && opts.Existing != EraseEverything {
			return tape.ErrNotBlank
		}
		uuid = c.format(opts.Name, opts.Serial)
		return nil
	})
	return uuid, err
}

func (l *fakeLTFS) Wipe(ctx context.Context) error {
	return l.mkltfs(ctx, "wipe", func(c *cartridge) error {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.blocks, c.last, c.uuid, c.noEnd = [2][]any{}, nil, "", [2]bool{}
		c.write()
		return nil
	})
}

func (l *fakeLTFS) Repair(ctx context.Context, mode RepairMode) (bool, error) {
	if err := l.hook(map[RepairMode]string{RestoreIndex: "repair", FindEnd: "find-end"}[mode]); err != nil {
		return false, err
	}
	c, err := l.occupy()
	if err != nil {
		return false, err
	}
	defer l.leave()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.write()
	if len(c.blocks[0]) == 5 { // it has lost its index, and LTFS takes the one of the data partition
		c.putIndex(0, c.last)
	}
	c.vouch(0, 1)
	c.vouch(1, 1)
	return true, nil
}

func (l *fakeLTFS) FinishLeftover(ctx context.Context, dir string) error {
	return cmp.Or(l.hook("leftover"), ctx.Err())
}

func (l *fakeLTFS) mount(ctx context.Context, opts MountOptions) (session, error) {
	if err := cmp.Or(ctx.Err(), l.hook("mount"), ctx.Err()); err != nil {
		return nil, err
	}
	c, err := l.occupy()
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	fail := func(err error) (session, error) { l.leave(); return nil, err }
	switch {
	case c.last == nil:
		return fail(tape.ErrNoVolume)
	case c.noEnd != [2]bool{}:
		return fail(tape.ErrNoEnd)
	case !c.clean():
		return fail(tape.ErrNeedsRepair)
	case c.tab && !opts.ReadOnly:
		return fail(tape.ErrWriteProtected)
	case c.full(reserve) && !opts.ReadOnly:
		return fail(fmt.Errorf("the tape can only be read: %w", tape.ErrNoSpace))
	}
	l.last = opts
	s := &fakeSession{l: l, c: c, readOnly: opts.ReadOnly, now: c.last.clone(), uuid: c.uuid, closed: true, end: make(chan struct{})}
	l.session = s
	return s, nil
}

// LTFS stops taking data before the end of the tape, and indexes a bit later.
const reserve = 10_000

// full needs mu.
func (c *cartridge) full(beyond int) bool { return c.capacity > 0 && c.used >= c.capacity+beyond }

// fakeSession is a mounted tape. Its files are in memory.
type fakeSession struct {
	l        *fakeLTFS
	c        *cartridge
	readOnly bool
	repaired bool
	uuid     string

	// now is the state that the files show. It needs the mutex of the cartridge, as
	// the other fields do.
	now     *content
	dirty   bool
	written bool // data that no index knows
	closed  bool // the root folder
	ended   bool
	lost    error  // what every call returns, such as syscall.ENOTCONN
	message string // what LTFS prints with it
	killed  bool
	end     chan struct{} // closed when LTFS has ended
}

func (s *fakeSession) call(what string) error {
	if err := s.l.hook(what); err != nil {
		return err
	}
	s.l.drive.mu.Lock()
	gone := s.l.drive.gone
	s.l.drive.mu.Unlock()
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	if gone && s.lost == nil {
		s.lost, s.message = syscall.EIO, "LTFS12045E Cannot write block: backend call failed (-21720)."
	}
	if s.ended && s.lost == nil {
		return syscall.ENOTCONN
	}
	return s.lost
}

func (s *fakeSession) Volume(context.Context) (Volume, error) {
	return Volume{UUID: s.uuid, Name: s.c.name, Serial: s.c.serial6}, s.call("volume")
}

func (s *fakeSession) Usage(context.Context) (tape.Usage, error) {
	if err := s.call("usage"); err != nil {
		return tape.Usage{}, err
	}
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	capacity := s.c.capacity
	if capacity == 0 {
		capacity = 1 << 40
	}
	return tape.Usage{Capacity: int64(capacity), Free: int64(max(0, capacity-s.c.used))}, nil
}

func (s *fakeSession) Sync(context.Context) (Index, error) {
	if err := s.call("sync"); err != nil {
		return Index{}, s.callFailed(0, err)
	}
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	return Index{}, s.sync(1)
}

// sync writes an index to the data partition. It needs the mutex of the cartridge.
func (s *fakeSession) sync(partition int) error {
	if !s.dirty {
		return nil
	}
	if partition == 1 && s.c.full(reserve) {
		return fmt.Errorf("%w: %w", tape.ErrNoSpace, syscall.ENOSPC)
	}
	s.c.used += 500
	s.c.write()
	s.c.place(s.now)
	if s.c.blocks[partition] != nil { // not if a test has taken them away
		s.c.putIndex(partition, s.now)
	}
	s.c.last = s.now.clone()
	s.c.vouch(partition, s.now.next)
	s.dirty = partition == 1
	s.written = false
	return nil
}

func (s *fakeSession) Unmount(ctx context.Context) error { return s.finish(ctx, "unmount") }

func (s *fakeSession) Stop(ctx context.Context) error { return s.finish(ctx, "stop") }

func (s *fakeSession) finish(ctx context.Context, what string) error {
	hooked := make(chan error, 1)
	go func() { hooked <- s.l.hook(what) }()
	select {
	case err := <-hooked:
		if err != nil {
			return err
		}
	case <-ctx.Done():
		return ctx.Err()
	}
	lost := s.call("end")
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	if !s.closed && !s.ended {
		return tape.ErrBusy
	}
	defer s.l.leave()
	if !s.ended {
		s.ended = true
		close(s.end)
	}
	if lost != nil {
		s.c.mu.Unlock()
		err := s.callFailed(0, lost)
		s.c.mu.Lock()
		return errors.Join(ErrIndexNotWritten, err)
	}
	if s.readOnly || !s.dirty && s.c.clean() {
		return nil
	}
	// The data partition comes first and is noted in the chip, as in ltfs_write_index of libltfs/ltfs.c.
	s.c.write()
	s.c.place(s.now)
	if s.c.blocks[1] != nil { // as in sync
		s.c.putIndex(1, s.now)
	}
	s.c.last = s.now.clone()
	s.c.vouch(1, s.now.next)
	s.c.mu.Unlock()
	err := s.l.hook(overwriting)
	s.c.mu.Lock()
	if err != nil {
		return errors.Join(ErrIndexNotWritten, err)
	}
	s.dirty = true
	if err := s.sync(0); err != nil {
		return err
	}
	s.c.vouch(1, s.now.next)
	s.dirty = false
	return nil
}

// overwriting is when an unmount begins to overwrite the index of the index partition.
const overwriting = "overwrite the index partition"

// logs is the way to the emulated drive that LTFS leaves open.
func (s *fakeSession) logs() scsi.Transport { return throughLTFS{s} }

type throughLTFS struct{ *fakeSession }

func (t throughLTFS) Close() error { return nil }

func (t throughLTFS) Do(r scsi.Request) (scsi.Response, error) {
	if err := t.call(fmt.Sprintf("log %02X", r.CDB[2]&0x3F)); err != nil {
		return scsi.Response{}, err
	}
	e := t.l.drive
	e.mu.Lock()
	defer e.mu.Unlock()
	data, s := e.answer(r)
	if s != (sense{}) {
		return scsi.Response{}, syscall.EIO // LTFS keeps the sense data to itself
	}
	return scsi.Response{Data: data}, nil
}

func (s *fakeSession) Repaired() bool { return s.repaired }
func (s *fakeSession) mark() int      { return 0 }

func (s *fakeSession) Done() <-chan struct{} { return s.end }

func (s *fakeSession) callFailed(_ int, err error) error {
	s.c.mu.Lock()
	message := s.message
	s.c.mu.Unlock()
	if isDead(err) {
		return fmt.Errorf("%w: %w", ErrExited, err)
	}
	var messages []Message
	if message != "" {
		messages = append(messages, parseMessage(message))
	}
	return (&Mount{}).explain(err, messages)
}

func (s *fakeSession) kill() {
	s.l.hook("kill")
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	if !s.ended {
		close(s.end)
	}
	if !s.killed {
		s.killed, s.ended, s.lost = true, true, syscall.ENOTCONN
	}
	s.l.leave()
}

func (s *fakeSession) files() (tree, error) {
	if err := s.call("root"); err != nil {
		return nil, err
	}
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	s.closed = false
	return fakeTree{s}, nil
}

// fakeTree is what FUSE shows of a fakeSession.
type fakeTree struct{ s *fakeSession }

// change begins a call that changes the tape. The caller must unlock the cartridge if
// there is no error.
func (t fakeTree) change(what, name string, needsSpace bool) error {
	if err := t.s.call(what + " " + name); err != nil {
		return err
	}
	t.s.c.mu.Lock()
	var err error
	switch {
	case t.s.closed:
		err = fs.ErrClosed
	case t.s.readOnly:
		err = syscall.EROFS
	case needsSpace && t.s.c.full(0), t.s.c.full(reserve):
		err = syscall.ENOSPC
	}
	if err != nil {
		t.s.c.mu.Unlock()
		return err
	}
	t.s.dirty = true
	return nil
}

// name is how LTFS stores a name.
func name(s string) string { return norm.NFC.String(s) }

// taken returns why something new cannot have this name.
func (t fakeTree) taken(name string) error {
	now := t.s.now
	if now.files[name] != nil || now.folders[name] {
		return syscall.EEXIST
	}
	if folder := path.Dir(name); folder != "." && !now.folders[folder] {
		return syscall.ENOENT
	}
	return nil
}

func (t fakeTree) create(p string) (file, error) {
	file := name(p)
	if err := t.change("create", file, true); err != nil {
		return nil, err
	}
	defer t.s.c.mu.Unlock()
	if err := t.taken(file); err != nil {
		return nil, err
	}
	f := &stored{number: t.s.now.next, time: time.Now()}
	t.s.now.next++
	t.s.now.files[file] = f
	return &fakeFile{t: t, f: f, name: file}, nil
}

func (t fakeTree) open(p string) (file, error) {
	file := name(p)
	if err := t.s.call("open " + file); err != nil {
		return nil, err
	}
	t.s.c.mu.Lock()
	defer t.s.c.mu.Unlock()
	f := t.s.now.files[file]
	if f == nil {
		return nil, syscall.ENOENT
	}
	return &fakeFile{t: t, f: f, name: file}, nil
}

func (t fakeTree) mkdir(folder string) error {
	folder = name(folder)
	if err := t.change("mkdir", folder, true); err != nil {
		return err
	}
	defer t.s.c.mu.Unlock()
	if err := t.taken(folder); err != nil {
		return err
	}
	t.s.now.folders[folder] = true
	t.s.now.next++
	return nil
}

func (t fakeTree) remove(file string) error {
	file = name(file)
	if err := t.change("remove", file, false); err != nil {
		return err
	}
	defer t.s.c.mu.Unlock()
	now := t.s.now
	if now.files[file] != nil {
		delete(now.files, file)
		return nil
	}
	if !now.folders[file] {
		return syscall.ENOENT
	}
	if now.below(file) {
		return syscall.ENOTEMPTY
	}
	delete(now.folders, file)
	return nil
}

// below reports whether anything is in a folder.
func (c *content) below(folder string) bool {
	for other := range c.folders {
		if strings.HasPrefix(other, folder+"/") {
			return true
		}
	}
	for other := range c.files {
		if strings.HasPrefix(other, folder+"/") {
			return true
		}
	}
	return false
}

func (t fakeTree) rename(from, to string) error {
	from, to = name(from), name(to)
	if err := t.change("rename", from+" "+to, false); err != nil {
		return err
	}
	defer t.s.c.mu.Unlock()
	now := t.s.now
	f := now.files[from]
	if f == nil {
		return syscall.ENOENT
	}
	if now.files[to] == nil {
		if err := t.taken(to); err != nil {
			return err
		}
	}
	delete(now.files, from)
	now.files[to] = f
	return nil
}

func (t fakeTree) setTime(file string, when time.Time) error {
	if err := t.change("time", file, false); err != nil {
		return err
	}
	defer t.s.c.mu.Unlock()
	t.s.now.files[name(file)].time = when
	return nil
}

func (t fakeTree) position(file string) (tape.Position, error) {
	if err := t.s.call("position " + file); err != nil {
		return tape.Position{}, err
	}
	t.s.c.mu.Lock()
	defer t.s.c.mu.Unlock()
	return tape.Position{Partition: "b", Block: t.s.now.files[name(file)].block}, nil
}

func (t fakeTree) walk(ctx context.Context, f func(string, fs.FileInfo) error) error {
	if err := t.s.call("walk"); err != nil {
		return err
	}
	t.s.c.mu.Lock()
	now := t.s.now.clone()
	t.s.c.mu.Unlock()
	for _, folder := range slices.Sorted(maps.Keys(now.folders)) {
		if err := f(folder, fakeInfo{name: folder, mode: fs.ModeDir}); err != nil {
			return err
		}
	}
	for _, file := range slices.Sorted(maps.Keys(now.files)) {
		s := now.files[file]
		if err := f(file, fakeInfo{file, 0, s}); err != nil {
			return err
		}
	}
	for _, link := range t.s.l.links {
		if err := f(link, fakeInfo{name: link, mode: fs.ModeSymlink}); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func (t fakeTree) close() error {
	t.s.c.mu.Lock()
	defer t.s.c.mu.Unlock()
	t.s.closed = true
	return nil
}

type fakeInfo struct {
	name string
	mode fs.FileMode
	f    *stored
}

func (i fakeInfo) Name() string       { return path.Base(i.name) }
func (i fakeInfo) Size() int64        { return int64(len(i.f.data)) }
func (i fakeInfo) Mode() fs.FileMode  { return i.mode }
func (i fakeInfo) ModTime() time.Time { return i.f.time }
func (i fakeInfo) IsDir() bool        { return i.mode.IsDir() }
func (i fakeInfo) Sys() any           { return &syscall.Stat_t{Ino: i.f.number} }

type fakeFile struct {
	t    fakeTree
	f    *stored
	name string
}

func (f *fakeFile) Write(p []byte) (int, error) {
	if err := f.t.change("write", f.name, true); err != nil {
		return 0, err
	}
	c := f.t.s.c
	defer c.mu.Unlock()
	if len(f.f.data) == 0 {
		f.f.block = int64(7 + c.used) // any number that grows
	}
	f.t.s.l.wrote = string(p)
	n := len(p)
	if c.capacity > 0 && c.used+n > c.capacity {
		n = c.capacity - c.used
	}
	f.f.data = append(f.f.data, p[:n]...)
	c.used += n
	c.write()
	if n < len(p) {
		return n, syscall.ENOSPC
	}
	return n, nil
}

func (f *fakeFile) ReadAt(p []byte, offset int64) (int, error) {
	if err := f.t.s.call("read " + f.name); err != nil {
		return 0, err
	}
	f.t.s.c.mu.Lock()
	defer f.t.s.c.mu.Unlock()
	n := copy(p, f.f.data[min(int(offset), len(f.f.data)):])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func (f *fakeFile) Close() error { return f.t.s.call("close " + f.name) }
