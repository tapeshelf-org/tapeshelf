// Package lab has the commands `tapeshelf lab`. They measure on a real tape
// drive what docs/implementation-plan.md lists as risks 1 to 4, before the
// application is built on top of it, and without a drive how fast previews are made
// (risk 6). docs/hardware-runs.md says which question
// each number answers.
//
// This is a tool for a few evenings, and the whole package goes when the results
// are in. Nothing of the application imports it. What looks like the write
// pipeline of the plan is only a model of it, made for measuring.
//
// # What it may touch
//
// A command writes to one of these and to nothing else:
//
//   - a tape in a device that the kernel calls a tape drive, after its cartridge
//     memory was read, if the option --erase gives the serial number of that
//     cartridge, or if --append is given and a lab command has formatted the
//     tape. See allowErase and allowAppend. powercut verify starts the programs of
//     LTFS, which can write also during a check, only with --repair.
//   - a directory that is empty or that a lab command created. See ownDir.
//
// Whatever goes to a disk has a limit, and some space stays free there: see space.
//
// # Reports
//
// Every command writes its files while it runs, so that a crash leaves what was
// measured until then. They contain no serial numbers: see redactor.
package lab

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/tapeshelf-org/tapeshelf/internal/tape/ltfs"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/scsi"
)

// lab is what the commands share. Tests replace the parts that need a drive.
type lab struct {
	out     io.Writer // the terminal
	version string
	args    []string
	// reports is the directory for new report directories.
	reports string
	// tmp holds the mountpoint and the state of LTFS.
	tmp string

	sys, dev, proc string // "/sys", "/dev" and "/proc"
	openSCSI       func(path string) (*scsi.Device, error)
	openWritable   func(path string) (*scsi.Device, error)
	openTape       func(path string) (tapeNode, error)
	openRoute      func(route, path string) (*scsi.Device, error)
	newLTFS        func(ltfs.Config) (ltfsDevice, error)
	ltfsVersion    func(context.Context) (string, error)
	// freeSpace returns how many bytes a filesystem can take.
	freeSpace func(path string) (int64, error)
	// filesystem returns its kind, such as "tmpfs".
	filesystem func(path string) string
	// Extended attributes of a mounted tape.
	getAttribute func(path, name string) ([]byte, error)
	setAttribute func(path, name, value string) error
}

type command struct {
	name  string
	about string
	help  string
	run   func(*lab, context.Context, []string) error
}

func commands() []command {
	return []command{
		{"probe", "show the drive and the tape; changes nothing", probeHelp, (*lab).probe},
		{"roundtrip", "format a tape, write, read it back and compare", roundtripHelp, (*lab).roundtrip},
		{"throughput", "measure how fast and how steadily the tape is written", throughputHelp, (*lab).throughput},
		{"powercut write", "write until you cut the power, and log every step", powercutWriteHelp, (*lab).powercutWrite},
		{"powercut verify", "find out what survived the power cut", powercutVerifyHelp, (*lab).powercutVerify},
		{"sgio", "read the state of the drive while LTFS writes", sgioHelp, (*lab).sgio},
		{"end", "say what the drive and the chip know about the end of the data; changes nothing", endHelp, (*lab).end},
		{"direct", "read a tape without LTFS, as after a power cut; changes nothing", directHelp, (*lab).direct},
		{"previews", "measure how fast previews of photos are made; needs no drive", previewsHelp, (*lab).previews},
	}
}

// Run runs the lab command that args name, such as ["probe"]. SIGINT and SIGTERM
// end it in an orderly way, and a second one at once.
func Run(args, environ []string, version string, out io.Writer) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	silent := context.AfterFunc(ctx, func() {
		stop()
		fmt.Fprintln(out, "\nStopping. The tape is synced and unmounted first, which can take minutes. Press Ctrl-C again only if it hangs.")
	})
	defer silent() // stop also ends ctx
	data := "/data"
	for _, v := range environ {
		if value, ok := strings.CutPrefix(v, "TAPESHELF_DATA_DIR="); ok && value != "" {
			data = value
		}
	}
	l := &lab{
		out: out, version: version, reports: filepath.Join(data, "lab"), tmp: filepath.Join(os.TempDir(), "tapeshelf-lab"),
		sys: "/sys", dev: "/dev", proc: "/proc",
		openSCSI: scsi.Open, openWritable: scsi.OpenWritable, openTape: openTapeNode, openRoute: openRoute,
		newLTFS: newLTFS, ltfsVersion: ltfs.Version, freeSpace: freeSpace, filesystem: filesystem, getAttribute: getAttribute, setAttribute: setAttribute,
	}
	return l.run(ctx, args)
}

func (l *lab) run(ctx context.Context, args []string) error {
	l.args = args
	for _, c := range commands() {
		words := strings.Fields(c.name)
		if len(args) < len(words) || strings.Join(args[:len(words)], " ") != c.name {
			continue
		}
		err := c.run(l, ctx, args[len(words):])
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	overview := labHelp
	for _, c := range commands() {
		overview += fmt.Sprintf("  %-16s %s\n", c.name, c.about)
	}
	overview += "\n`tapeshelf lab <command> --help` says what to insert, what happens to the tape,\nhow long it takes and what to send back.\n"
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" || args[0] == "-help" {
		fmt.Fprint(l.out, overview)
		return nil
	}
	return fmt.Errorf("unknown lab command %q\n%s", strings.Join(args, " "), overview)
}

// flags returns the options of a command. --help prints text and then the
// options.
func (l *lab) flags(name, text string) *flag.FlagSet {
	fs := flag.NewFlagSet("tapeshelf lab "+name, flag.ContinueOnError)
	fs.SetOutput(l.out)
	fs.Usage = func() {
		fmt.Fprintf(l.out, "%s\nOptions:\n", text)
		fs.PrintDefaults()
	}
	return fs
}

// parse refuses arguments that are not options, such as a path without its
// option.
func parse(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return fmt.Errorf("%w (--help lists the options)", err)
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q (--help lists the options)", fs.Arg(0))
	}
	return nil
}

// size is an option for a number of bytes.
type size int64

func (s *size) String() string {
	if s == nil {
		return "0"
	}
	return formatSize(int64(*s))
}

func (s *size) Set(text string) error {
	n, err := parseSize(text)
	*s = size(n)
	return err
}

var units = []struct {
	name  string
	bytes int64
}{
	{"KiB", 1 << 10}, {"MiB", 1 << 20}, {"GiB", 1 << 30},
	{"KB", 1e3}, {"MB", 1e6}, {"GB", 1e9}, {"TB", 1e12}, {"B", 1},
}

func parseSize(text string) (int64, error) {
	for _, u := range units {
		number, ok := strings.CutSuffix(text, u.name)
		if !ok {
			continue
		}
		var n float64
		var rest string
		if count, _ := fmt.Sscanf(strings.TrimSpace(number)+" ", "%g%s", &n, &rest); count != 1 || math.IsNaN(n) || n <= 0 || n*float64(u.bytes) > 1e15 || n*float64(u.bytes) < 1 {
			break
		}
		return int64(n * float64(u.bytes)), nil
	}
	return 0, fmt.Errorf("%q is not a size such as 500MB, 2GB or 256KiB", text)
}

// formatSize returns what parseSize accepts, with at most one decimal.
func formatSize(n int64) string {
	if n >= 1<<10 && n%(1<<10) == 0 && n%1000 != 0 {
		for _, u := range []struct {
			name  string
			bytes int64
		}{{"GiB", 1 << 30}, {"MiB", 1 << 20}, {"KiB", 1 << 10}} {
			if n%u.bytes == 0 {
				return fmt.Sprintf("%d%s", n/u.bytes, u.name)
			}
		}
	}
	for _, u := range []struct {
		name  string
		bytes float64
	}{{"TB", 1e12}, {"GB", 1e9}, {"MB", 1e6}, {"KB", 1e3}} {
		if float64(n) >= u.bytes {
			return strings.TrimSuffix(fmt.Sprintf("%.1f", float64(n)/u.bytes), ".0") + u.name
		}
	}
	return fmt.Sprintf("%dB", n)
}

// list splits a comma-separated option and converts each part.
func list[T any](text string, convert func(string) (T, error)) ([]T, error) {
	var all []T
	for part := range strings.SplitSeq(text, ",") {
		v, err := convert(strings.TrimSpace(part))
		if err != nil {
			return nil, err
		}
		all = append(all, v)
	}
	return all, nil
}
