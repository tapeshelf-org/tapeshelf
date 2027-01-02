package ltfs

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/ltfs/ltfsindex"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/scsi"
)

// identity is what the chip and the beginning of a tape say.
type identity struct {
	tape.Tape
	kind scsi.CartridgeKind
	// doubt is why Content is tape.ContentUnknown, or nil if the drive cannot read the tape at all.
	doubt error
	// settled means that the drive has read everything on which doubt is based, so a second look says the same.
	settled bool
}

// firstBytes is how much of a block identify reads. A label is shorter, and the name of
// the volume is near the beginning of an index.
const firstBytes = 64 << 10

// identify finds out which tape is in the drive, by reading alone. It moves the tape.
//
// It fails only when the drive does not answer or has no tape ready. Everything that
// leaves a doubt about the content makes it tape.ContentUnknown, and never
// tape.ContentBlank: a blank tape is one on which the drive finds the end of the data at
// the beginning of every partition.
func identify(ctx context.Context, dev *scsi.Device, drive tape.Generation, log *slog.Logger) (identity, error) {
	var id identity
	doubt := func(what string, err error) (identity, error) {
		if about := deviceError(err); about != nil {
			return identity{}, about
		}
		log.Warn("the content of the tape stays unknown", "step", what, "err", err)
		id.Content, id.Volume, id.doubt = tape.ContentUnknown, tape.VolumeInfo{}, err
		return id, nil
	}

	chip, err := dev.Cartridge(0)
	if about := deviceError(err); about != nil {
		return identity{}, about
	} else if err != nil {
		// The tape can still be read without its chip.
		log.Warn("the chip in the cartridge cannot be read", "err", err)
		chip = scsi.Cartridge{}
	}
	id.kind, id.Cartridge, id.Label = chip.Kind, chip.Serial, chip.VolumeName

	medium, err := dev.Medium()
	if err != nil {
		return doubt("write protection", err)
	}
	id.WriteProtected = medium.WriteProtected
	generation := medium.Generation
	if generation == "" {
		generation = chip.Generation
	}
	id.Generation, id.Variant = tapeGeneration(generation, drive), variant(generation, chip.Kind)
	if !drive.Reads(id.Generation) {
		return id, nil
	}

	content := beginning{ctx: ctx, dev: dev, log: log}
	id.Content, err = content.read()
	if ctx.Err() != nil {
		return identity{}, ctx.Err()
	}
	if about := deviceError(err); about != nil {
		return identity{}, about
	}
	if !content.asked {
		if about := content.askEnd(); about != nil {
			return identity{}, about
		}
	}
	id.End = wholeEnd(content.ends)
	if id.End == tape.EndMissing && err == nil && id.Content == tape.ContentBlank {
		// The drive has just found the end at the beginning of every partition. The documents of the
		// drives call the same answer an unknown capacity, and a new tape must not be refused for it.
		log.Info("the drive does not say how much is on the tape, but it finds the end of the data at its beginning")
		id.End = tape.EndUnknown
	}
	standsIn := false // the index of the data partition, for the one of the index partition
	if content.lost || (err != nil || id.Content != tape.ContentVolume) && id.End != tape.EndMarked && content.uuid != "" {
		// The label is there, and the index behind it is not. No ordinary tape comes here.
		name, about := content.nameOfData(chip.Attributes)
		if ctx.Err() != nil {
			return identity{}, ctx.Err()
		}
		if device := deviceError(about); device != nil {
			return identity{}, device
		}
		if about == nil {
			log.Warn("the index partition has lost its index, as after an unmount that was cut off; the data partition has one", "end_of_data", id.End, "err", err)
			id.Content, content.name, err, standsIn = tape.ContentVolume, name, nil, true
		} else {
			log.Warn("no index says which volume is on the tape", "label", content.uuid, "err", about)
			switch {
			case err != nil:
				err = fmt.Errorf("%w; the index of the data partition cannot take its place: %w", err, about)
			case id.End == tape.EndMissing:
				// The label says that it is a volume, and a power cut can take the index. Nothing more is read.
				err, id.settled = fmt.Errorf("the tape has no end of data, and no index that can be trusted: %w", about), true
			case !content.lost:
				// Something else is where the index should be.
			default:
				// A volume that somebody has used is no foreign data only because its index is not proved.
				unfinished, failed := content.unfinished()
				if ctx.Err() != nil {
					return identity{}, ctx.Err()
				}
				if device := deviceError(failed); device != nil {
					return identity{}, device
				}
				if !unfinished {
					err = fmt.Errorf("the index partition has no index, and the one of the data partition cannot take its place: %w", cmp.Or(failed, about))
				}
			}
		}
	}
	if err != nil {
		if id.End == tape.EndMissing {
			id.LabelUUID = content.uuid
		}
		return doubt("beginning of the tape", err)
	}
	if id.Content != tape.ContentVolume {
		return id, nil
	}
	id.Volume = tape.VolumeInfo{UUID: content.uuid, Name: content.name}
	// Another program may have formatted the tape without a serial.
	if serial.MatchString(content.volser) {
		id.Volume.Barcode = content.volser + id.MediaID()
		if strings.HasPrefix(chip.Barcode, content.volser) && barcode.MatchString(chip.Barcode) {
			id.Volume.Barcode = chip.Barcode
		}
	}

	other, err := dev.Attributes(1)
	if about := deviceError(err); about != nil {
		return identity{}, about
	}
	// LTFS decides the same way whether it can mount the volume without a change; see ltfs_mount in
	// libltfs/ltfs.c. The chip may have missed that the index was lost.
	id.Unmounted = !standsIn && unmounted(content.uuid, chip.Attributes, other, content.indexPartition)
	return id, nil
}

// wholeEnd returns what the ends of all partitions say about the tape.
func wholeEnd(ends []scsi.End) tape.End {
	switch {
	case slices.Contains(ends, scsi.EndMissing):
		return tape.EndMissing
	case len(ends) == 0 || slices.Contains(ends, scsi.EndUnknown):
		return tape.EndUnknown
	}
	return tape.EndMarked
}

var barcode = regexp.MustCompile(`^[A-Z0-9]{6}(L[5-9]|M8|[LP]A)$`)

// tapeGeneration returns the generation of a tape for tape.Generation. An LTO-7
// cartridge that was initialized as M8 belongs to LTO-8 drives alone.
func tapeGeneration(g scsi.Generation, drive tape.Generation) tape.Generation {
	if g == scsi.LTOM8 {
		if drive == 8 {
			return 8
		}
		return 0
	}
	return generation(g)
}

func generation(g scsi.Generation) tape.Generation {
	var n int
	if _, err := fmt.Sscanf(string(g), "LTO-%d", &n); err != nil {
		return 0
	}
	return tape.Generation(n)
}

func variant(g scsi.Generation, kind scsi.CartridgeKind) tape.Variant {
	switch {
	case kind == scsi.KindWORM:
		return tape.VariantWORM
	case g == scsi.LTOM8:
		return tape.VariantM8
	case g == scsi.LTOP10:
		return tape.VariantP
	}
	return tape.Ordinary
}

// identifyIncompatible says what the chip knows about a cartridge that the drive cannot use.
func identifyIncompatible(dev *scsi.Device, drive tape.Generation, log *slog.Logger) (identity, error) {
	chip, err := dev.Cartridge(0)
	if about := deviceError(err); about != nil {
		return identity{}, about
	} else if err != nil {
		log.Warn("the chip in the cartridge cannot be read", "err", err)
		chip = scsi.Cartridge{}
	}
	return identity{kind: chip.Kind, Tape: tape.Tape{Cartridge: chip.Serial, Label: chip.VolumeName,
		Generation: tapeGeneration(chip.Generation, drive), Variant: variant(chip.Generation, chip.Kind)}}, nil
}

// beginning reads what is at the beginning of each partition. docs/tape-format.md and
// the LTFS Format Specification 2.4 have the layout:
//
//	block 0  the label VOL1, 80 bytes
//	      1  a file mark
//	      2  the label of LTFS, as XML
//	      3  a file mark, and another one
//	      5  an index, as XML
type beginning struct {
	ctx context.Context
	dev *scsi.Device
	log *slog.Logger

	// ends is what the drive says about the end of the data of each partition, once asked is true.
	ends  []scsi.End
	asked bool

	volser, uuid, name string
	indexPartition     int
	// lost is true if the drive finds the end of the data where the index partition should have its index, or
	// says that this partition has no end.
	lost bool
}

// read returns an error for everything that it does not understand or cannot read.
func (b *beginning) read() (tape.Content, error) {
	partitions, err := b.dev.Partitions()
	if err != nil {
		return 0, err
	}
	first, err := b.blockZero(0)
	switch {
	case errors.Is(err, scsi.ErrEndOfData):
		for p := 1; p < partitions; p++ {
			_, err := b.blockZero(p)
			if err == nil || errors.Is(err, scsi.ErrFilemark) {
				return tape.ContentOther, nil
			}
			if !errors.Is(err, scsi.ErrEndOfData) {
				return 0, err
			}
		}
		return tape.ContentBlank, nil
	case errors.Is(err, scsi.ErrFilemark):
		return tape.ContentOther, nil
	case err != nil:
		return 0, err
	}

	var ok bool
	if b.volser, ok = parseVOL1(first); !ok || partitions != 2 {
		return tape.ContentOther, nil
	}
	// A format that was interrupted ends somewhere in the rest.
	label, err := b.afterFilemarks()
	if err == nil {
		ok = b.parseLabel(label)
	}
	var index []byte
	if err == nil && ok {
		if err := b.askEnd(); err != nil {
			return 0, err
		}
		// Behind the label of an index partition without an end, nobody knows which index is the last one, and
		// looking for it can take long: see "A power cut during the unmount" in the comment of the package.
		if b.indexPartition == 0 && len(b.ends) > 0 && b.ends[0] == scsi.EndMissing {
			b.lost = true
			return tape.ContentOther, nil
		}
		index, err = b.afterFilemarks()
		b.lost = errors.Is(err, scsi.ErrEndOfData)
	}
	if errors.Is(err, scsi.ErrEndOfData) || err == nil && (!ok || !b.parseIndex(index)) {
		return tape.ContentOther, nil
	}
	return tape.ContentVolume, err
}

// askEnd asks the drive whether each partition has its end of data. Call it after the tape has moved, because the
// drive may complete then what it has written. The error is one of the drive as a whole; any other leaves the
// answer unknown.
func (b *beginning) askEnd() error {
	ends, err := b.dev.EndOfData()
	if about := deviceError(err); about != nil {
		return about
	}
	if err != nil {
		b.log.Warn("the drive does not tell whether the tape has its end of data", "err", err)
	}
	b.ends, b.asked = ends, true
	return nil
}

func (b *beginning) blockZero(partition int) ([]byte, error) {
	if err := b.ctx.Err(); err != nil {
		return nil, err
	}
	if err := b.dev.Locate(uint8(partition), 0); err != nil {
		return nil, err
	}
	return b.dev.ReadBlock(firstBytes)
}

// afterFilemarks returns the next block that is no file mark.
func (b *beginning) afterFilemarks() (block []byte, err error) {
	for range 3 {
		if err := b.ctx.Err(); err != nil {
			return nil, err
		}
		if block, err = b.dev.ReadBlock(firstBytes); !errors.Is(err, scsi.ErrFilemark) {
			return block, err
		}
	}
	return nil, err
}

// nameOfData returns the name of the volume from the index of the data partition, for a tape whose index
// partition has the label and no index. It takes only the index that openDirect takes; see standIn. It reads
// one block of it: that the index is complete is what the chip says, because LTFS notes an index only after
// its file mark. first are the attributes of partition 0.
func (b *beginning) nameOfData(first scsi.Attributes) (string, error) {
	second, err := b.dev.Attributes(1)
	if err != nil {
		return "", err
	}
	note, err := standIn(b.uuid, first, second, b.indexPartition)
	if err = cmp.Or(err, b.ctx.Err()); err != nil {
		return "", err
	}
	if err := b.dev.Locate(uint8(1-b.indexPartition), note.Block); err != nil {
		return "", err
	}
	block, err := b.dev.ReadBlock(firstBytes)
	if err != nil {
		return "", err
	}
	index, err := ltfsindex.Beginning(block)
	switch {
	case err != nil:
		return "", err
	case index.UUID != b.uuid:
		return "", fmt.Errorf("the index of the data partition belongs to the volume %q", index.UUID)
	case index.Generation != note.Generation:
		return "", fmt.Errorf("the index of the data partition has the generation %d, and the chip says %d", index.Generation, note.Generation)
	}
	return index.Name, nil
}

// unfinished reports whether the data partition ends behind its first index, so nobody has used the volume
// yet. mkltfs leaves that if it is cut off before the index of the index partition, because it writes the
// data partition first (ltfs_format_tape in libltfs/ltfs.c). That index is in block 5, as in the index
// partition, and a file mark follows.
func (b *beginning) unfinished() (bool, error) {
	if err := b.ctx.Err(); err != nil {
		return false, err
	}
	err := b.dev.Locate(uint8(1-b.indexPartition), 7)
	if err == nil {
		_, err = b.dev.ReadBlock(firstBytes)
	}
	switch {
	case errors.Is(err, scsi.ErrEndOfData):
		return true, nil
	case errors.Is(err, scsi.ErrFilemark):
		return false, nil
	}
	return false, err
}

// parseVOL1 returns the serial in the first label of an LTFS tape.
func parseVOL1(b []byte) (volser string, ok bool) {
	if len(b) < 80 || string(b[:4]) != "VOL1" || string(b[24:28]) != "LTFS" {
		return "", false
	}
	return string(b[4:10]), true
}

func (b *beginning) parseLabel(content []byte) bool {
	label, err := ltfsindex.ParseLabel(content)
	if err != nil || !uuidPattern.MatchString(label.UUID) {
		return false
	}
	b.uuid = label.UUID
	if label.Partition != label.Index {
		b.indexPartition = 1
	}
	return true
}

// parseIndex takes the name of the volume from the beginning of an index.
func (b *beginning) parseIndex(content []byte) bool {
	index, err := ltfsindex.Beginning(content)
	b.name = index.Name
	return err == nil && index.UUID == b.uuid
}

// unmounted reports whether the chip says that both partitions have the last index and
// that nothing was written after it. parts are the attributes of partitions 0 and 1.
func unmounted(uuid string, first, second scsi.Attributes, indexPartition int) bool {
	change := first.Uint(scsi.AttrVolumeChange)
	index, ok0 := first.Coherency()
	data, ok1 := second.Coherency()
	if indexPartition == 1 {
		index, data = data, index
	}
	return ok0 && ok1 && change.Known && change.N != 0 && change.N != 0xFFFFFFFF &&
		index.UUID == uuid && data.UUID == uuid &&
		index.VolumeChange == change.N && data.VolumeChange == change.N &&
		index.Generation >= data.Generation
}

// deviceError translates an error that concerns the drive as a whole or the presence of
// a tape. It returns nil for one that concerns only the command. The news of a drive
// (scsi.ErrUnitAttention, scsi.ErrDeferred) keep their kind: the caller asks again.
func deviceError(err error) error {
	wrap := func(kind error) error { return fmt.Errorf("%w: %w", kind, err) }
	switch {
	case err == nil:
		return nil
	case scsi.InUse(err), errors.Is(err, scsi.ErrReserved): // the second by another computer
		return wrap(tape.ErrInUse)
	case errors.Is(err, scsi.ErrBusy), errors.Is(err, scsi.ErrMoving):
		return wrap(tape.ErrBusy)
	case errors.Is(err, scsi.ErrNoDevice), errors.Is(err, scsi.ErrTimeout), errors.Is(err, scsi.ErrTransport):
		return wrap(tape.ErrDriveGone)
	case errors.Is(err, scsi.ErrNotReady):
		return wrap(tape.ErrNoTape)
	case errors.Is(err, scsi.ErrUnitAttention), errors.Is(err, scsi.ErrDeferred),
		errors.Is(err, scsi.ErrPermission), errors.Is(err, scsi.ErrUnsupported), errors.Is(err, scsi.ErrNotSG):
		return err
	}
	return nil
}
