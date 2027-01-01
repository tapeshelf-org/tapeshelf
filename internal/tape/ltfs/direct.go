package ltfs

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"sync"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/ltfs/ltfsindex"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/scsi"
)

// directVolume is a volume that is read with SCSI commands alone, without a program of LTFS. It
// implements tape.Volume for a tape without an end of data; see "A tape without an end of data" in the
// comment of the package. It sends only INQUIRY, TEST UNIT READY, MODE SENSE, LOG SENSE, READ ATTRIBUTE,
// LOCATE and READ, and moves the tape only to blocks that its index names, or to blocks before them.
//
// It keeps the device open until Unmount, so nothing else can move the tape.
type directVolume struct {
	info   tape.VolumeInfo
	usage  tape.Usage
	log    *slog.Logger
	files  []ltfsindex.File // in the order of List
	byPath map[string]int
	blocks *ltfsindex.Tape
	// leave gives the device back. good means that the tape in the drive is still the one that was
	// mounted.
	leave func(good bool) error

	// head holds one value. Who takes it out may use the device.
	head chan *head

	mu    sync.Mutex
	busy  bool // a file is open, or a method runs
	ended bool
	gone  error // why not even reading works any more
}

var _ driveVolume = (*directVolume)(nil)

// Located is one LOCATE of a volume that is read without LTFS.
type Located struct {
	Partition uint8
	Block     uint64
	Took      time.Duration
	Err       error
}

// OpenWithoutLTFS reads the volume of the tape in a drive with SCSI commands alone. It is for tapeshelf
// lab, which can read any tape in this way to measure it. The application uses a Drive, which
// reads only a tape without an end of data like this. A tape must be ready, and the device must stay open
// until Unmount. located is called after each LOCATE, if it is not nil.
func OpenWithoutLTFS(ctx context.Context, dev *scsi.Device, log *slog.Logger, located func(Located)) (tape.Volume, error) {
	v, err := openDirect(ctx, dev, log, located)
	if err != nil {
		return nil, err // not v, which would be an interface that is not nil
	}
	return v, nil
}

// openDirect reads the last index of the index partition, or the one of the data partition that can take its
// place; see standIn. The caller sets leave.
func openDirect(ctx context.Context, dev *scsi.Device, log *slog.Logger, located func(Located)) (*directVolume, error) {
	h := &head{ctx: ctx, dev: dev, log: log, located: located}
	label, blocks, index, err := h.volume()
	if err != nil {
		err, _ = directError(err)
		return nil, fmt.Errorf("read the tape without LTFS, which changes nothing on it: %w", err)
	}
	v := &directVolume{info: tape.VolumeInfo{UUID: index.UUID, Name: index.Name}, log: log, byPath: map[string]int{},
		blocks: blocks, leave: func(bool) error { return nil }, head: make(chan *head, 1)}
	v.head <- h
	for _, f := range index.Files {
		if f.Path == unfinished { // see mountedVolume.readFiles
			continue
		}
		v.byPath[f.Path] = len(v.files)
		v.files = append(v.files, f)
	}
	if chip, err := dev.Cartridge(1 - indexPartition(label)); err == nil {
		capacity, free := int64(chip.CapacityMiB.N)<<20, int64(chip.RemainingMiB.N)<<20
		v.usage = tape.Usage{Capacity: capacity, Free: min(free, capacity)}
	} else if about, _ := directError(err); !errors.Is(about, tape.ErrMedia) {
		return nil, about
	} else {
		log.Warn("the chip does not say how large the tape is", "err", err)
	}
	log.Info("reading the tape without LTFS", "index", index.Generation, "written", index.Time, "files", len(v.files))
	return v, nil
}

// directError turns the error of a command into one of package tape. final means that the volume is lost.
// The news of a drive are final too: after a reset or another tape, nobody knows where the tape is.
func directError(err error) (_ error, final bool) {
	switch about := deviceError(err); {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded), errors.Is(err, tape.ErrMedia):
		return err, false
	case news(err):
		return fmt.Errorf("%w: %w", tape.ErrDriveGone, err), true
	case about != nil:
		return about, errors.Is(about, tape.ErrDriveGone) || errors.Is(about, tape.ErrNoTape)
	}
	return fmt.Errorf("%w: %w", tape.ErrMedia, err), false
}

// indexPartition returns the number of the index partition. label is the one of partition 0.
func indexPartition(label ltfsindex.Label) uint8 {
	if label.Partition == label.Index {
		return 0
	}
	return 1
}

func (v *directVolume) Info() tape.VolumeInfo { return v.info }

// begin reserves the volume, as mountedVolume.begin does.
func (v *directVolume) begin(changes bool) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := v.usable(); err != nil {
		return err
	}
	if v.busy {
		return tape.ErrBusy
	}
	if changes {
		return tape.ErrReadOnly
	}
	v.busy = true
	return nil
}

// usable needs mu.
func (v *directVolume) usable() error {
	if v.ended {
		return tape.ErrUnmounted
	}
	return v.gone
}

func (v *directVolume) end() {
	v.mu.Lock()
	v.busy = false
	v.mu.Unlock()
}

func (v *directVolume) lost() error {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.gone
}

// askDrive does nothing: a question between two blocks is for a tape that LTFS has mounted.
func (v *directVolume) askDrive(context.Context) {}

// do runs commands for the tape. When ctx ends first, do returns, and the command that runs goes on: a
// LOCATE takes up to some minutes. The next do waits for it. So what f uses must not be used by
// anybody else after an error of ctx.
func (v *directVolume) do(ctx context.Context, f func() error) error {
	var h *head
	select {
	case h = <-v.head:
	case <-ctx.Done():
		return ctx.Err()
	}
	_, err := call(ctx, func() (struct{}, error) {
		defer func() { v.head <- h }()
		if err := v.lost(); err != nil {
			return struct{}{}, err
		}
		h.ctx = ctx
		err := f()
		if err == nil {
			return struct{}{}, nil
		}
		err, final := directError(err)
		if final {
			v.log.Error("the mounted volume is lost", "volume", v.info.Name, "err", err)
			v.mu.Lock()
			v.gone = err
			v.mu.Unlock()
		}
		return struct{}{}, err
	})
	return err
}

// Usage implements tape.Volume, with what the chip said at the mount.
func (v *directVolume) Usage() (tape.Usage, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.usage, v.usable()
}

func (v *directVolume) List(ctx context.Context) ([]tape.File, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := cmp.Or(ctx.Err(), v.usable()); err != nil {
		return nil, err
	}
	files := make([]tape.File, len(v.files))
	for i, f := range v.files {
		files[i] = f.File
	}
	return files, nil
}

func (v *directVolume) Stat(name string) (tape.File, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := v.usable(); err != nil {
		return tape.File{}, err
	}
	f, err := v.find(name)
	return f.File, err
}

func (v *directVolume) find(name string) (ltfsindex.File, error) {
	if i, ok := v.byPath[name]; ok {
		return v.files[i], nil
	}
	return ltfsindex.File{}, fmt.Errorf("%s: %w", name, fs.ErrNotExist)
}

func (v *directVolume) Create(_ context.Context, name string, _ time.Time) (tape.FileWriter, error) {
	return nil, cmp.Or(validate(name), v.begin(true))
}

func (v *directVolume) Remove(string) error { return v.begin(true) }

func (v *directVolume) Rename(_, to string) error { return cmp.Or(validate(to), v.begin(true)) }

func (v *directVolume) SetLabel(string) error { return v.begin(true) }

// Sync has nothing to write.
func (v *directVolume) Sync() error {
	if err := v.begin(false); err != nil {
		return err
	}
	v.end()
	return nil
}

// Open implements tape.Volume. The tape moves only when the reader is read.
func (v *directVolume) Open(ctx context.Context, name string, offset, length int64) (io.ReadCloser, error) {
	if err := v.begin(false); err != nil {
		return nil, err
	}
	f, err := v.find(name)
	if err = cmp.Or(err, ctx.Err()); err == nil {
		var content io.Reader
		if content, err = v.blocks.Open(f, offset, length); err == nil {
			return &directReader{v: v, ctx: ctx, content: content}, nil
		}
	}
	v.end()
	return nil, err
}

// Unmount implements tape.Volume. It sends nothing to the drive.
func (v *directVolume) Unmount() error {
	v.mu.Lock()
	if v.ended {
		v.mu.Unlock()
		return nil
	}
	if v.busy {
		v.mu.Unlock()
		return tape.ErrBusy
	}
	v.busy = true
	v.mu.Unlock()

	<-v.head // after the last command, which a context may have left behind
	gone := v.lost()
	err := v.leave(gone == nil)
	v.mu.Lock()
	defer v.mu.Unlock()
	v.ended = true
	if errors.Is(gone, tape.ErrDriveGone) { // as with LTFS
		err = errors.Join(gone, err)
	}
	return err
}

// directReader reads a range of a file.
type directReader struct {
	v       *directVolume
	ctx     context.Context
	content io.Reader
	buffer  []byte
	rest    []byte // the part of buffer that nobody has read yet
	err     error  // what comes after rest; it stays
	closed  bool
}

func (r *directReader) Read(p []byte) (int, error) {
	if r.closed {
		return 0, fs.ErrClosed
	}
	r.v.mu.Lock()
	err := r.v.usable()
	r.v.mu.Unlock()
	if err = cmp.Or(err, r.ctx.Err()); err != nil {
		return 0, err
	}
	if len(p) == 0 {
		return 0, nil
	}
	if len(r.rest) == 0 && r.err == nil {
		r.fill()
	}
	if len(r.rest) == 0 {
		return 0, r.err
	}
	n := copy(p, r.rest)
	r.rest = r.rest[n:]
	return n, nil
}

// fill reads ahead, into a buffer that belongs to the reader, because a command may go on after ctx has
// ended.
func (r *directReader) fill() {
	if r.buffer == nil {
		r.buffer = make([]byte, transfer)
	}
	n, end := 0, error(nil)
	err := r.v.do(r.ctx, func() (err error) {
		for n < len(r.buffer) && err == nil {
			var more int
			more, err = r.content.Read(r.buffer[n:])
			n += more
		}
		if err == io.EOF {
			end, err = io.EOF, nil
		}
		return err
	})
	if r.ctx.Err() != nil {
		r.err = r.ctx.Err() // and the command may still run, so n and end are not for us
		return
	}
	r.rest, r.err = r.buffer[:n], cmp.Or(err, end)
}

func (r *directReader) Close() error {
	if !r.closed {
		r.closed = true
		r.v.end()
	}
	return nil
}

// head moves the tape and reads it. It is the ltfsindex.Source of a directVolume.
type head struct {
	dev     *scsi.Device
	log     *slog.Logger
	located func(Located)
	ctx     context.Context // of the call that uses the head

	// at is the block that the drive reads next, if it is known, and read the last one that it has read.
	at, read *spot
}

type spot struct {
	partition uint8
	block     uint64
}

// Locate implements ltfsindex.Source. It reads over a short way forward, because the drive would stop the
// tape for a LOCATE. If the drive does not find a block because of a damaged place, reading towards it is
// tried once, when that does not take longer than such a LOCATE.
func (h *head) Locate(partition uint8, block uint64) error {
	to := spot{partition, block}
	from := h.read
	if h.within(h.at, to, readOver) {
		err := h.forward(to)
		if !damaged(err) {
			return err
		}
		from = nil // that was the try
	}
	err := h.locate(to)
	if !damaged(err) || !h.within(from, to, readToward) {
		return err
	}
	h.log.Warn("the drive does not find a place on the tape; reading towards it", "partition", partition, "block", block, "from", from.block, "err", err)
	again := h.locate(*from)
	if again == nil {
		again = h.forward(to)
	}
	if damaged(again) {
		return err
	}
	return again
}

// damaged reports whether a command has failed for a reason that is in one place of the tape.
func damaged(err error) bool {
	if err == nil {
		return false
	}
	about, final := directError(err)
	return !final && errors.Is(about, tape.ErrMedia)
}

// within reports whether the way from one block to another is forward and not too long.
func (h *head) within(from *spot, to spot, most uint64) bool {
	return from != nil && from.partition == to.partition && from.block <= to.block && to.block-from.block <= most
}

// locate sends the command.
func (h *head) locate(to spot) error {
	if err := h.ctx.Err(); err != nil {
		return err
	}
	h.at = nil
	begun := time.Now()
	err := h.dev.Locate(to.partition, to.block)
	took := time.Since(begun)
	h.log.Debug("moved the tape", "partition", to.partition, "block", to.block, "took", took, "err", err)
	if h.located != nil {
		h.located(Located{to.partition, to.block, took, err})
	}
	if err == nil {
		h.at = &to
	}
	return err
}

// forward reads up to a block, which ReadBlock returns next. File marks are on the way.
func (h *head) forward(to spot) error {
	for h.at.block < to.block {
		if _, err := h.ReadBlock(firstBytes); err != nil && !errors.Is(err, scsi.ErrFilemark) {
			return err
		}
	}
	return nil
}

// ReadBlock implements ltfsindex.Source.
func (h *head) ReadBlock(limit int) ([]byte, error) {
	if err := h.ctx.Err(); err != nil {
		return nil, err
	}
	block, err := h.dev.ReadBlock(limit)
	if err != nil && !errors.Is(err, scsi.ErrFilemark) {
		h.at = nil
		return nil, err
	}
	if h.at != nil {
		h.read = new(*h.at)
		h.at = &spot{h.at.partition, h.at.block + 1}
	}
	return block, err
}

// volume finds the last index of the index partition. If that has lost it, as after a power cut during an
// unmount, the one of the data partition takes its place, if the chip proves that it may.
func (h *head) volume() (label ltfsindex.Label, blocks *ltfsindex.Tape, index *ltfsindex.Index, err error) {
	fail := func(err error) (ltfsindex.Label, *ltfsindex.Tape, *ltfsindex.Index, error) {
		return ltfsindex.Label{}, nil, nil, err
	}
	b := beginning{ctx: h.ctx, dev: h.dev}
	var content []byte
	if _, err = b.blockZero(0); err == nil {
		content, err = b.afterFilemarks()
	}
	if err != nil {
		return fail(fmt.Errorf("the label: %w", err))
	}
	if label, err = ltfsindex.ParseLabel(content); err != nil {
		return fail(err)
	}
	if blocks, err = ltfsindex.NewTape(h, label); err != nil {
		return fail(err)
	}
	index, lost := h.ofIndexPartition(label)
	switch {
	case lost == nil:
		return label, blocks, index, nil
	case errors.Is(lost, errRefused) || !damaged(lost):
		return fail(lost)
	}
	h.log.Warn("the index partition has no index that can be used; looking for the one of the data partition", "err", lost)
	if index, err = h.ofDataPartition(label); err != nil {
		if !damaged(err) {
			return fail(err)
		}
		h.log.Error("the index of the data partition cannot take its place", "err", err)
		return fail(fmt.Errorf("%w; the index of the data partition cannot take its place: %w", lost, err))
	}
	return label, blocks, index, nil
}

// errRefused means that the last index was read and contradicts itself. Then no other index is taken.
var errRefused = errors.New("cannot be used, and an older one may not have all files")

// ofIndexPartition returns the last index of the index partition.
func (h *head) ofIndexPartition(label ltfsindex.Label) (*ltfsindex.Index, error) {
	partition := indexPartition(label)
	ends, err := h.dev.EndOfData()
	if deviceError(err) != nil {
		return nil, err
	}
	end := scsi.EndUnknown
	if int(partition) < len(ends) {
		end = ends[partition]
	}
	if end == scsi.EndMissing {
		return nil, fmt.Errorf("%w: the index partition has no end of data, so nobody knows which index is its last one", tape.ErrMedia)
	}

	found, err := h.named(label, partition, end)
	if found == nil && err == nil {
		found, err = h.lastIndex(label, spot{partition, 3}, false)
	}
	switch {
	case err != nil:
		return nil, fmt.Errorf("look for the last index of the index partition: %w", err)
	case found == nil:
		return nil, fmt.Errorf("%w: the index partition has no complete index", tape.ErrMedia)
	case found.refused != nil:
		return nil, fmt.Errorf("%w: the last complete index of the index partition, at block %d, %w: %w",
			tape.ErrMedia, found.block, errRefused, found.refused)
	}
	return found.index, nil
}

// ofDataPartition returns the index of the data partition that the chip names, if it may take the place of the
// one that the index partition has lost. It reads that index and the file mark behind it, and nothing else.
func (h *head) ofDataPartition(label ltfsindex.Label) (*ltfsindex.Index, error) {
	var chip [2]scsi.Attributes
	for p := range chip {
		var err error
		if chip[p], err = h.dev.Attributes(uint8(p)); err != nil {
			return nil, fmt.Errorf("read the chip: %w", err)
		}
	}
	note, err := standIn(label.UUID, chip[0], chip[1], int(indexPartition(label)))
	if err != nil {
		return nil, err
	}
	index, err := h.indexAt(label, spot{1 - indexPartition(label), note.Block})
	if err != nil {
		return nil, fmt.Errorf("the one at block %d: %w", note.Block, err)
	}
	if index.Generation != note.Generation {
		return nil, fmt.Errorf("the one at block %d has the generation %d, and the chip says %d", note.Block, index.Generation, note.Generation)
	}
	h.log.Warn("taking the index of the data partition, which LTFS has written before it touched the index partition; it can also have files of the interrupted session",
		"block", note.Block, "index", index.Generation, "written", index.Time)
	return index, nil
}

// standIn returns what the chip says about the last index of the data partition, if that index has every file
// of the last proper unmount. Otherwise the error says why nobody knows that. first and second are the
// attributes of partitions 0 and 1.
//
// At an unmount, LTFS writes the index of the data partition, notes it in the chip, and only then overwrites
// the one of the index partition; see "A power cut during the unmount" in the comment of the package. So
// after a cut in there, the chip names a newer index for the data partition. If both are the same one, the
// unmount was complete, or the chip has missed what came later; only the volume change reference tells. After
// a cut it may differ for the newer index too, because the index partition was written since.
func standIn(uuid string, first, second scsi.Attributes, indexPartition int) (scsi.Coherency, error) {
	change := first.Uint(scsi.AttrVolumeChange)
	index, ok := first.Coherency()
	data, named := second.Coherency()
	if indexPartition == 1 {
		index, ok, data, named = data, named, index, ok
	}
	var why error
	switch {
	case !named || data.UUID != uuid:
		why = errors.New("the chip does not name one of this volume")
	case !ok || index.UUID != uuid:
		why = errors.New("the chip does not say which index the last unmount has written, so files could be missing")
	case data.Generation < index.Generation:
		why = fmt.Errorf("the chip names the generation %d, and the last unmount has written %d, so files could be missing", data.Generation, index.Generation)
	case data.Generation == index.Generation && (!change.Known || change.N != data.VolumeChange || change.N != index.VolumeChange):
		why = errors.New("the tape was written after the last note in the chip, so files could be missing")
	}
	return data, why
}

// indexAt reads the index that begins at a block. It reads nothing behind its file mark, and stops at the first
// block if that is no index.
func (h *head) indexAt(label ltfsindex.Label, at spot) (*ltfsindex.Index, error) {
	if err := h.locate(at); err != nil {
		return nil, err
	}
	part := &part{h: h, limit: label.BlockSize, block: at.block}
	part.fill()
	if !part.isIndex() {
		if part.end != nil && !errors.Is(part.end, scsi.ErrFilemark) {
			return nil, part.end
		}
		return nil, errors.New("there is no index")
	}
	index, err := ltfsindex.Parse(part, label)
	if err == nil && part.end == nil {
		part.fill()
	}
	switch {
	case part.end != nil && !errors.Is(part.end, scsi.ErrFilemark):
		return nil, part.end
	case err != nil:
		return nil, err
	case part.end == nil:
		return nil, errors.New("no file mark ends it")
	}
	return index, nil
}

// foundIndex is a complete index, which a file mark ends.
type foundIndex struct {
	block   uint64
	index   *ltfsindex.Index
	refused error // why index is nil
}

// named begins at the index that LTFS has noted in the chip, which spares all older ones. It
// returns nil if the chip is no help. The chip can be older than the tape, so it goes on from there, but
// only if the drive says that the partition has an end. It can take the drive minutes to find out otherwise.
func (h *head) named(label ltfsindex.Label, partition uint8, end scsi.End) (*foundIndex, error) {
	attributes, err := h.dev.Attributes(partition)
	if deviceError(err) != nil {
		return nil, err
	}
	note, ok := attributes.Coherency()
	if !ok || note.UUID != label.UUID {
		return nil, nil
	}
	alone := end != scsi.EndMarked
	found, err := h.lastIndex(label, spot{partition, note.Block}, alone)
	if deviceError(err) != nil || h.ctx.Err() != nil {
		return nil, cmp.Or(err, h.ctx.Err())
	}
	if err != nil || found == nil || alone && (found.index == nil || found.index.Generation != note.Generation) {
		h.log.Warn("the last index is not where the chip says; reading the index partition from its beginning", "block", note.Block, "err", err)
		return nil, nil
	}
	return found, nil
}

// lastIndex reads from a place to the end of the partition and returns the last complete index, or nil. With
// first it returns the first one and reads nothing behind it.
func (h *head) lastIndex(label ltfsindex.Label, from spot, first bool) (*foundIndex, error) {
	if err := h.locate(from); err != nil {
		return nil, err
	}
	var last *foundIndex
	for {
		part := &part{h: h, limit: label.BlockSize, block: h.at.block}
		part.fill()
		// LTFS can keep files in this partition too, if it is told to.
		if part.isIndex() {
			found := &foundIndex{block: part.block}
			found.index, found.refused = ltfsindex.Parse(part, label)
			part.skip()
			if errors.Is(part.end, scsi.ErrFilemark) {
				last = found
			}
		}
		part.skip()
		switch {
		case errors.Is(part.end, scsi.ErrEndOfData):
			return last, nil
		case !errors.Is(part.end, scsi.ErrFilemark):
			return nil, part.end
		case first && last != nil:
			return last, nil
		}
	}
}

// part reads the blocks up to the next file mark.
type part struct {
	h     *head
	limit int
	block uint64 // the first one
	rest  []byte
	end   error // what came in place of a block
}

func (p *part) fill() {
	p.rest, p.end = p.h.ReadBlock(p.limit)
}

// isIndex looks at the first block.
func (p *part) isIndex() bool {
	return bytes.Contains(p.rest[:min(len(p.rest), 1<<10)], []byte("<ltfsindex"))
}

func (p *part) skip() {
	for p.end == nil {
		p.fill()
	}
}

func (p *part) Read(b []byte) (int, error) {
	for len(p.rest) == 0 && p.end == nil {
		p.fill()
	}
	switch {
	case len(p.rest) > 0:
		n := copy(b, p.rest)
		p.rest = p.rest[n:]
		return n, nil
	case errors.Is(p.end, scsi.ErrFilemark), errors.Is(p.end, scsi.ErrEndOfData):
		return 0, io.EOF
	}
	return 0, p.end
}
