package lab

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/ltfs"
)

// directResults is what lab direct measures. The names of the files are only on the terminal.
type directResults struct {
	Drive drive `json:"drive"`
	// Ends is what the drive says about the end of the data of each partition.
	Ends         []string     `json:"end_of_data"`
	MountSeconds float64      `json:"mount_seconds"`
	Files        int          `json:"files"`
	Bytes        int64        `json:"bytes"`
	Read         []directFile `json:"read"`
	Locates      int          `json:"locates"`
	Longest      float64      `json:"longest_locate_seconds"`
}

type directFile struct {
	Number    int     `json:"number"` // in the list, from 1 on
	Partition string  `json:"partition,omitempty"`
	Block     int64   `json:"block"`
	Bytes     int64   `json:"bytes"` // that were read
	Seconds   float64 `json:"seconds"`
	Error     string  `json:"error,omitempty"`
}

func (l *lab) direct(ctx context.Context, args []string) (err error) {
	var device, dir string
	files, most := 10, size(gb)
	fs := l.flags("direct", directHelp)
	fs.StringVar(&device, "drive", "", "the `device`, such as /dev/sg1, if there are several tape drives")
	fs.StringVar(&dir, "report", "", "new `directory` for the report (default: one in /data/lab, named after the time)")
	fs.IntVar(&files, "files", files, "how `many` files to read, spread over the tape; 0 means every file")
	fs.Var(&most, "most", "the most to read of one file, a `size` such as 500MB")
	backwards := fs.Bool("backwards", false, "read the files from the end of the tape to its beginning, with a LOCATE for each")
	if err := parse(fs, args); err != nil {
		return err
	}
	if files < 0 {
		return errors.New("--files must not be negative")
	}
	d, err := l.pickDrive(device)
	if err != nil {
		return err
	}
	results := directResults{Drive: d, Read: []directFile{}}
	ctx, r, err := l.newReport(ctx, "direct", dir, &results, func() string { return directSummary(results) })
	if err != nil {
		return err
	}
	defer func() { err = r.finish(ctx, err) }()
	table, err := r.table("locates.csv", locateColumns...)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, table.close()) }()

	id, err := l.identifyTape(ctx, d, r.say)
	r.redact.add(id.Drive.Serial)
	r.redact.addCartridge(id.Cartridge)
	if err := errors.Join(err, r.messages.shared.secretsKnown()); err != nil {
		return err
	}
	fmt.Fprintf(l.out, "Tape in the drive:\n%s\n", id.describe())
	dev, err := openFree(ctx, r.say, l.openSCSI, d.SG)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, dev.Close()) }()
	if err := waitReady(ctx, dev, r.say); err != nil {
		return err
	}

	number := 0 // of the file that is read
	located := r.located(table, &number, &results.Locates, &results.Longest)
	begun := time.Now()
	v, err := ltfs.OpenWithoutLTFS(ctx, dev, slog.New(r.messages), located)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, v.Unmount()) }()
	r.redact.add(v.Info().Name)
	took := round(time.Since(begun).Seconds(), 3)
	ends, err := dev.EndOfData()
	if err != nil {
		r.note("The drive does not say whether the data has its end: %v", err)
	}
	list, err := v.List(ctx)
	if err != nil {
		return err
	}
	r.change(func() {
		results.MountSeconds, results.Files = took, len(list)
		for _, end := range ends {
			results.Ends = append(results.Ends, end.String())
		}
		for _, f := range list {
			results.Bytes += f.Size
		}
	})
	fmt.Fprintf(l.out, "Files on the tape:\n")
	for i, f := range list {
		fmt.Fprintf(l.out, "  %6d  %s, block %d of partition %s, %s\n", i+1, f.Path, f.Position.Block, f.Position.Partition, formatSize(f.Size))
	}

	chosen := spreadOver(len(list), files)
	if *backwards {
		slices.Reverse(chosen)
	}
	for _, i := range chosen {
		number = i + 1
		f := list[i]
		r.redact.add(f.Path) // errors have it
		result := directFile{Number: number, Partition: f.Position.Partition, Block: f.Position.Block}
		r.say("Reading file %d, %s", number, f.Path)
		begun := time.Now()
		sum := sha256.New()
		result.Bytes, err = readDirectly(ctx, v, f, min(f.Size, int64(most)), sum)
		result.Seconds = round(time.Since(begun).Seconds(), 3)
		if err != nil {
			result.Error = err.Error()
			r.say("File %d: %v", number, err)
		} else if result.Bytes == f.Size {
			fmt.Fprintf(l.out, "sha256 %x  %q\n", sum.Sum(nil), f.Path) // not in the report, like the names
		}
		r.change(func() { results.Read = append(results.Read, result) })
		if saved := r.save(); saved != nil {
			return saved
		}
		// A damaged file says nothing about the next one.
		if err != nil && !errors.Is(err, tape.ErrMedia) {
			return err
		}
	}
	return nil
}

var locateColumns = []string{"file", "partition", "block", "seconds", "error"}

// located returns a function that prints each LOCATE, adds it to a table and counts it. number is the file
// that is read, and 0 while the list of the files is read.
func (r *report) located(table *table, number, count *int, longest *float64) func(ltfs.Located) {
	return func(at ltfs.Located) {
		failure := ""
		if at.Err != nil {
			failure = at.Err.Error()
		}
		seconds := round(at.Took.Seconds(), 3)
		r.say("LOCATE to block %d of partition %d: %.3f s %s", at.Block, at.Partition, seconds, failure)
		r.change(func() { *count, *longest = *count+1, max(*longest, seconds) })
		if err := table.add(*number, at.Partition, at.Block, seconds, failure); err != nil {
			r.say("locates.csv: %v", err)
		}
	}
}

func readDirectly(ctx context.Context, v tape.Volume, f tape.File, length int64, to io.Writer) (int64, error) {
	file, err := v.Open(ctx, f.Path, 0, length)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(to, file)
	return n, errors.Join(err, file.Close())
}

// spreadOver returns at most count of the numbers below n, with the first and the last one and the same way
// between them. A count of 0 means all.
func spreadOver(n, count int) []int {
	if count == 0 || count > n {
		count = n
	}
	var chosen []int
	for i := range count {
		at := 0
		if count > 1 {
			at = i * (n - 1) / (count - 1)
		}
		chosen = append(chosen, at)
	}
	return chosen
}

func directSummary(results directResults) string {
	text := fmt.Sprintf("end of the data, by partition: %v\n%d files, %s; list read in %.1f s without LTFS\n",
		results.Ends, results.Files, formatSize(results.Bytes), results.MountSeconds)
	damaged := 0
	for _, f := range results.Read {
		if f.Error != "" {
			damaged++
		}
	}
	return text + fmt.Sprintf("%d files read, %d of them with an error\n%d times LOCATE, the longest one %.1f s\n",
		len(results.Read), damaged, results.Locates, results.Longest)
}
