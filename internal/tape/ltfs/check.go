package ltfs

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// CheckResult is what ltfsck found. UUID and Serial are also set with the error
// tape.ErrNeedsRepair.
type CheckResult struct {
	UUID   string
	Serial string // the first six characters of the barcode
	// Indexes are the indexes on the tape, the newest first. The newest one is on
	// the tape twice if it was unmounted properly, once on each partition.
	Indexes []Index
}

// Index is a state of the volume that is recorded on the tape.
type Index struct {
	Generation uint64
	Time       time.Time
	Position   tape.Position
}

// Check reads the volume without a repair and lists its indexes. It returns
// tape.ErrNeedsRepair when there is something after the last index, and
// tape.ErrNoEnd when the end of the data is not marked.
//
// It is the ltfsck mode that changes the least, not one that never writes: if
// the last session ended after the index on the data partition, LTFS copies that
// index to the index partition. It goes back over the whole data partition, so a
// tape with many indexes takes long. An interruption does no harm.
func (d *Device) Check(ctx context.Context) (CheckResult, error) {
	// 11005I is "Mounting the volume", printed before LTFS looks for something to
	// repair.
	p, err := d.run(ctx, "11005I", "ltfsck", append(d.backendArgs(), "--list-rollback-points", d.name)...)
	if err != nil {
		return CheckResult{}, err
	}
	messages := p.all()
	result := CheckResult{UUID: uuidPattern.FindString(field(messages, "16025I")), Serial: field(messages, "16024I")}
	if p.status() != 0 {
		if ctx.Err() != nil {
			return CheckResult{}, p.interrupted(ctx)
		}
		return result, p.endedByOthers()
	}
	output, err := os.ReadFile(d.path(outputFile))
	if err != nil {
		return result, err
	}
	result.Indexes, err = parseIndexes(string(output), partitionIDs(messages))
	return result, err
}

// RepairMode says how far Repair may go.
type RepairMode int

const (
	// The zero value is invalid, so that every repair is chosen on purpose.
	_ RepairMode = iota
	// RestoreIndex goes back to the last index. Files written after it are lost.
	// Their blocks stay on the tape, but nothing refers to them any more.
	RestoreIndex
	// KeepLostBlocks does the same and puts the blocks after the last index into
	// the directory _ltfs_lostandfound, one file per block.
	KeepLostBlocks
	// FindEnd tries to repair a tape with the error tape.ErrNoEnd. LTFS goes back to the
	// index that the cartridge memory names, and can erase blocks after it. With an HP
	// LTO-5 drive it failed, and such an erasure made data far in front of it unreadable,
	// so only tapeshelf lab may use it. Drive never does.
	FindEnd
)

// Repair makes the volume consistent and reports whether it had to change it. A
// tape that needs no repair is written too: LTFS updates the cartridge memory.
//
// After an interruption the tape still needs the repair. Repair returns no error
// if the interruption came too late.
func (d *Device) Repair(ctx context.Context, mode RepairMode) (repaired bool, err error) {
	args := d.backendArgs()
	switch mode {
	case RestoreIndex:
		// This is what ltfsck does without an option.
	case KeepLostBlocks:
		args = append(args, "--full-recovery")
	case FindEnd:
		args = append(args, "--deep-recovery")
	default:
		return false, fmt.Errorf("repair: invalid mode %d", mode)
	}
	// 16014I is "Checking LTFS file system", printed before LTFS looks for the end
	// of the data.
	p, err := d.run(ctx, "16014I", "ltfsck", append(args, d.name)...)
	if err != nil {
		return false, err
	}
	messages := p.all()
	// The exit status is 1, "corrected", also if nothing had to be corrected.
	if status := p.status(); (status == 0 || status == 1) && has(messages, "16022I") && !has(messages, "11033E") {
		return wroteIndex(messages), nil
	}
	if ctx.Err() != nil {
		return false, p.interrupted(ctx)
	}
	return false, p.endedByOthers()
}

// wroteIndex reports whether LTFS repaired the volume: it copied the index to
// the index partition (11022I) or wrote new indexes (11230I).
func wroteIndex(messages []Message) bool { return has(messages, "11022I", "11230I") }

// partitionIDs returns the letters of the SCSI partitions 0 and 1, from lines
// such as "LTFS16029I Index partition : ID = a, SCSI Partition = 0.".
func partitionIDs(messages []Message) map[string]string {
	ids := map[string]string{}
	for _, m := range messages {
		if m.ID == "16029I" || m.ID == "16030I" {
			if p := partitionLine.FindStringSubmatch(m.Text); p != nil {
				ids[p[2]] = p[1]
			}
		}
	}
	return ids
}

var partitionLine = regexp.MustCompile(`ID = ([a-z]), SCSI Partition = (\d)`)

// indexLine matches a line of the list, such as
// "         2: 2026-12-19 09:25:13.147206052 UTC      (0, 5)->(1, 9)".
// See _print_index in utils/ltfsck.c.
var indexLine = regexp.MustCompile(`(?m)^ *(\d+): (\d{4}-\d\d-\d\d \d\d:\d\d:\d\d\.\d{9}) \S+ +\((\d), (\d+)\)`)

func parseIndexes(list string, ids map[string]string) ([]Index, error) {
	var indexes []Index
	for _, line := range indexLine.FindAllStringSubmatch(list, -1) {
		generation, err1 := strconv.ParseUint(line[1], 10, 64)
		written, err2 := time.Parse("2006-01-02 15:04:05.999999999", line[2])
		block, err3 := strconv.ParseInt(line[4], 10, 64)
		id, known := ids[line[3]]
		if err := join(err1, err2, err3); err != nil || !known {
			return nil, fmt.Errorf("ltfsck printed an index that cannot be read: %q: %w", strings.TrimSpace(line[0]), err)
		}
		indexes = append(indexes, Index{Generation: generation, Time: written, Position: tape.Position{Partition: id, Block: block}})
	}
	if indexes == nil {
		return nil, fmt.Errorf("ltfsck listed no index: %.200q", list)
	}
	return indexes, nil
}
