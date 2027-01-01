package lab

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape/scsi"
)

// pageVolume is log page 17h, the volume statistics, which has the end of the data.
const pageVolume = 0x17

// endResults is what lab end finds.
type endResults struct {
	Drive drive `json:"drive"`
	// Listed is whether the drive names log page 17h in its list of pages. Without that, tapeshelf does not
	// read the page and calls every end unknown.
	Listed    *bool  `json:"log_page_17h_listed,omitempty"`
	PageError string `json:"log_page_17h_error,omitempty"`
	// Parameters are those of the page that say nothing about the owner, as the drive has sent them.
	Parameters []string `json:"log_page_17h"`
	// Ends is how tapeshelf reads the page.
	Ends []string `json:"end_of_data"`
	// VolumeChange is attribute 0009h, and Notes are the attributes 080Ch of the partitions.
	VolumeChange *uint64    `json:"volume_change_reference,omitempty"`
	Notes        []chipNote `json:"chip"`
	// Blocks are what READ finds in partition 0, and then at the place in partition 1 that the chip names.
	Blocks []blocks `json:"blocks"`
}

// chipNote is what LTFS has noted in the chip about the last index of a partition.
type chipNote struct {
	Partition    uint8  `json:"partition"`
	Error        string `json:"error,omitempty"` // also if there is no note
	VolumeChange uint64 `json:"volume_change_reference"`
	Generation   uint64 `json:"generation"`
	Block        uint64 `json:"block"`
}

// blocks are neighbours of the same kind, or what came in place of a block.
type blocks struct {
	Partition uint8   `json:"partition"`
	Block     uint64  `json:"block"` // the first one
	Count     int     `json:"count"`
	Seconds   float64 `json:"seconds"`
	Found     string  `json:"found"`
}

func (b blocks) String() string {
	return fmt.Sprintf("partition %d, block %d, %d times, %.3f s: %s", b.Partition, b.Block, b.Count, b.Seconds, b.Found)
}

func (n chipNote) String() string {
	if n.Error != "" {
		return fmt.Sprintf("partition %d: %s", n.Partition, n.Error)
	}
	return fmt.Sprintf("partition %d: generation %d at block %d, volume change reference %d", n.Partition, n.Generation, n.Block, n.VolumeChange)
}

func (l *lab) end(ctx context.Context, args []string) (err error) {
	var device, dir string
	fs := l.flags("end", endHelp)
	fs.StringVar(&device, "drive", "", "the `device`, such as /dev/sg1, if there are several tape drives")
	fs.StringVar(&dir, "report", "", "new `directory` for the report (default: one in /data/lab, named after the time)")
	most := fs.Int("blocks", 2000, "the most `blocks` to read from each partition; 0 reads none")
	if err := parse(fs, args); err != nil {
		return err
	}
	if *most < 0 {
		return errors.New("--blocks must not be negative")
	}
	d, err := l.pickDrive(device)
	if err != nil {
		return err
	}
	results := &endResults{Drive: d, Parameters: []string{}, Ends: []string{}, Notes: []chipNote{}, Blocks: []blocks{}}
	ctx, r, err := l.newReport(ctx, "end", dir, results, func() string { return endSummary(results) })
	if err != nil {
		return err
	}
	defer func() { err = r.finish(ctx, err) }()
	if err := errors.Join(l.askForEnd(ctx, r, results), r.save()); err != nil || *most == 0 {
		return err
	}

	// Opened again, because the recordings of large blocks would fill the report.
	dev, err := openFree(ctx, r.say, l.openSCSI, d.SG)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, dev.Close()) }()
	if err := waitReady(ctx, dev, r.say); err != nil {
		return err
	}
	// The label of LTFS and its file marks are before block 4.
	if err := look(ctx, r, dev, results, 0, 4, *most, false); err != nil {
		return err
	}
	if n := results.Notes[1]; n.Error == "" {
		return look(ctx, r, dev, results, 1, n.Block, *most, true)
	}
	return nil
}

// askForEnd reads the log page and the chip, and records the commands.
func (l *lab) askForEnd(ctx context.Context, r *report, results *endResults) (err error) {
	dev, err := openFree(ctx, r.say, l.openSCSI, results.Drive.SG)
	if err != nil {
		return err
	}
	raw, err := os.MkdirTemp("", "tapeshelf-lab-") // with serial numbers, until they are redacted
	if err != nil {
		return errors.Join(err, dev.Close())
	}
	defer os.RemoveAll(raw)
	defer func() {
		err = errors.Join(err, dev.Close())
		_, saved := r.saveRecordings(raw, filepath.Join(r.dir, "scsi-"+filepath.Base(results.Drive.SG)))
		err = errors.Join(err, saved)
	}()
	if err := dev.Record(raw); err != nil {
		return err
	}
	id, err := dev.Inquiry()
	if err != nil {
		return err
	}
	r.redact.add(id.Serial)
	if err := waitReady(ctx, dev, r.say); err != nil {
		return err
	}
	chip, err := dev.Cartridge(0)
	if err != nil {
		return err
	}
	r.redact.addCartridge(chip)
	if err := r.messages.shared.secretsKnown(); err != nil {
		return err
	}
	// It moves the tape, as LTFS does before it asks for the end.
	beginning := readBeginning(ctx, dev, r.say)
	fmt.Fprintf(l.out, "Tape in the drive:\n%s\n", tapeIdentity{Drive: id, Cartridge: chip, Beginning: beginning}.describe())

	pages, err := dev.LogPages()
	if err != nil {
		r.note("The drive does not list its log pages: %v", err)
	} else {
		r.change(func() { results.Listed = new(slices.Contains(pages, pageVolume)) })
	}
	// Also if the drive does not list it, because LTFS asks for it in any case.
	params, err := dev.LogPage(pageVolume)
	if err != nil {
		r.change(func() { results.PageError = err.Error() })
	}
	for _, p := range params {
		line := fmt.Sprintf("%04Xh: % X", p.Code, p.Value)
		fmt.Fprintf(l.out, "log page 17h, %s\n", line)
		if p.Code == 0 || p.Code>>8 == 0x02 { // others can name the cartridge
			r.change(func() { results.Parameters = append(results.Parameters, line) })
		}
	}
	ends, err := dev.EndOfData()
	if err != nil {
		r.note("The drive does not say whether the data has its end: %v", err)
	}
	r.change(func() { results.Ends = append(results.Ends, endNames(ends)...) })

	if v := chip.Attributes.Uint(scsi.AttrVolumeChange); v.Known {
		r.change(func() { results.VolumeChange = &v.N })
	}
	for p := range uint8(2) {
		n := chipNote{Partition: p}
		attributes, err := dev.Attributes(p)
		note, ok := attributes.Coherency()
		switch {
		case err != nil:
			n.Error = err.Error()
		case !ok:
			n.Error = "no note of LTFS"
		default:
			n.VolumeChange, n.Generation, n.Block = note.VolumeChange, note.Generation, note.Block
		}
		r.change(func() { results.Notes = append(results.Notes, n) })
	}
	return ctx.Err()
}

var generationNumber = regexp.MustCompile(`<generationnumber>(\d+)</generationnumber>`)

// look reads blocks and says of each what it is, without its content. It ends where the drive has no block to
// give, or with one at the first file mark. Such an end is a result and no error.
func look(ctx context.Context, r *report, dev *scsi.Device, results *endResults, partition uint8, block uint64, most int, one bool) error {
	add := func(b blocks) {
		r.say("%s", b)
		r.change(func() { results.Blocks = append(results.Blocks, b) })
	}
	start := time.Now()
	r.say("Going to block %d of partition %d and reading from there", block, partition)
	err := dev.Locate(partition, block)
	at := blocks{Partition: partition, Block: block, Count: 1, Seconds: seconds(start), Found: "LOCATE: ok"}
	if err != nil {
		at.Found = "LOCATE: " + err.Error()
	}
	add(at)
	if err != nil {
		return r.save()
	}
	var run blocks
	for i := range most {
		if err := ctx.Err(); err != nil {
			return err
		}
		start := time.Now()
		content, err := dev.ReadBlock(largestBlock)
		took, found := time.Since(start).Seconds(), ""
		switch {
		case err == nil:
			found = describeBlock(content)
		case errors.Is(err, scsi.ErrFilemark):
			found = "a file mark"
		case errors.Is(err, scsi.ErrEndOfData):
			found = "the end of the data: " + err.Error()
		default:
			found = "error: " + err.Error()
		}
		if run.Count > 0 && run.Found != found {
			add(run)
			run = blocks{}
		}
		if run.Count == 0 {
			run = blocks{Partition: partition, Block: block + uint64(i), Found: found}
		}
		run.Count, run.Seconds = run.Count+1, round(run.Seconds+took, 3)
		if mark := errors.Is(err, scsi.ErrFilemark); err != nil && !mark || mark && one {
			add(run)
			return r.save()
		}
	}
	add(run)
	r.note("Partition %d has more after %d blocks, which were not read. --blocks reads more.", partition, most)
	return r.save()
}

// describeBlock recognises the indexes of LTFS. The names in them stay out of the report.
func describeBlock(b []byte) string {
	what := "data"
	if head := b[:min(len(b), 4<<10)]; bytes.Contains(head, []byte("<ltfsindex")) {
		what = "the beginning of an index"
		if g := generationNumber.FindSubmatch(head); g != nil {
			what += fmt.Sprintf(" of generation %s", g[1])
		}
	}
	if !bytes.Contains(b, []byte("</ltfsindex>")) {
		return what
	}
	if what == "data" {
		return "the end of an index"
	}
	return what + ", and its end"
}

func endSummary(r *endResults) string {
	var b strings.Builder
	switch {
	case r.Listed == nil:
		b.WriteString("The drive was not asked for log page 17h, or gave no list of its pages.\n")
	case *r.Listed:
		b.WriteString("The drive lists log page 17h.\n")
	default:
		b.WriteString("The drive does not list log page 17h, so tapeshelf calls the end of the data unknown.\n")
	}
	if r.PageError != "" {
		fmt.Fprintf(&b, "Reading log page 17h failed: %s\n", r.PageError)
	}
	for _, p := range r.Parameters {
		fmt.Fprintf(&b, "  parameter %s\n", p)
	}
	fmt.Fprintf(&b, "end of the data, by partition: %v\n", r.Ends)
	if r.VolumeChange != nil {
		fmt.Fprintf(&b, "volume change reference of the tape (0009h): %d\n", *r.VolumeChange)
	}
	b.WriteString("the last index as the chip says (080Ch):\n")
	for _, n := range r.Notes {
		fmt.Fprintf(&b, "  %s\n", n)
	}
	b.WriteString("what is there:\n")
	for _, x := range r.Blocks {
		fmt.Fprintf(&b, "  %s\n", x)
	}
	return b.String()
}
